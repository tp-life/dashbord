package frp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"dashbord/internal/cmdkit"
	frpkit "dashbord/internal/frp"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// An frpc the user already runs on this machine: detect it, import its config (tunnels become
// Dashbord tunnels, the rest is kept verbatim), optionally keep using the installed binary, and
// stop the original instance so the two do not fight over the same tunnels.

func (m *Module) mountLocalImport(r chi.Router) {
	r.Get("/frp/local/detect", m.handleLocalDetect)
	r.Post("/frp/local/import/preview", m.handleImportPreview)
	r.Post("/frp/local/import", m.handleImport)
	r.Put("/frp/clients/{id}/extra", m.handleClientExtra)
}

// LocalBinary is an frpc executable found on this machine.
type LocalBinary struct {
	Path    string `json:"path"`
	Version string `json:"version"`
	Usable  bool   `json:"usable"` // >= 0.52 (TOML configs)
	Note    string `json:"note,omitempty"`
}

// LocalInstance is a running frpc process or a service that runs one.
type LocalInstance struct {
	Kind      string `json:"kind"` // process | brew | launchd-agent | launchd-daemon | systemd-user | systemd-system
	Ref       string `json:"ref"`  // pid, label or unit
	Label     string `json:"label"`
	Config    string `json:"config"`
	Active    bool   `json:"active"`
	NeedsRoot bool   `json:"needs_root"`
	Detail    string `json:"detail,omitempty"`
}

// LocalConfig is a candidate frpc config file.
type LocalConfig struct {
	Path   string `json:"path"`
	Source string `json:"source"` // which instance uses it, or "常见位置"
}

// LocalDetection is what the import dialog shows.
type LocalDetection struct {
	Binaries  []LocalBinary   `json:"binaries"`
	Instances []LocalInstance `json:"instances"`
	Configs   []LocalConfig   `json:"configs"`
	Managed   bool            `json:"managed"` // Dashbord already manages a local frpc
}

func (m *Module) run(ctx context.Context, name string, args ...string) (string, error) {
	out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: name, Args: args})
	return string(out), err
}

func (m *Module) homeDir() string {
	if h, err := os.UserHomeDir(); err == nil {
		return h
	}
	return ""
}

// detectLocal looks for frpc binaries, instances and config files on this machine.
func (m *Module) detectLocal(ctx context.Context) *LocalDetection {
	d := &LocalDetection{Binaries: []LocalBinary{}, Instances: []LocalInstance{}, Configs: []LocalConfig{}}
	if _, err := m.st.GetFrpClientByHost(""); err == nil {
		d.Managed = true
	}
	home := m.homeDir()

	// Binaries.
	seen := map[string]bool{m.binPath(): true}
	var cands []string
	if p, err := exec.LookPath("frpc"); err == nil {
		cands = append(cands, p)
	}
	cands = append(cands, "/opt/homebrew/bin/frpc", "/usr/local/bin/frpc", "/usr/bin/frpc", filepath.Join(home, ".local", "bin", "frpc"), filepath.Join(home, "bin", "frpc"))
	for _, p := range cands {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			p = r
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			continue
		}
		b := LocalBinary{Path: p}
		v, err := m.checkExistingBin(ctx, p)
		b.Version, b.Usable = v, err == nil
		if err != nil {
			b.Note = err.Error()
		}
		d.Binaries = append(d.Binaries, b)
	}

	// Services.
	if m.goos == "darwin" {
		d.Instances = append(d.Instances, m.launchdInstances(ctx, filepath.Join(home, "Library", "LaunchAgents"), false)...)
		d.Instances = append(d.Instances, m.launchdInstances(ctx, "/Library/LaunchDaemons", true)...)
	} else {
		d.Instances = append(d.Instances, m.systemdInstances(ctx, true)...)
		d.Instances = append(d.Instances, m.systemdInstances(ctx, false)...)
	}
	// Processes.
	d.Instances = append(d.Instances, m.frpcProcesses(ctx)...)

	// Config files: those instances use, then the usual places.
	addCfg := func(p, src string) {
		if p == "" || !filepath.IsAbs(p) || p == m.configPath() {
			return
		}
		for _, c := range d.Configs {
			if c.Path == p {
				return
			}
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			d.Configs = append(d.Configs, LocalConfig{Path: p, Source: src})
		}
	}
	for _, in := range d.Instances {
		addCfg(in.Config, in.Label)
	}
	var globs []string
	for _, dir := range []string{filepath.Join(home, ".config", "frp"), filepath.Join(home, ".frp"), home, filepath.Join(home, "frp"), filepath.Join(home, "frp_*"),
		"/opt/homebrew/etc/frp", "/usr/local/etc/frp", "/usr/local/etc", "/etc/frp", "/opt/frp*"} {
		globs = append(globs, filepath.Join(dir, "frpc.*"))
	}
	for _, g := range globs {
		matches, _ := filepath.Glob(g)
		sort.Strings(matches)
		for _, p := range matches {
			switch strings.ToLower(filepath.Ext(p)) {
			case ".toml", ".ini", ".yaml", ".yml", ".json":
				addCfg(p, "常见位置")
			}
		}
	}
	return d
}

var plistStringRe = regexp.MustCompile(`<string>([^<]*)</string>`)

func (m *Module) launchdInstances(ctx context.Context, dir string, daemon bool) []LocalInstance {
	var out []LocalInstance
	files, _ := filepath.Glob(filepath.Join(dir, "*.plist"))
	for _, f := range files {
		label := strings.TrimSuffix(filepath.Base(f), ".plist")
		if label == localLabel {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil || !strings.Contains(string(data), "frpc") {
			continue
		}
		var args []string
		for _, mm := range plistStringRe.FindAllStringSubmatch(string(data), -1) {
			args = append(args, mm[1])
		}
		in := LocalInstance{Kind: "launchd-agent", Ref: label, Label: "LaunchAgent " + label, Config: frpkit.ConfigArg(strings.Join(args, " ")), Detail: f}
		domain := fmt.Sprintf("gui/%d", os.Getuid())
		if daemon {
			in.Kind, in.Label, in.NeedsRoot, domain = "launchd-daemon", "LaunchDaemon "+label, os.Geteuid() != 0, "system"
		} else if name, ok := strings.CutPrefix(label, "homebrew.mxcl."); ok {
			in.Kind, in.Label = "brew", "brew services "+name
		}
		_, err = m.run(ctx, "launchctl", "print", domain+"/"+label)
		in.Active = err == nil
		out = append(out, in)
	}
	return out
}

func (m *Module) systemdInstances(ctx context.Context, user bool) []LocalInstance {
	scope := []string{}
	if user {
		scope = []string{"--user"}
	}
	listed, _ := m.run(ctx, "systemctl", append(scope, "list-unit-files", "--type=service", "--no-legend", "--no-pager")...)
	units, _ := m.run(ctx, "systemctl", append(scope, "list-units", "--all", "--type=service", "--no-legend", "--no-pager", "--plain")...)
	names := map[string]bool{}
	for _, line := range strings.Split(listed+"\n"+units, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		n := strings.TrimPrefix(f[0], "●")
		if strings.Contains(strings.ToLower(n), "frpc") && strings.HasSuffix(n, ".service") && n != localUnit && !strings.Contains(n, "@.") {
			names[n] = true
		}
	}
	var sorted []string
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	var out []LocalInstance
	for _, n := range sorted {
		in := LocalInstance{Kind: "systemd-system", Ref: n, Label: "systemd 服务 " + n, NeedsRoot: os.Geteuid() != 0}
		if user {
			in.Kind, in.Label, in.NeedsRoot = "systemd-user", "systemd 用户服务 "+n, false
		}
		exec, _ := m.run(ctx, "systemctl", append(scope, "show", "-p", "ExecStart", n)...)
		in.Config = frpkit.ConfigArg(strings.TrimPrefix(strings.TrimSpace(exec), "ExecStart="))
		state, _ := m.run(ctx, "systemctl", append(scope, "is-active", n)...)
		in.Active = svcState(strings.TrimSpace(state)) == stateRunning
		out = append(out, in)
	}
	return out
}

// frpcProcesses lists running frpc processes other than Dashbord's own.
func (m *Module) frpcProcesses(ctx context.Context) []LocalInstance {
	raw, err := m.run(ctx, "ps", "-axo", "pid=,uid=,command=")
	if err != nil {
		return nil
	}
	var out []LocalInstance
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) < 3 || filepath.Base(f[2]) != "frpc" {
			continue
		}
		cmd := strings.Join(f[2:], " ")
		cfg := frpkit.ConfigArg(cmd)
		if cfg == m.configPath() {
			continue
		}
		uid, _ := strconv.Atoi(f[1])
		out = append(out, LocalInstance{Kind: "process", Ref: f[0], Label: "进程 " + f[0], Config: cfg, Active: true,
			NeedsRoot: uid != os.Getuid() && os.Geteuid() != 0, Detail: cmd})
	}
	return out
}

func (m *Module) handleLocalDetect(w http.ResponseWriter, r *http.Request) {
	if err := m.localSupported(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	httpx.WriteJSON(w, http.StatusOK, m.detectLocal(ctx))
}

// ---------- import ----------

type importSource struct {
	Path    string `json:"path"`    // config file on this machine
	Content string `json:"content"` // or its pasted content
	Format  string `json:"format"`  // for pasted content: toml | yaml | json | ini ("" = toml)
}

// read returns the config text, its format and the directory relative includes resolve against.
func (s importSource) read() (string, string, string, error) {
	if p := strings.TrimSpace(s.Path); p != "" {
		if strings.HasPrefix(p, "~/") {
			if h, err := os.UserHomeDir(); err == nil {
				p = filepath.Join(h, p[2:])
			}
		}
		if !filepath.IsAbs(p) {
			return "", "", "", errors.New("请填写配置文件的绝对路径")
		}
		st, err := os.Stat(p)
		if err != nil || st.IsDir() {
			return "", "", "", fmt.Errorf("找不到配置文件 %s", p)
		}
		if st.Size() > 1<<20 {
			return "", "", "", errors.New("配置文件过大")
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return "", "", "", fmt.Errorf("无法读取 %s（权限不足？可以复制内容后粘贴导入）", p)
		}
		return string(data), frpkit.ConfigFormat(p), filepath.Dir(p), nil
	}
	if strings.TrimSpace(s.Content) == "" {
		return "", "", "", errors.New("请选择配置文件或粘贴配置内容")
	}
	f := strings.ToLower(strings.TrimSpace(s.Format))
	switch f {
	case "", "toml":
		f = "toml"
	case "yml":
		f = "yaml"
	case "yaml", "json", "ini":
	default:
		return "", "", "", fmt.Errorf("不支持的格式: %s", s.Format)
	}
	return strings.ReplaceAll(s.Content, "\r\n", "\n"), f, "", nil
}

// importPlan is what an import would do.
type importPlan struct {
	Client      *frpkit.ImportedClient `json:"client"`
	Extra       string                 `json:"extra"`
	ServerID    string                 `json:"server_id"` // existing record it attaches to ("" = new external record)
	ServerLabel string                 `json:"server_label"`
	ServerKind  string                 `json:"server_kind"` // managed | adopted | external | new
	// The managed machine the server runs on (for a link to 部署 · 机器).
	ServerHostID   string `json:"server_host_id,omitempty"`
	ServerHostName string `json:"server_host_name,omitempty"`
	Error          string `json:"error,omitempty"`

	srv         *store.FrpServer
	updateToken bool // the matched external record takes the config's token
}

// planImport parses the config, finds (or plans) its server and checks every tunnel against it.
func (m *Module) planImport(src importSource) (*importPlan, error) {
	content, format, dir, err := src.read()
	if err != nil {
		return nil, err
	}
	ic, err := frpkit.ParseClientConfig(format, content, dir)
	if err != nil {
		return nil, err
	}
	plan := &importPlan{Client: ic}
	srv, err := m.st.FindFrpServerByAddr(ic.ServerAddr, ic.ServerPort)
	switch {
	case err == nil:
		plan.srv, plan.ServerID = srv, srv.ID
		plan.ServerLabel = fmt.Sprintf("%s（%s:%d）", orDash(srv.HostName), srv.Addr, srv.BindPort)
		plan.ServerKind = map[bool]string{true: "managed", false: "adopted"}[srv.Managed]
		plan.ServerHostID, plan.ServerHostName = srv.HostID, srv.HostName
		if srv.External {
			plan.ServerKind, plan.ServerLabel = "external", fmt.Sprintf("外部服务端 %s:%d", srv.Addr, srv.BindPort)
			plan.ServerHostID, plan.ServerHostName = "", ""
		}
		if ic.AuthMethod == "token" && srv.Token != ic.Token {
			if srv.External {
				// Dashbord only knows an external server from client configs: trust the one in use.
				plan.updateToken = true
				srv.Token = ic.Token
				ic.Warnings = append(ic.Warnings, "外部服务端记录的 Token 与配置不同，导入时将更新为配置中的 Token")
			} else {
				plan.Error = "配置中的 Token 与 Dashbord 里该服务端记录的 Token 不一致。请先确认哪个是正确的（可在服务端页「配置」中查看或修改）后再导入"
			}
		}
	case errors.Is(err, sql.ErrNoRows):
		plan.ServerKind = "new"
		plan.ServerLabel = fmt.Sprintf("外部服务端 %s:%d（将新建记录）", ic.ServerAddr, ic.ServerPort)
		plan.srv = &store.FrpServer{Addr: ic.ServerAddr, BindPort: ic.ServerPort, Token: ic.Token, Managed: false, Service: "external"}
	default:
		return nil, err
	}

	// Tunnels Dashbord cannot validate against this server stay verbatim.
	allow, _ := frpkit.ParsePortRanges(plan.srv.AllowPorts)
	var others []*store.FrpProxy
	if plan.ServerID != "" {
		others, _ = m.st.ListFrpProxiesOfServer(plan.ServerID)
	}
	for _, p := range append([]frpkit.Proxy{}, ic.Proxies...) {
		kp := p
		reason := ""
		if err := kp.Normalize(plan.srv.SubdomainHost, allow); err != nil {
			reason = err.Error()
			if p.Type == frpkit.TypeHTTP && plan.srv.SubdomainHost == "" {
				reason = "服务端未登记子域名根域"
			}
		}
		for _, o := range others {
			if reason == "" && o.Enabled && o.Type == p.Type && ((p.Type != frpkit.TypeHTTP && o.RemotePort == p.RemotePort) || (p.Type == frpkit.TypeHTTP && o.Subdomain == p.Subdomain)) {
				reason = "与 Dashbord 中已有的隧道 " + o.Name + " 冲突"
			}
		}
		if reason != "" {
			ic.Demote(p.Name, reason)
		}
	}
	if plan.Extra, err = ic.Extra(); err != nil {
		return nil, err
	}
	return plan, nil
}

func (m *Module) handleImportPreview(w http.ResponseWriter, r *http.Request) {
	var body importSource
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	plan, err := m.planImport(body)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, plan)
}

type importRequest struct {
	importSource
	BinPath   string `json:"bin_path"` // "" = download
	Version   string `json:"version"`
	AdminPort int    `json:"admin_port"`
	// Stop lists the original instances to stop ("kind:ref"), e.g. "brew:homebrew.mxcl.frpc".
	Stop []string `json:"stop"`
}

// stopped remembers how to bring a stopped instance back.
type stopped struct {
	in      LocalInstance
	restart func(context.Context) error
}

// stopInstance stops (and disables) one original frpc instance.
func (m *Module) stopInstance(ctx context.Context, in LocalInstance, emit func(string)) (*stopped, error) {
	runSudo := func(name string, args ...string) error {
		out, err := m.runner.Run(ctx, cmdkit.Cmd{Name: name, Args: args, Sudo: in.NeedsRoot || strings.HasSuffix(in.Kind, "-system") || in.Kind == "launchd-daemon"})
		if err != nil {
			msg := strings.TrimSpace(string(out))
			if cmdkit.IsSudoFailure(msg) || errors.Is(err, cmdkit.ErrSudoRequired) {
				return cmdkit.ErrSudoRequired
			}
			if msg == "" {
				msg = err.Error()
			}
			return fmt.Errorf("%s %s: %s", name, strings.Join(args, " "), firstLine(msg))
		}
		return nil
	}
	uid := os.Getuid()
	switch in.Kind {
	case "brew":
		name := strings.TrimPrefix(in.Ref, "homebrew.mxcl.")
		brew := ""
		for _, b := range []string{"/opt/homebrew/bin/brew", "/usr/local/bin/brew"} {
			if _, err := os.Stat(b); err == nil {
				brew = b
			}
		}
		if p, err := exec.LookPath("brew"); err == nil {
			brew = p
		}
		if brew != "" {
			if err := runSudo(brew, "services", "stop", name); err != nil {
				return nil, err
			}
			emit("已停止 brew services " + name + "（恢复：brew services start " + name + "）")
			return &stopped{in, func(ctx context.Context) error { _, err := m.run(ctx, brew, "services", "start", name); return err }}, nil
		}
		fallthrough
	case "launchd-agent", "launchd-daemon":
		domain := fmt.Sprintf("gui/%d", uid)
		if in.Kind == "launchd-daemon" {
			domain = "system"
		}
		_ = runSudo("launchctl", "bootout", domain+"/"+in.Ref)
		if err := runSudo("launchctl", "disable", domain+"/"+in.Ref); err != nil {
			return nil, err
		}
		emit("已停止并禁用 " + in.Label)
		plist := in.Detail
		return &stopped{in, func(ctx context.Context) error {
			if err := runSudo("launchctl", "enable", domain+"/"+in.Ref); err != nil {
				return err
			}
			return runSudo("launchctl", "bootstrap", domain, plist)
		}}, nil
	case "systemd-user", "systemd-system":
		scope := []string{}
		if in.Kind == "systemd-user" {
			scope = []string{"--user"}
		}
		if err := runSudo("systemctl", append(scope, "disable", "--now", in.Ref)...); err != nil {
			return nil, err
		}
		emit("已停止并禁用 " + in.Label)
		return &stopped{in, func(ctx context.Context) error {
			return runSudo("systemctl", append(scope, "enable", "--now", in.Ref)...)
		}}, nil
	case "process":
		pid, err := strconv.Atoi(in.Ref)
		if err != nil || pid <= 1 {
			return nil, fmt.Errorf("无效的进程号 %s", in.Ref)
		}
		if in.NeedsRoot {
			if err := runSudo("kill", strconv.Itoa(pid)); err != nil {
				return nil, err
			}
		} else if p, err := os.FindProcess(pid); err == nil {
			if err := p.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
				return nil, fmt.Errorf("无法结束进程 %d: %w", pid, err)
			}
		}
		emit(fmt.Sprintf("已结束进程 %d（独立进程无法自动恢复，导入失败时需手动重新运行：%s）", pid, in.Detail))
		return &stopped{in, nil}, nil
	}
	return nil, fmt.Errorf("不支持停止 %s", in.Kind)
}

func (m *Module) handleImport(w http.ResponseWriter, r *http.Request) {
	var body importRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.localSupported(); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.st.GetFrpClientByHost(""); err == nil {
		httpx.WriteErr(w, http.StatusConflict, errors.New("本机已有 Dashbord 管理的 frpc。请先在客户端页删除它（可以不卸载），再导入"))
		return
	}
	plan, err := m.planImport(body.importSource)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if plan.Error != "" {
		httpx.WriteErr(w, http.StatusConflict, errors.New(plan.Error))
		return
	}
	version := "latest"
	body.BinPath = strings.TrimSpace(body.BinPath)
	if body.BinPath == "" {
		if version, err = frpkit.NormalizeVersion(body.Version); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}

	var mu sync.Mutex
	var logs []string
	emit := func(s string) { mu.Lock(); logs = append(logs, s); mu.Unlock() }
	fail := func(status int, err error) {
		mu.Lock()
		defer mu.Unlock()
		httpx.WriteJSON(w, status, map[string]any{"error": err.Error(), "log": logs})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 6*time.Minute)
	defer cancel()

	ic := plan.Client
	rec := &store.FrpClient{Name: ic.User, AdminPort: body.AdminPort, BinPath: body.BinPath, Extra: plan.Extra}
	if rec.BinPath != "" {
		if _, err := m.checkExistingBin(ctx, rec.BinPath); err != nil {
			fail(http.StatusBadRequest, err)
			return
		}
	}
	opts := frpkit.ClientOptions{ServerAddr: plan.srv.Addr, ServerPort: plan.srv.BindPort, Token: plan.srv.Token, User: ic.User,
		AdminPort: rec.AdminPort, Proxies: ic.Proxies, Extra: plan.Extra}
	if err := opts.Normalize(); err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	if err := frpkit.ValidateClientExtra(opts.Extra, opts.Token != ""); err != nil {
		fail(http.StatusBadRequest, err)
		return
	}
	rec.AdminPort, rec.AdminUser, rec.AdminPass = opts.AdminPort, opts.AdminUser, opts.AdminPass

	// Stop the selected original instances first: two frpc with the same tunnels conflict.
	det := m.detectLocal(ctx)
	want := map[string]bool{}
	for _, s := range body.Stop {
		want[s] = true
	}
	var done []*stopped
	restore := func() {
		for i := len(done) - 1; i >= 0; i-- {
			if done[i].restart == nil {
				continue
			}
			if err := done[i].restart(context.Background()); err != nil {
				emit("恢复 " + done[i].in.Label + " 失败: " + err.Error())
			} else {
				emit("已恢复 " + done[i].in.Label)
			}
		}
	}
	for _, in := range det.Instances {
		if in.Kind == "process" || !want[in.Kind+":"+in.Ref] {
			continue
		}
		st, err := m.stopInstance(ctx, in, emit)
		if err != nil {
			restore()
			fail(http.StatusBadGateway, fmt.Errorf("停止 %s 失败: %w", in.Label, err))
			return
		}
		done = append(done, st)
	}
	// Processes: those picked by pid, still running after their service stopped.
	time.Sleep(time.Second)
	for _, in := range m.frpcProcesses(ctx) {
		if !want["process:"+in.Ref] {
			continue
		}
		st, err := m.stopInstance(ctx, in, emit)
		if err != nil {
			restore()
			fail(http.StatusBadGateway, fmt.Errorf("停止 %s 失败: %w", in.Label, err))
			return
		}
		done = append(done, st)
	}
	if len(done) > 0 {
		time.Sleep(time.Second)
	}

	if err := m.deployLocal(ctx, rec, &opts, version, emit); err != nil {
		_ = m.uninstallLocalService(ctx)
		restore()
		fail(http.StatusBadGateway, err)
		return
	}

	// Records.
	srv := plan.srv
	if srv.ID == "" {
		srv.HostID = store.NewExternalFrpHostID()
		if err := m.st.UpsertFrpServer(srv); err != nil {
			fail(http.StatusInternalServerError, fmt.Errorf("frpc 已运行，但保存服务端记录失败: %w", err))
			return
		}
		emit(fmt.Sprintf("已登记外部服务端 %s:%d", srv.Addr, srv.BindPort))
	}
	if plan.updateToken {
		if err := m.st.UpsertFrpServer(srv); err != nil {
			emit("更新外部服务端 Token 失败: " + err.Error())
		}
	}
	rec.ServerID = srv.ID
	if err := m.st.UpsertFrpClient(rec); err != nil {
		fail(http.StatusInternalServerError, fmt.Errorf("frpc 已运行，但保存客户端记录失败: %w", err))
		return
	}
	for _, p := range ic.Proxies {
		sp := &store.FrpProxy{ClientID: rec.ID, Name: p.Name, Type: p.Type, LocalIP: p.LocalIP, LocalPort: p.LocalPort, RemotePort: p.RemotePort, Subdomain: p.Subdomain, Enabled: true}
		if err := m.st.SaveFrpProxy(sp); err != nil {
			emit("保存隧道 " + p.Name + " 失败: " + err.Error())
		}
	}
	m.ensureLocalServiceListed()
	if len(ic.Proxies) > 0 && srv.Managed {
		if err := m.applyCaddy(ctx, srv); err != nil {
			emit("更新服务端 Caddy 失败: " + err.Error())
		}
	}
	emit(fmt.Sprintf("导入完成：%d 条隧道由 Dashbord 管理，%d 项原样保留", len(ic.Proxies), len(ic.Kept)))
	mu.Lock()
	defer mu.Unlock()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"log": logs, "warnings": ic.Warnings, "client": rec})
}

// uninstallLocalService removes Dashbord's user service after a failed import (the binary and
// config are left for inspection).
func (m *Module) uninstallLocalService(ctx context.Context) error {
	if m.goos == "darwin" {
		_, _ = m.run(ctx, "launchctl", "bootout", fmt.Sprintf("gui/%d/%s", os.Getuid(), localLabel))
		return os.Remove(m.launchAgentPath())
	}
	_, _ = m.run(ctx, "systemctl", "--user", "disable", "--now", localUnit)
	return os.Remove(m.userUnitPath())
}

// handleClientExtra edits the verbatim part of a client's config.
func (m *Module) handleClientExtra(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Extra string `json:"extra"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	c, srv, err := m.loadClientServer(chi.URLParam(r, "id"))
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	extra := strings.TrimSpace(strings.ReplaceAll(body.Extra, "\r\n", "\n"))
	opts := frpkit.ClientFromRecords(srv, c, nil, nil)
	if err := frpkit.ValidateClientExtraForOptions(extra, &opts); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	old := c.Extra
	c.Extra = extra
	if err := m.st.UpsertFrpClient(c); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	note, err := m.applyClient(ctx, c)
	if err != nil {
		c.Extra = old
		_ = m.st.UpsertFrpClient(c)
		httpx.WriteErr(w, http.StatusBadGateway, fmt.Errorf("未生效，已还原: %w", err))
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"note": note})
}
