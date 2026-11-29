package localsvc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"

	"github.com/shirou/gopsutil/v4/process"
)

// ServiceAbout is the "introduction and situation" view of a managed service.
type ServiceAbout struct {
	// Introduction (cached: it rarely changes)
	Summary     string       `json:"summary"`               // one line: what this service is
	Description string       `json:"description,omitempty"` // longer text (README paragraph / package description)
	Homepage    string       `json:"homepage,omitempty"`
	Docs        []string     `json:"docs,omitempty"` // URLs and man:page(n) references
	Binary      string       `json:"binary,omitempty"`
	Package     *PackageInfo `json:"package,omitempty"`
	Project     *ProjectInfo `json:"project,omitempty"`
	Facts       []AboutFact  `json:"facts"`

	// Situation (computed on every request)
	Health       []HealthItem `json:"health"`
	Issues       []LogIssue   `json:"issues"`
	IssuesSource string       `json:"issues_source,omitempty"`
	CheckedAt    time.Time    `json:"checked_at"`
}

// PackageInfo is the system package that installed the service's program.
type PackageInfo struct {
	Manager     string `json:"manager"` // pacman | dpkg | rpm | brew
	Name        string `json:"name"`
	Version     string `json:"version,omitempty"`
	Description string `json:"description,omitempty"`
	URL         string `json:"url,omitempty"`
}

// ProjectInfo describes a source checkout the program was built from / runs in (README, go.mod, package.json...).
type ProjectInfo struct {
	Dir     string `json:"dir"`
	Name    string `json:"name,omitempty"`
	Version string `json:"version,omitempty"`
	Readme  string `json:"readme,omitempty"` // path of the README the description came from
}

type AboutFact struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Mono  bool   `json:"mono,omitempty"`
}

// HealthItem is one finding of the health check: level ok | info | warn | error.
type HealthItem struct {
	Level string `json:"level"`
	Text  string `json:"text"`
}

type LogIssue struct {
	Level string `json:"level"` // warn | error
	Time  string `json:"time,omitempty"`
	Text  string `json:"text"`
}

// providerAbout is what a provider knows about a service beyond its status.
type providerAbout struct {
	Summary  string
	Homepage string
	Docs     []string
	Facts    []AboutFact
	Health   []HealthItem
	Binary   string
	Package  *PackageInfo
}

// aboutProvider is implemented by providers with extra metadata (unit description, image labels...).
type aboutProvider interface {
	About(ctx context.Context, svc *store.LocalService, st *Status) *providerAbout
}

// issueReader is implemented by providers with a native way to fetch recent warnings (journald priorities).
type issueReader interface {
	RecentIssues(ctx context.Context, svc *store.LocalService, n int) ([]LogIssue, string)
}

type aboutCache struct {
	mu      sync.Mutex
	entries map[string]aboutEntry
}

type aboutEntry struct {
	at    time.Time
	key   string
	intro ServiceAbout
}

const aboutIntroTTL = 10 * time.Minute

// about builds the introduction + situation for a service.
func (m *Module) about(ctx context.Context, p Provider, svc *store.LocalService, fresh bool) *ServiceAbout {
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	snap := m.sampleOne(ctx, svc, nil)
	st := &snap.Status

	var pa *providerAbout
	if ap, ok := p.(aboutProvider); ok {
		pa = ap.About(ctx, svc, st)
	}
	if pa == nil {
		pa = &providerAbout{}
	}

	key := svc.UpdatedAt.String()
	m.aboutC.mu.Lock()
	ent, ok := m.aboutC.entries[svc.ID]
	m.aboutC.mu.Unlock()
	var out ServiceAbout
	if ok && !fresh && ent.key == key && time.Since(ent.at) < aboutIntroTTL {
		out = ent.intro
	} else {
		out = m.introduce(ctx, p, svc, st, pa)
		m.aboutC.mu.Lock()
		if m.aboutC.entries == nil {
			m.aboutC.entries = map[string]aboutEntry{}
		}
		m.aboutC.entries[svc.ID] = aboutEntry{at: time.Now(), key: key, intro: out}
		m.aboutC.mu.Unlock()
	}
	out.Facts = append(append([]AboutFact{}, out.Facts...), pa.Facts...)
	out.Health = m.healthCheck(ctx, p, svc, snap, pa)
	out.Issues, out.IssuesSource = m.recentIssues(ctx, p, svc)
	out.CheckedAt = time.Now()
	return &out
}

func (m *Module) forgetAbout(id string) {
	m.aboutC.mu.Lock()
	delete(m.aboutC.entries, id)
	m.aboutC.mu.Unlock()
}

// introduce gathers the slow-changing introduction: what the program is, where it comes from.
func (m *Module) introduce(ctx context.Context, p Provider, svc *store.LocalService, st *Status, pa *providerAbout) ServiceAbout {
	out := ServiceAbout{Homepage: pa.Homepage, Docs: pa.Docs, Package: pa.Package}

	// The program behind the service.
	var spec *launchSpec
	if ls, ok := p.(launchSpecer); ok {
		spec = ls.LaunchSpec(ctx, svc)
	}
	binary := pa.Binary
	if binary == "" && spec != nil {
		binary = resolveProgram(programToken(spec.Argv))
	}
	if binary == "" && st.MainPID > 0 && p.Kind() != store.LocalKindDocker {
		binary = m.procExe(ctx, int32(st.MainPID))
	}
	out.Binary = binary
	prog := filepath.Base(binary)
	if prog == "." || prog == "/" {
		prog = ""
	}

	pkg := out.Package
	if pkg == nil && binary != "" {
		pkg = m.lookupPackage(ctx, binary)
	}
	// A source checkout describes the app better than the interpreter that runs it: look in the
	// working directory of custom / bound processes first, then next to the program.
	var dirs []string
	ownProc := svc.Kind == store.LocalKindProcess || svc.Kind == store.LocalKindAttach
	if spec != nil && spec.Cwd != "" && ownProc {
		dirs = append(dirs, expandHome(spec.Cwd))
	} else if ownProc && st.MainPID > 0 {
		if cwd := procCwd(ctx, int32(st.MainPID)); cwd != "" {
			dirs = append(dirs, cwd) // a bound process: where it actually runs from
		}
	}
	if binary != "" && (pkg == nil || ownProc) {
		dirs = append(dirs, filepath.Dir(binary))
	}
	projDesc := ""
	out.Project, projDesc = findProject(dirs)
	// The package is only the runtime when the app is a project, an interpreter runs it, or a custom
	// command merely uses base utilities (echo, sh...): its description would not describe the service.
	runtimePkg := pkg != nil && pa.Package == nil &&
		(out.Project != nil || genericRuntimes[prog] || (ownProc && baseUtilPackages[pkg.Name]))
	out.Package = pkg

	// Summary: a Chinese one-liner for well known programs, then the best description available.
	names := []string{prog, strings.TrimSuffix(strings.TrimSuffix(svc.Ref, ".service"), "@"), svc.Name}
	for _, n := range names {
		if genericRuntimes[n] {
			continue // "python3" says nothing about the app: prefer its README / description
		}
		if zh := knownServiceSummary(n); zh != "" {
			out.Summary = zh
			break
		}
	}
	candidates := []string{}
	if projDesc != "" {
		candidates = append(candidates, firstSentence(projDesc))
	}
	candidates = append(candidates, pa.Summary)
	if pkg != nil && !runtimePkg {
		candidates = append(candidates, pkg.Description)
	}
	if prog != "" && out.Project == nil && !runtimePkg {
		candidates = append(candidates, m.manSummary(ctx, prog))
	}
	for _, c := range candidates {
		c = strings.TrimSpace(c)
		if c == "" {
			continue
		}
		if out.Summary == "" {
			out.Summary = c
		} else if out.Description == "" && !strings.EqualFold(c, out.Summary) && out.Project == nil {
			out.Description = c
		}
	}
	if projDesc != "" && projDesc != out.Summary {
		// The summary is the README's first sentence: don't repeat it at the start of the description.
		out.Description = strings.TrimSpace(strings.TrimPrefix(projDesc, out.Summary))
	}
	if out.Summary == "" && genericRuntimes[prog] {
		out.Summary = knownServiceSummary(prog)
	}
	if out.Summary == "" && strings.TrimSpace(svc.Notes) != "" {
		out.Summary = strings.TrimSpace(svc.Notes) // the user's own words, when nothing else is known
	}
	if out.Summary == "" && runtimePkg && out.Project == nil && pkg.Description != "" {
		out.Summary = "由 " + pkg.Name + " 运行：" + pkg.Description // at least say what the program is
	}
	if out.Homepage == "" && pkg != nil && !runtimePkg {
		out.Homepage = pkg.URL
	}

	if binary != "" {
		out.Facts = append(out.Facts, AboutFact{Label: "程序", Value: binary, Mono: true})
	}
	if out.Package != nil && runtimePkg { // a real package is shown as a chip; the runtime is a plain fact
		v := out.Package.Name
		if out.Package.Version != "" {
			v += " " + out.Package.Version
		}
		out.Facts = append(out.Facts, AboutFact{Label: "运行时", Value: out.Package.Manager + " · " + v, Mono: true})
		out.Package = nil
	}
	if out.Project != nil {
		v := out.Project.Dir
		if out.Project.Name != "" {
			v = out.Project.Name + "  (" + out.Project.Dir + ")"
		}
		out.Facts = append(out.Facts, AboutFact{Label: "源码项目", Value: v, Mono: true})
		if out.Project.Version != "" {
			out.Facts = append(out.Facts, AboutFact{Label: "项目版本", Value: out.Project.Version, Mono: true})
		}
	}
	return out
}

func (m *Module) procExe(ctx context.Context, pid int32) string {
	cp := m.col.proc(ctx, pid)
	if cp == nil {
		return ""
	}
	cp.mu.Lock()
	defer cp.mu.Unlock()
	if exe, err := cp.p.ExeWithContext(ctx); err == nil && exe != "" {
		return strings.TrimSuffix(exe, " (deleted)")
	}
	if argv, err := cp.p.CmdlineSliceWithContext(ctx); err == nil {
		return resolveProgram(programToken(argv))
	}
	return ""
}

// resolveProgram turns a program token into an absolute path (PATH lookup for bare names).
func resolveProgram(tok string) string {
	if tok == "" {
		return ""
	}
	tok = expandHome(tok)
	if filepath.IsAbs(tok) {
		return filepath.Clean(tok)
	}
	if !strings.Contains(tok, "/") {
		if p, err := exec.LookPath(tok); err == nil {
			return p
		}
	}
	return ""
}

// lookupPackage finds the system package owning a file.
func (m *Module) lookupPackage(ctx context.Context, path string) *PackageInfo {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	switch {
	case runtime.GOOS == "darwin" || strings.Contains(path, "/Cellar/") || strings.HasPrefix(path, "/opt/homebrew/"):
		return m.brewPackage(ctx, path)
	case m.r.LookPath("pacman"):
		b, err := m.r.Run(ctx, Cmd{Name: "pacman", Args: []string{"-Qoq", "--", path}})
		name := strings.TrimSpace(firstLine(string(b)))
		if err != nil || name == "" {
			return nil
		}
		b, err = m.r.Run(ctx, Cmd{Name: "pacman", Args: []string{"-Qi", "--", name}})
		if err != nil {
			return &PackageInfo{Manager: "pacman", Name: name}
		}
		kv := parseColonFields(string(b))
		return &PackageInfo{Manager: "pacman", Name: name, Version: kv["Version"], Description: kv["Description"], URL: kv["URL"]}
	case m.r.LookPath("dpkg-query"):
		b, err := m.r.Run(ctx, Cmd{Name: "dpkg", Args: []string{"-S", "--", path}})
		if err != nil {
			return nil
		}
		name, _, ok := strings.Cut(firstLine(string(b)), ":")
		name = strings.TrimSpace(strings.Split(name, ",")[0])
		if !ok || name == "" {
			return nil
		}
		b, err = m.r.Run(ctx, Cmd{Name: "dpkg-query", Args: []string{"-W", "-f=${Version}\t${Homepage}\t${binary:Summary}", "--", name}})
		pi := &PackageInfo{Manager: "dpkg", Name: name}
		if err == nil {
			f := strings.SplitN(string(b), "\t", 3)
			if len(f) == 3 {
				pi.Version, pi.URL, pi.Description = f[0], f[1], strings.TrimSpace(f[2])
			}
		}
		return pi
	case m.r.LookPath("rpm"):
		b, err := m.r.Run(ctx, Cmd{Name: "rpm", Args: []string{"-qf", "--qf", "%{NAME}\t%{VERSION}-%{RELEASE}\t%{URL}\t%{SUMMARY}\n", "--", path}})
		if err != nil {
			return nil
		}
		f := strings.SplitN(firstLine(string(b)), "\t", 4)
		if len(f) != 4 || strings.Contains(f[0], " ") {
			return nil
		}
		return &PackageInfo{Manager: "rpm", Name: f[0], Version: f[1], URL: f[2], Description: f[3]}
	}
	return nil
}

var cellarRe = regexp.MustCompile(`/(?:Cellar|opt)/([^/]+)/`)

func (m *Module) brewPackage(ctx context.Context, path string) *PackageInfo {
	mm := cellarRe.FindStringSubmatch(path)
	if mm == nil || !m.r.LookPath("brew") {
		return nil
	}
	return brewInfo(ctx, m.r, mm[1])
}

func brewInfo(ctx context.Context, r Runner, name string) *PackageInfo {
	b, err := r.Run(ctx, Cmd{Name: "brew", Args: []string{"info", "--json=v2", "--", name}})
	if err != nil {
		return nil
	}
	var doc struct {
		Formulae []struct {
			Name      string `json:"name"`
			Desc      string `json:"desc"`
			Homepage  string `json:"homepage"`
			Installed []struct {
				Version string `json:"version"`
			} `json:"installed"`
		} `json:"formulae"`
	}
	if json.Unmarshal(b, &doc) != nil || len(doc.Formulae) == 0 {
		return nil
	}
	f := doc.Formulae[0]
	pi := &PackageInfo{Manager: "brew", Name: f.Name, Description: f.Desc, URL: f.Homepage}
	if len(f.Installed) > 0 {
		pi.Version = f.Installed[0].Version
	}
	return pi
}

// manSummary returns the whatis line of a program ("OpenSSH daemon").
func (m *Module) manSummary(ctx context.Context, prog string) string {
	if !m.r.LookPath("man") {
		return ""
	}
	b, err := m.r.Run(ctx, Cmd{Name: "man", Args: []string{"-f", "--", prog}})
	if err != nil {
		return ""
	}
	return parseWhatis(string(b), prog)
}

// parseWhatis picks the section 8 / 1 entry of `man -f` output: "sshd (8) - OpenSSH daemon".
func parseWhatis(out, prog string) string {
	best, bestRank := "", 99
	for _, line := range strings.Split(out, "\n") {
		head, desc, ok := strings.Cut(line, " - ")
		if !ok {
			continue
		}
		head = strings.TrimSpace(head)
		name, sect, _ := strings.Cut(head, " ")
		if !strings.EqualFold(strings.TrimSpace(strings.Split(name, ",")[0]), prog) {
			continue
		}
		rank := 5
		switch {
		case strings.Contains(sect, "(8"):
			rank = 0
		case strings.Contains(sect, "(1"):
			rank = 1
		}
		if rank < bestRank {
			best, bestRank = strings.TrimSpace(desc), rank
		}
	}
	return best
}

// findProject looks for a source checkout next to the program (bin/ → project root) or in the working dir.
func findProject(dirs []string) (*ProjectInfo, string) {
	seen := map[string]bool{}
	for _, start := range dirs {
		dir := start
		for i := 0; i < 3 && dir != "/" && dir != "." && dir != ""; i++ {
			if seen[dir] || isSystemDir(dir) {
				break
			}
			seen[dir] = true
			if pi, desc := inspectProjectDir(dir); pi != nil {
				return pi, desc
			}
			dir = filepath.Dir(dir)
		}
	}
	return nil, ""
}

func isSystemDir(dir string) bool {
	home, _ := os.UserHomeDir()
	if dir == home {
		return true
	}
	for _, p := range []string{"/usr", "/bin", "/sbin", "/lib", "/etc", "/System", "/Library", "/opt/homebrew", "/var/lib"} {
		if dir == p || strings.HasPrefix(dir, p+"/") {
			return true
		}
	}
	return false
}

func inspectProjectDir(dir string) (*ProjectInfo, string) {
	pi := &ProjectInfo{Dir: dir}
	found := false
	if b, err := os.ReadFile(filepath.Join(dir, "go.mod")); err == nil {
		found = true
		for _, line := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(line, "module ") {
				pi.Name = strings.TrimSpace(strings.TrimPrefix(line, "module "))
				break
			}
		}
	}
	desc := ""
	if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pj struct {
			Name, Version, Description string
		}
		if json.Unmarshal(b, &pj) == nil {
			found = true
			pi.Name, pi.Version, desc = firstNonEmpty(pi.Name, pj.Name), pj.Version, pj.Description
		}
	}
	for _, f := range []string{"Cargo.toml", "pyproject.toml"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err == nil {
			found = true
			kv := parseTomlTop(string(b))
			pi.Name = firstNonEmpty(pi.Name, kv["name"])
			pi.Version = firstNonEmpty(pi.Version, kv["version"])
			desc = firstNonEmpty(desc, kv["description"])
		}
	}
	for _, f := range []string{"README.md", "README.zh-CN.md", "README_zh.md", "README", "readme.md", "README.rst"} {
		path := filepath.Join(dir, f)
		if b, err := readHead(path, 64<<10); err == nil {
			found = true
			pi.Readme = path
			if d := readmeIntro(string(b)); d != "" {
				desc = d
			}
			break
		}
	}
	if !found {
		return nil, ""
	}
	return pi, desc
}

func readHead(path string, n int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, n))
}

var (
	mdLinkRe  = regexp.MustCompile(`!?\[([^\]]*)\]\([^)]*\)`)
	mdEmphRe  = regexp.MustCompile("(\\*\\*|__|`)")
	htmlTagRe = regexp.MustCompile(`<[^>]+>`)
)

// readmeIntro returns the first prose paragraph of a README (skipping title, badges, HTML and lists).
func readmeIntro(md string) string {
	var para []string
	inCode := false
	for _, line := range strings.Split(md, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			inCode = !inCode
			continue
		}
		if inCode {
			continue
		}
		skip := t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[![") || strings.HasPrefix(t, "![") ||
			strings.HasPrefix(t, "<") || strings.HasPrefix(t, "|") || strings.HasPrefix(t, "---") || strings.HasPrefix(t, "===") ||
			strings.HasPrefix(t, "- ") || strings.HasPrefix(t, "* ") || strings.HasPrefix(t, ">")
		if skip {
			if len(para) > 0 {
				break
			}
			continue
		}
		para = append(para, t)
	}
	s := strings.Join(para, " ")
	s = mdLinkRe.ReplaceAllString(s, "$1")
	s = mdEmphRe.ReplaceAllString(s, "")
	s = htmlTagRe.ReplaceAllString(s, "")
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 600 {
		s = string(r[:600]) + "…"
	}
	return s
}

// firstSentence cuts a paragraph at its first sentence end (Chinese or English).
func firstSentence(s string) string {
	r := []rune(s)
	for i, c := range r {
		if c == '。' || c == '！' || (c == '.' && (i+1 == len(r) || r[i+1] == ' ')) {
			return string(r[:i+1])
		}
		if i > 160 {
			return string(r[:i]) + "…"
		}
	}
	return s
}

func parseTomlTop(s string) map[string]string {
	out := map[string]string{}
	section := ""
	for _, line := range strings.Split(s, "\n") {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "[") {
			section = t
			continue
		}
		if section != "[package]" && section != "[project]" && section != "[tool.poetry]" {
			continue
		}
		if k, v, ok := strings.Cut(t, "="); ok {
			k = strings.TrimSpace(k)
			v = strings.Trim(strings.TrimSpace(v), `"'`)
			if _, dup := out[k]; !dup {
				out[k] = v
			}
		}
	}
	return out
}

// parseColonFields parses "Key   : value" blocks (pacman -Qi), joining continuation lines.
func parseColonFields(s string) map[string]string {
	out := map[string]string{}
	for _, line := range strings.Split(s, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok || strings.HasPrefix(line, " ") {
			continue
		}
		out[strings.TrimSpace(k)] = strings.TrimSpace(v)
	}
	return out
}

func firstLine(s string) string {
	line, _, _ := strings.Cut(s, "\n")
	return strings.TrimSpace(line)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// healthCheck turns the live status into findings: failures, restart loops, stale configuration, load.
func (m *Module) healthCheck(ctx context.Context, p Provider, svc *store.LocalService, snap *Snapshot, pa *providerAbout) []HealthItem {
	st := snap.Status
	var out []HealthItem
	add := func(level, format string, a ...any) {
		out = append(out, HealthItem{Level: level, Text: fmt.Sprintf(format, a...)})
	}

	switch st.State {
	case StateFailed:
		msg := "服务处于失败状态"
		if st.ExitCode != nil {
			msg += fmt.Sprintf("，上次退出码 %d", *st.ExitCode)
		}
		if st.Error != "" {
			msg += "：" + st.Error
		}
		add("error", "%s", msg+"。可在「日志」中查看失败原因")
	case StateNotFound:
		add("error", "找不到该服务（可能已卸载或被删除）")
	case StateStopped:
		if st.Enabled == "enabled" {
			add("warn", "已设置开机自启，但当前没有运行")
		} else {
			add("info", "服务当前未运行")
		}
	case StateStarting:
		add("info", "服务正在启动%s", suffixIf(st.SubState))
	case StateUnknown:
		if st.Error != "" {
			add("warn", "无法获取运行状态：%s", st.Error)
		}
	}
	if st.Error != "" && st.State != StateFailed && st.State != StateUnknown {
		add("warn", "%s", st.Error)
	}
	out = append(out, pa.Health...)

	if st.State == StateRunning {
		if strings.Contains(st.SubState, "已自动重启") {
			add("warn", "%s，进程可能在反复崩溃", st.SubState)
		}
		if (svc.Kind == store.LocalKindSystemd || svc.Kind == store.LocalKindLaunchd) && st.Enabled == "disabled" {
			add("info", "未设置开机自启，重启机器后不会自动运行")
		}
		if snap.Usage.MemPct >= 40 {
			add("warn", "内存占用较高：%.1f%% 的物理内存", snap.Usage.MemPct)
		}
		if avg, n := m.recentCPU(svc.ID, 5*time.Minute); n >= 3 && avg >= 85 {
			add("warn", "最近 5 分钟平均 CPU %.0f%%，负载持续偏高", avg)
		}
		// Configuration edited after the service started: the change is not live yet.
		if !st.Since.IsZero() && svc.Kind != store.LocalKindDocker {
			for _, d := range m.detectConfigs(ctx, p, svc, false) {
				if fi, err := os.Stat(d.Path); err == nil && fi.ModTime().After(st.Since.Add(2*time.Second)) {
					add("warn", "配置文件 %s 在服务启动后修改过（%s），重启服务后才会生效", filepath.Base(d.Path), fi.ModTime().Format("01-02 15:04"))
				}
			}
		}
	}

	bad := false
	for _, h := range out {
		if h.Level == "warn" || h.Level == "error" {
			bad = true
			break
		}
	}
	if st.State == StateRunning && !bad {
		msg := "运行正常"
		if !st.Since.IsZero() {
			msg += "，已连续运行 " + humanDuration(time.Since(st.Since))
		}
		if len(snap.Usage.Ports) > 0 {
			ports := make([]string, 0, len(snap.Usage.Ports))
			for _, pt := range snap.Usage.Ports {
				ports = append(ports, ":"+strconv.Itoa(pt))
			}
			msg += "，监听 " + strings.Join(ports, " ")
		}
		out = append([]HealthItem{{Level: "ok", Text: msg}}, out...)
	}
	return out
}

func suffixIf(s string) string {
	if s == "" {
		return ""
	}
	return "（" + s + "）"
}

func (m *Module) recentCPU(id string, window time.Duration) (float64, int) {
	cut := time.Now().Add(-window).UnixMilli()
	sum, n := 0.0, 0
	for _, pt := range m.history(id) {
		if pt.T >= cut {
			sum += pt.CPU
			n++
		}
	}
	if n == 0 {
		return 0, 0
	}
	return sum / float64(n), n
}

func humanDuration(d time.Duration) string {
	switch {
	case d >= 48*time.Hour:
		return fmt.Sprintf("%d 天", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d 小时 %d 分", int(d.Hours()), int(d.Minutes())%60)
	case d >= time.Minute:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%d 秒", int(d.Seconds()))
}

var (
	issueErrRe  = regexp.MustCompile(`(?i)\b(error|err|fatal|panic|exception|traceback|failed|failure|crit(ical)?|segfault|oom)\b|错误|失败|异常`)
	issueWarnRe = regexp.MustCompile(`(?i)\b(warn(ing)?|deprecated|timeout|timed out|refused|denied)\b|警告|超时`)
)

const maxIssues = 8

// recentIssues returns the latest warning / error lines of the service's logs.
func (m *Module) recentIssues(ctx context.Context, p Provider, svc *store.LocalService) ([]LogIssue, string) {
	if ir, ok := p.(issueReader); ok {
		return ir.RecentIssues(ctx, svc, maxIssues)
	}
	lctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	rc, err := p.Logs(lctx, svc, false, 400)
	if err != nil {
		return []LogIssue{}, ""
	}
	defer rc.Close()
	return scanIssues(io.LimitReader(rc, 512<<10), maxIssues), "最近 400 行日志"
}

func scanIssues(r io.Reader, n int) []LogIssue {
	var out []LogIssue
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "==>") { // tail headers
			continue
		}
		level := ""
		switch {
		case issueErrRe.MatchString(line):
			level = "error"
		case issueWarnRe.MatchString(line):
			level = "warn"
		default:
			continue
		}
		if r := []rune(line); len(r) > 400 {
			line = string(r[:400]) + "…"
		}
		out = append(out, LogIssue{Level: level, Text: line})
		if len(out) > n {
			out = out[1:]
		}
	}
	if out == nil {
		out = []LogIssue{}
	}
	return out
}

// knownServiceSummaries are Chinese one-liners for well known programs / units.
var knownServiceSummaries = map[string]string{
	"sshd":                     "OpenSSH 服务端：提供 SSH 远程登录、命令执行与文件传输（scp / sftp）",
	"ssh":                      "OpenSSH 服务端：提供 SSH 远程登录、命令执行与文件传输（scp / sftp）",
	"nginx":                    "Nginx：高性能 HTTP 服务器与反向代理 / 负载均衡",
	"caddy":                    "Caddy：自动申请 HTTPS 证书的 Web 服务器与反向代理",
	"httpd":                    "Apache HTTP Server：经典 Web 服务器",
	"apache2":                  "Apache HTTP Server：经典 Web 服务器",
	"haproxy":                  "HAProxy：TCP / HTTP 负载均衡与反向代理",
	"traefik":                  "Traefik：面向容器的云原生反向代理与负载均衡",
	"redis-server":             "Redis：内存键值数据库，常用作缓存、队列与会话存储",
	"redis":                    "Redis：内存键值数据库，常用作缓存、队列与会话存储",
	"valkey-server":            "Valkey：Redis 兼容的内存键值数据库",
	"postgres":                 "PostgreSQL：功能完备的开源关系型数据库",
	"postgresql":               "PostgreSQL：功能完备的开源关系型数据库",
	"mysqld":                   "MySQL：开源关系型数据库",
	"mysql":                    "MySQL：开源关系型数据库",
	"mariadbd":                 "MariaDB：MySQL 兼容的开源关系型数据库",
	"mariadb":                  "MariaDB：MySQL 兼容的开源关系型数据库",
	"mongod":                   "MongoDB：文档型 NoSQL 数据库",
	"memcached":                "Memcached：分布式内存缓存",
	"rabbitmq-server":          "RabbitMQ：AMQP 消息队列",
	"etcd":                     "etcd：分布式一致性键值存储（Kubernetes 的配置中心）",
	"elasticsearch":            "Elasticsearch：分布式全文搜索与分析引擎",
	"dockerd":                  "Docker 守护进程：管理镜像、容器、网络与存储卷",
	"docker":                   "Docker 守护进程：管理镜像、容器、网络与存储卷",
	"containerd":               "containerd：容器运行时，Docker / Kubernetes 的底层",
	"podman":                   "Podman：无守护进程的容器引擎",
	"kubelet":                  "kubelet：Kubernetes 节点代理，负责运行 Pod",
	"prometheus":               "Prometheus：时序监控与告警系统",
	"grafana-server":           "Grafana：监控数据可视化面板",
	"node_exporter":            "Node Exporter：向 Prometheus 暴露主机指标",
	"loki":                     "Grafana Loki：日志聚合系统",
	"promtail":                 "Promtail：采集日志并推送到 Loki",
	"tailscaled":               "Tailscale：基于 WireGuard 的组网 / VPN 守护进程",
	"wg-quick":                 "WireGuard：内核级 VPN 隧道",
	"cloudflared":              "Cloudflare Tunnel：把本地服务安全地暴露到公网",
	"frpc":                     "frp 客户端：内网穿透",
	"frps":                     "frp 服务端：内网穿透",
	"clash":                    "Clash：基于规则的代理客户端",
	"mihomo":                   "mihomo（Clash.Meta）：基于规则的代理内核",
	"sing-box":                 "sing-box：通用代理平台",
	"xray":                     "Xray：代理工具（VLESS / VMess / Trojan 等）",
	"v2ray":                    "V2Ray：代理工具",
	"dnsmasq":                  "dnsmasq：轻量 DNS 转发与 DHCP 服务",
	"unbound":                  "Unbound：递归 DNS 解析服务器",
	"named":                    "BIND：权威 / 递归 DNS 服务器",
	"systemd-resolved":         "systemd-resolved：本机 DNS 解析与缓存",
	"systemd-journald":         "systemd-journald：系统日志服务，收集内核、服务与应用日志",
	"journald":                 "systemd-journald：系统日志服务，收集内核、服务与应用日志",
	"systemd-timesyncd":        "systemd-timesyncd：通过 NTP 同步系统时间",
	"timesyncd":                "systemd-timesyncd：通过 NTP 同步系统时间",
	"chronyd":                  "chrony：NTP 时间同步服务",
	"systemd-logind":           "systemd-logind：管理用户登录会话、电源键与休眠",
	"systemd-networkd":         "systemd-networkd：网络配置管理",
	"NetworkManager":           "NetworkManager：网络连接管理（有线、Wi-Fi、VPN）",
	"systemd-udevd":            "systemd-udevd：设备热插拔与设备节点管理",
	"dbus-daemon":              "D-Bus：进程间消息总线",
	"dbus-broker":              "D-Bus：进程间消息总线",
	"polkitd":                  "polkit：系统权限授权服务",
	"cupsd":                    "CUPS：打印服务",
	"bluetoothd":               "BlueZ：蓝牙服务",
	"avahi-daemon":             "Avahi：局域网服务发现（mDNS / Bonjour）",
	"cron":                     "cron：定时任务调度",
	"crond":                    "cron：定时任务调度",
	"rsyslogd":                 "rsyslog：系统日志转发与存储",
	"smbd":                     "Samba：Windows 文件共享（SMB）",
	"vsftpd":                   "vsftpd：FTP 服务器",
	"postfix":                  "Postfix：邮件传输代理（SMTP）",
	"php-fpm":                  "PHP-FPM：PHP FastCGI 进程管理器",
	"gitea":                    "Gitea：轻量自托管 Git 服务",
	"minio":                    "MinIO：S3 兼容的对象存储",
	"ollama":                   "Ollama：本地运行大语言模型",
	"syncthing":                "Syncthing：多设备间的文件同步",
	"pipewire":                 "PipeWire：音视频流服务",
	"wireplumber":              "WirePlumber：PipeWire 会话管理器",
	"pulseaudio":               "PulseAudio：音频服务",
	"influxd":                  "InfluxDB：时序数据库",
	"wpa_supplicant":           "wpa_supplicant：Wi-Fi 认证与连接",
	"systemd-oomd":             "systemd-oomd：内存压力过高时主动结束进程，避免系统卡死",
	"systemd-coredump":         "systemd-coredump：收集程序崩溃转储",
	"systemd-homed":            "systemd-homed：用户主目录管理",
	"code-server":              "code-server：在浏览器中运行的 VS Code",
	"jupyter":                  "Jupyter：交互式笔记本服务",
	"node":                     "Node.js 应用进程",
	"python":                   "Python 应用进程",
	"python3":                  "Python 应用进程",
	"java":                     "Java 应用进程",
	"bun":                      "Bun 应用进程",
	"deno":                     "Deno 应用进程",
	"uvicorn":                  "Uvicorn：Python ASGI Web 服务",
	"gunicorn":                 "Gunicorn：Python WSGI Web 服务",
	"dashbord":                 "Dashbord：本机运行的部署与运维面板",
	"systemd-journal-remote":   "systemd-journal-remote：接收远程主机推送的日志",
	"accounts-daemon":          "AccountsService：用户账户信息服务",
	"upowerd":                  "UPower：电源与电池状态服务",
	"thermald":                 "thermald：CPU 温度控制",
	"fwupd":                    "fwupd：固件更新服务",
	"snapd":                    "snapd：Snap 软件包管理服务",
	"systemd-machined":         "systemd-machined：虚拟机与容器注册服务",
	"libvirtd":                 "libvirt：虚拟化管理（KVM / QEMU）",
	"qemu-system-x86_64":       "QEMU：虚拟机",
	"com.docker.backend":       "Docker Desktop 后台服务",
	"mDNSResponder":            "mDNSResponder：macOS 的 DNS 与 Bonjour 服务",
	"homebrew.mxcl.nginx":      "Nginx：高性能 HTTP 服务器与反向代理 / 负载均衡",
	"homebrew.mxcl.redis":      "Redis：内存键值数据库，常用作缓存、队列与会话存储",
	"homebrew.mxcl.postgresql": "PostgreSQL：功能完备的开源关系型数据库",
}

// baseUtilPackages provide shell building blocks; a custom command using them says nothing about the app.
var baseUtilPackages = map[string]bool{
	"coreutils": true, "bash": true, "dash": true, "zsh": true, "busybox": true, "util-linux": true,
	"procps-ng": true, "procps": true, "findutils": true, "grep": true, "sed": true, "gawk": true, "debianutils": true,
}

// genericRuntimes run arbitrary applications: their own description is a last resort.
var genericRuntimes = map[string]bool{
	"node": true, "python": true, "python3": true, "java": true, "ruby": true, "bun": true, "deno": true,
	"php": true, "perl": true, "dotnet": true, "uvicorn": true, "gunicorn": true, "npm": true, "pnpm": true, "yarn": true,
}

func knownServiceSummary(name string) string {
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}
	if s, ok := knownServiceSummaries[name]; ok {
		return s
	}
	// postgresql@16 / postgresql-16 / redis-server@6379 style names
	base := strings.FieldsFunc(name, func(r rune) bool { return r == '@' || r == '.' })
	if len(base) > 0 {
		if s, ok := knownServiceSummaries[base[0]]; ok {
			return s
		}
		trimmed := strings.TrimRight(base[0], "-0123456789")
		if s, ok := knownServiceSummaries[trimmed]; ok {
			return s
		}
	}
	return ""
}

// previewAbout introduces a discover candidate that is not managed yet, so the user can tell what a
// service does before adopting it. Only the slow-changing introduction is built (no health / logs).
func (m *Module) previewAbout(ctx context.Context, c Candidate) (*ServiceAbout, error) {
	p, ok := m.provider(c.Kind)
	if !ok || !p.Available() {
		return nil, fmt.Errorf("当前系统不支持该类型（%s）", c.Kind)
	}
	svc := &store.LocalService{Kind: c.Kind, Ref: c.Ref, Scope: c.Scope, Name: c.Name}
	svc.Spec.Engine = c.Engine
	if c.Kind == store.LocalKindAttach {
		switch {
		case c.PID > 0:
			svc.Spec.Match = store.LocalMatchRule{PID: c.PID}
		case c.Match != nil:
			svc.Spec.Match = *c.Match
		}
		if svc.Spec.Match.IsEmpty() {
			return nil, errors.New("缺少进程匹配规则")
		}
	} else if !previewRefRe.MatchString(c.Ref) || strings.HasPrefix(c.Ref, "-") {
		return nil, errors.New("无效的服务标识")
	}
	if c.Scope != "" && c.Scope != "system" && c.Scope != "user" {
		return nil, errors.New("无效的 scope")
	}

	key := "preview|" + c.Kind + "|" + c.Scope + "|" + c.Engine + "|" + c.Ref + "|" + strconv.Itoa(c.PID)
	m.aboutC.mu.Lock()
	ent, hit := m.aboutC.entries[key]
	m.aboutC.mu.Unlock()
	if hit && time.Since(ent.at) < aboutIntroTTL {
		out := ent.intro
		return &out, nil
	}

	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	st, err := p.Status(ctx, svc)
	if err != nil || st == nil {
		st = &Status{}
	}
	pa := &providerAbout{}
	if ap, ok := p.(aboutProvider); ok {
		if v := ap.About(ctx, svc, st); v != nil {
			pa = v
		}
	}
	out := m.introduce(ctx, p, svc, st, pa)
	out.Facts = append(append([]AboutFact{}, out.Facts...), pa.Facts...)
	if out.Summary == "" && c.Description != "" && c.Kind != store.LocalKindAttach {
		out.Summary = c.Description
	}
	out.Health, out.Issues = []HealthItem{}, []LogIssue{}
	out.CheckedAt = time.Now()

	m.aboutC.mu.Lock()
	if m.aboutC.entries == nil {
		m.aboutC.entries = map[string]aboutEntry{}
	}
	if len(m.aboutC.entries) > 500 {
		for k := range m.aboutC.entries {
			if strings.HasPrefix(k, "preview|") {
				delete(m.aboutC.entries, k)
			}
		}
	}
	m.aboutC.entries[key] = aboutEntry{at: time.Now(), intro: out}
	m.aboutC.mu.Unlock()
	return &out, nil
}

var previewRefRe = regexp.MustCompile(`^[A-Za-z0-9@._:+\-/\\]{1,200}$`)

// procCwd is the working directory of a running process ("" when unreadable, or when it is just
// the home directory, which says nothing about the program).
func procCwd(ctx context.Context, pid int32) string {
	pr, err := process.NewProcessWithContext(ctx, pid)
	if err != nil {
		return ""
	}
	cwd, err := pr.CwdWithContext(ctx)
	if err != nil || cwd == "" {
		return ""
	}
	if home, _ := os.UserHomeDir(); home != "" && filepath.Clean(cwd) == filepath.Clean(home) {
		return ""
	}
	return cwd
}
