package proxyd

// One-click install / adopt of proxyd on this machine (Linux, systemd, root service).
//
//   - Adopt: a proxyd.service already exists → read api-listen / api-secret from the config file
//     named in its ExecStart (via sudo), start it if stopped, and save the connection settings.
//   - Install: download the latest GitHub release for this architecture, verify SHA256SUMS,
//     install /usr/local/bin/proxyd, write a minimal config with a random api-secret (an existing
//     config is kept), register proxyd.service and start it.
//
// Root steps run through the local runner with the sudo password saved in 本机服务 · 设置.

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"dashbord/internal/cmdkit"
	"dashbord/internal/connector"
)

const (
	defaultConfigPath = "/root/.config/proxyd/config.yaml"
	installBinPath    = "/usr/local/bin/proxyd"
	unitName          = "proxyd.service"
	unitPath          = "/etc/systemd/system/proxyd.service"
	defaultReleaseAPI = "https://api.github.com/repos/tp-life/proxyd/releases/latest"
	defaultAPIListen  = "127.0.0.1:19091"
)

// installPorts are the loopback ports a fresh config uses; they must be free before installing.
var installPorts = []string{"127.0.0.1:19091", "127.0.0.1:19090", "127.0.0.1:41999"}

type unitState struct {
	Loaded     bool
	Active     bool
	Binary     string
	ConfigPath string
}

// parseUnitShow parses `systemctl show -p LoadState -p ActiveState -p ExecStart`.
func parseUnitShow(out string) unitState {
	var u unitState
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "LoadState":
			u.Loaded = v == "loaded"
		case "ActiveState":
			u.Active = v == "active" || v == "activating" || v == "reloading"
		case "ExecStart":
			u.Binary, u.ConfigPath = parseExecStart(v)
		}
	}
	return u
}

// parseExecStart extracts the binary and the -c/--config argument from systemd's ExecStart value
// ("{ path=/x ; argv[]=/x serve -c /y ; ... }"). Quoted argv elements are unquoted.
func parseExecStart(v string) (bin, cfg string) {
	i := strings.Index(v, "argv[]=")
	if i < 0 {
		return "", ""
	}
	argv := v[i+len("argv[]="):]
	if j := strings.Index(argv, " ;"); j >= 0 {
		argv = argv[:j]
	}
	fields := strings.Fields(argv)
	for n := range fields {
		fields[n] = strings.Trim(fields[n], `"'`)
	}
	if len(fields) == 0 {
		return "", ""
	}
	bin = fields[0]
	for n := 1; n < len(fields); n++ {
		f := fields[n]
		switch {
		case (f == "-c" || f == "--config" || f == "-config") && n+1 < len(fields):
			cfg = fields[n+1]
		case strings.HasPrefix(f, "-c="), strings.HasPrefix(f, "--config="):
			cfg = f[strings.Index(f, "=")+1:]
		}
	}
	return bin, cfg
}

// parseConfigKeys reads top-level scalar keys from a proxyd YAML config without a YAML library.
func parseConfigKeys(raw string, keys ...string) map[string]string {
	want := map[string]bool{}
	for _, k := range keys {
		want[k] = true
	}
	out := map[string]string{}
	sc := bufio.NewScanner(strings.NewReader(raw))
	for sc.Scan() {
		line := sc.Text()
		if line == "" || line[0] == ' ' || line[0] == '\t' || line[0] == '#' {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok || !want[strings.TrimSpace(k)] {
			continue
		}
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, `"`) || strings.HasPrefix(v, `'`) {
			q := v[:1]
			if end := strings.Index(v[1:], q); end >= 0 {
				v = v[1 : 1+end]
			}
		} else if c := strings.Index(v, " #"); c >= 0 {
			v = strings.TrimSpace(v[:c])
		}
		out[strings.TrimSpace(k)] = v
	}
	return out
}

// apiURL turns an api-listen value into a URL dashbord can reach.
func apiURL(listen string) string {
	if listen == "" {
		listen = defaultAPIListen
	}
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "http://" + defaultAPIListen
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port)
}

func renderConfig(secret string) string {
	return `# 由 dashbord 生成（dashbord-managed）。日常设置请在 dashbord 的 proxyd 模块中修改。
listen: 127.0.0.1
port-range: [42000, 42100]
mixed-port: 41999
mode: rule
log-level: info
external-controller: 127.0.0.1:19090
api-listen: ` + defaultAPIListen + `
api-secret: "` + secret + `"
rules:
  - GEOSITE,cn,DIRECT
  - GEOIP,CN,DIRECT,no-resolve
  - MATCH,PROXY
`
}

func renderUnit(bin, cfg string) string {
	return `[Unit]
Description=proxyd — multi-node port-mapping proxy (installed by dashbord)
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
User=root
Environment=HOME=/root
ExecStart=` + bin + ` serve -c ` + cfg + `
Restart=on-failure
RestartSec=5
LimitNOFILE=1048576

[Install]
WantedBy=multi-user.target
`
}

func (p *Integration) runner() (cmdkit.Runner, error) {
	if p.Local == nil {
		return nil, errors.New("本机命令执行器未配置")
	}
	return p.Local, nil
}

func (p *Integration) unitState(ctx context.Context, r cmdkit.Runner) unitState {
	out, err := r.Run(ctx, cmdkit.Cmd{Name: "systemctl", Args: []string{"show", unitName, "-p", "LoadState", "-p", "ActiveState", "-p", "ExecStart", "--no-pager"}})
	if err != nil {
		return unitState{}
	}
	return parseUnitShow(string(out))
}

func binaryVersion(ctx context.Context, r cmdkit.Runner, bin string) string {
	if bin == "" {
		return ""
	}
	out, err := r.Run(ctx, cmdkit.Cmd{Name: bin, Args: []string{"version"}})
	if err != nil {
		return ""
	}
	f := strings.Fields(string(out))
	if len(f) >= 2 && f[0] == "proxyd" {
		return f[1]
	}
	return ""
}

// lookupBinary finds an installed proxyd binary (replaceable in tests).
var lookupBinary = findBinary

func findBinary() string {
	if p, err := exec.LookPath("proxyd"); err == nil {
		return p
	}
	if st, err := os.Stat(installBinPath); err == nil && !st.IsDir() {
		return installBinPath
	}
	return ""
}

// Detect implements connector.Installer.
func (p *Integration) Detect(ctx context.Context) connector.InstallInfo {
	if runtime.GOOS != "linux" {
		return connector.InstallInfo{Message: "自动安装目前仅支持 Linux（systemd）"}
	}
	r, err := p.runner()
	if err != nil {
		return connector.InstallInfo{Message: err.Error()}
	}
	if !r.LookPath("systemctl") {
		return connector.InstallInfo{Message: "未找到 systemctl，自动安装需要 systemd"}
	}
	u := p.unitState(ctx, r)
	info := connector.InstallInfo{Supported: true, Action: "install", Running: u.Active}
	bin := u.Binary
	if u.Loaded {
		info.Installed, info.Action = true, "adopt"
		info.Message = "检测到已安装的 proxyd 服务（" + unitName + "），将读取其配置并接入"
	} else if bin = lookupBinary(); bin != "" {
		info.Installed = true
		info.Message = "检测到 proxyd 程序（" + bin + "），将为它生成配置并注册系统服务"
	} else {
		info.Message = "将从 GitHub Release 下载最新版 proxyd 并注册为系统服务（root 运行）"
	}
	info.Version = binaryVersion(ctx, r, bin)
	return info
}

func (p *Integration) sudo(ctx context.Context, r cmdkit.Runner, name string, args ...string) error {
	out, err := r.Run(ctx, cmdkit.Cmd{Name: name, Args: args, Sudo: true})
	if err != nil {
		if errors.Is(err, cmdkit.ErrSudoRequired) {
			return err
		}
		msg := strings.TrimSpace(string(out))
		if msg != "" {
			return fmt.Errorf("%s %s: %v（%s）", name, strings.Join(args, " "), err, msg)
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// writeRootFile writes content to a temp file and installs it as root with the given mode.
func (p *Integration) writeRootFile(ctx context.Context, r cmdkit.Runner, dir, dest, mode, content string) error {
	tmp := filepath.Join(dir, path.Base(dest))
	if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return p.sudo(ctx, r, "install", "-D", "-m", mode, tmp, dest)
}

func randomSecret() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// Install implements connector.Installer.
func (p *Integration) Install(ctx context.Context, logf func(string, ...any)) (connector.InstallResult, error) {
	var res connector.InstallResult
	if runtime.GOOS != "linux" {
		return res, errors.New("自动安装目前仅支持 Linux（systemd）")
	}
	r, err := p.runner()
	if err != nil {
		return res, err
	}
	logf("[检查] 获取 root 权限…")
	if err := p.sudo(ctx, r, "true"); err != nil {
		return res, err
	}
	dir, err := os.MkdirTemp("", "dashbord-proxyd-")
	if err != nil {
		return res, err
	}
	defer os.RemoveAll(dir)

	u := p.unitState(ctx, r)
	cfgPath := defaultConfigPath
	if u.Loaded {
		logf("[接入] 已存在 %s（%s）", unitName, u.Binary)
		if u.ConfigPath != "" {
			cfgPath = u.ConfigPath
		}
		if !u.Active {
			logf("[服务] 服务未运行，正在启动…")
			if err := p.sudo(ctx, r, "systemctl", "start", unitName); err != nil {
				return res, err
			}
		}
	} else {
		bin := lookupBinary()
		if bin != "" {
			logf("[程序] 使用已有的 proxyd：%s", bin)
		} else {
			if bin, err = p.downloadRelease(ctx, r, dir, logf); err != nil {
				return res, err
			}
		}
		exists := p.sudo(ctx, r, "test", "-f", cfgPath) == nil
		if exists {
			logf("[配置] 保留已有配置 %s", cfgPath)
		} else {
			for _, addr := range installPorts {
				l, err := net.Listen("tcp", addr)
				if err != nil {
					return res, fmt.Errorf("端口 %s 已被占用，无法使用默认配置安装", addr)
				}
				l.Close()
			}
			secret, err := randomSecret()
			if err != nil {
				return res, err
			}
			logf("[配置] 生成 %s（随机 api-secret，仅本机监听）", cfgPath)
			if err := p.writeRootFile(ctx, r, dir, cfgPath, "0600", renderConfig(secret)); err != nil {
				return res, err
			}
		}
		logf("[服务] 注册 %s", unitPath)
		if err := p.writeRootFile(ctx, r, dir, unitPath, "0644", renderUnit(bin, cfgPath)); err != nil {
			return res, err
		}
		if err := p.sudo(ctx, r, "systemctl", "daemon-reload"); err != nil {
			return res, err
		}
		logf("[服务] 设置开机自启并启动…")
		if err := p.sudo(ctx, r, "systemctl", "enable", "--now", unitName); err != nil {
			return res, err
		}
	}

	logf("[配置] 读取 %s 中的 API 地址与 api-secret", cfgPath)
	raw, err := r.Run(ctx, cmdkit.Cmd{Name: "cat", Args: []string{cfgPath}, Sudo: true})
	if err != nil {
		return res, fmt.Errorf("读取配置 %s 失败：%w", cfgPath, err)
	}
	keys := parseConfigKeys(string(raw), "api-listen", "api-secret")
	url := apiURL(keys["api-listen"])
	secret := keys["api-secret"]

	logf("[连接] 等待 proxyd API（%s）就绪…", url)
	c := &connector.HTTPClient{BaseURL: url, Username: "proxyd", Password: secret, Timeout: 5 * time.Second}
	deadline := time.Now().Add(60 * time.Second)
	for {
		var ov struct {
			Mode string `json:"mode"`
		}
		err := c.Get(ctx, "/api/overview", &ov)
		if err == nil {
			break
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return res, fmt.Errorf("proxyd 已启动但 API 未就绪：%v（可查看 journalctl -u proxyd）", err)
		}
		time.Sleep(2 * time.Second)
	}
	logf("[连接] proxyd API 可用")
	res.Settings = map[string]string{"url": url, "username": "proxyd"}
	res.Secrets = map[string]string{"password": secret}
	res.Message = "proxyd 已就绪"
	return res, nil
}

// ---------- release download ----------

type ghRelease struct {
	TagName string `json:"tag_name"`
	Assets  []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (p *Integration) releaseAPI() string {
	if p.ReleaseAPI != "" {
		return p.ReleaseAPI
	}
	return defaultReleaseAPI
}

func httpGet(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "dashbord-installer")
	resp, err := (&http.Client{Timeout: 10 * time.Minute}).Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("GET %s: HTTP %d", url, resp.StatusCode)
	}
	return resp, nil
}

// downloadRelease fetches and verifies the latest release archive, extracts the binary and
// installs it to installBinPath. It returns the installed path.
func (p *Integration) downloadRelease(ctx context.Context, r cmdkit.Runner, dir string, logf func(string, ...any)) (string, error) {
	arch := runtime.GOARCH
	if arch != "amd64" && arch != "arm64" {
		return "", fmt.Errorf("Release 未提供 linux/%s 的安装包", arch)
	}
	logf("[下载] 查询最新版本…")
	resp, err := httpGet(ctx, p.releaseAPI())
	if err != nil {
		return "", fmt.Errorf("查询 GitHub Release 失败：%w", err)
	}
	var rel ghRelease
	err = json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&rel)
	resp.Body.Close()
	if err != nil {
		return "", fmt.Errorf("解析 Release 信息失败：%w", err)
	}
	version := strings.TrimPrefix(rel.TagName, "v")
	want := fmt.Sprintf("proxyd_%s_linux_%s.tar.gz", version, arch)
	var archiveURL, sumsURL string
	for _, a := range rel.Assets {
		switch a.Name {
		case want:
			archiveURL = a.URL
		case "SHA256SUMS":
			sumsURL = a.URL
		}
	}
	if archiveURL == "" || sumsURL == "" {
		return "", fmt.Errorf("Release %s 中没有 %s 或 SHA256SUMS", rel.TagName, want)
	}
	logf("[下载] 最新版本 %s，下载 %s", rel.TagName, want)

	expected, err := fetchChecksum(ctx, sumsURL, want)
	if err != nil {
		return "", err
	}
	archive := filepath.Join(dir, want)
	sum, err := downloadFile(ctx, archiveURL, archive, logf)
	if err != nil {
		return "", err
	}
	if !strings.EqualFold(sum, expected) {
		return "", fmt.Errorf("SHA256 校验失败（期望 %s，实际 %s）", expected, sum)
	}
	logf("[校验] SHA256 校验通过")
	bin := filepath.Join(dir, "proxyd")
	if err := extractBinary(archive, bin); err != nil {
		return "", err
	}
	if v := binaryVersion(ctx, r, bin); v != "" {
		logf("[程序] 解压完成：proxyd %s", v)
	}
	if err := p.sudo(ctx, r, "install", "-m", "0755", bin, installBinPath); err != nil {
		return "", err
	}
	logf("[程序] 已安装到 %s", installBinPath)
	return installBinPath, nil
}

func fetchChecksum(ctx context.Context, url, name string) (string, error) {
	resp, err := httpGet(ctx, url)
	if err != nil {
		return "", fmt.Errorf("下载 SHA256SUMS 失败：%w", err)
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 64<<10))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return f[0], nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS 中没有 %s", name)
}

type progressWriter struct {
	n, next int64
	logf    func(string, ...any)
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.n += int64(len(b))
	if w.n >= w.next {
		w.logf("[下载] 已下载 %.1f MB", float64(w.n)/(1<<20))
		w.next += 5 << 20
	}
	return len(b), nil
}

func downloadFile(ctx context.Context, url, dest string, logf func(string, ...any)) (string, error) {
	resp, err := httpGet(ctx, url)
	if err != nil {
		return "", fmt.Errorf("下载失败：%w", err)
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	pw := &progressWriter{next: 5 << 20, logf: logf}
	if _, err := io.Copy(io.MultiWriter(f, h, pw), io.LimitReader(resp.Body, 200<<20)); err != nil {
		return "", fmt.Errorf("下载中断：%w", err)
	}
	logf("[下载] 完成，共 %.1f MB", float64(pw.n)/(1<<20))
	return hex.EncodeToString(h.Sum(nil)), nil
}

// extractBinary copies the regular file named "proxyd" (in any directory) out of a .tar.gz.
func extractBinary(archive, dest string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("解压失败：%w", err)
	}
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return errors.New("安装包中没有 proxyd 程序")
		}
		if err != nil {
			return fmt.Errorf("解压失败：%w", err)
		}
		if h.Typeflag != tar.TypeReg || path.Base(h.Name) != "proxyd" {
			continue
		}
		out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o755)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, io.LimitReader(tr, 300<<20))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		return err
	}
}
