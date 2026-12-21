package caddy

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
	"github.com/tp-life/dashbord/modules/hostkit/svcmgr"

	"golang.org/x/crypto/bcrypt"
)

// RenderSnippet renders a clean, modular Caddyfile block from a Deployment's CaddyConfig.
func RenderSnippet(d *model.Deployment) string {
	cfg := d.CaddyConfig
	if cfg.UseRaw && strings.TrimSpace(cfg.RawSnippet) != "" {
		return strings.TrimSpace(cfg.RawSnippet) + "\n"
	}

	mode := cfg.Mode
	if mode == "" && d.ProcessMode == "static" && strings.TrimSpace(cfg.ListenAddr) == "" {
		mode = "port"
	}
	addr := formatListenAddr(mode, cfg.ListenAddr)
	slug := d.CaddyKey()

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Managed by Dashbord for %s\n", slug))
	b.WriteString(fmt.Sprintf("%s {\n", addr))

	if mode == "internal_tls" {
		b.WriteString("\ttls internal\n")
	}

	enableGzip := cfg.EnableGzip == nil || *cfg.EnableGzip
	if enableGzip {
		b.WriteString("\tencode zstd gzip\n")
	}

	if maxBody := strings.TrimSpace(cfg.MaxBodySize); maxBody != "" {
		b.WriteString(fmt.Sprintf("\trequest_body {\n\t\tmax_size %s\n\t}\n", maxBody))
	}

	if cfg.EnableAccessLog {
		b.WriteString(fmt.Sprintf("\tlog {\n\t\toutput file /var/log/caddy/%s.access.log {\n\t\t\troll_size 20mb\n\t\t\troll_keep 5\n\t\t}\n\t}\n", slug))
	}

	if user := strings.TrimSpace(cfg.BasicAuthUser); user != "" && strings.TrimSpace(cfg.BasicAuthPass) != "" {
		hash := strings.TrimSpace(cfg.BasicAuthPass)
		if !strings.HasPrefix(hash, "$2a$") && !strings.HasPrefix(hash, "$2b$") && !strings.HasPrefix(hash, "$2y$") {
			if hashed, err := bcrypt.GenerateFromPassword([]byte(hash), bcrypt.DefaultCost); err == nil {
				hash = string(hashed)
			}
		}
		b.WriteString(fmt.Sprintf("\tbasic_auth /* {\n\t\t%s %s\n\t}\n", user, hash))
	}

	if cfg.EnableCORS || len(cfg.CustomHeaders) > 0 {
		b.WriteString("\theader {\n")
		if cfg.EnableCORS {
			b.WriteString("\t\tAccess-Control-Allow-Origin *\n")
			b.WriteString("\t\tAccess-Control-Allow-Methods \"GET, POST, PUT, PATCH, DELETE, OPTIONS\"\n")
			b.WriteString("\t\tAccess-Control-Allow-Headers \"Authorization, Content-Type, X-Requested-With\"\n")
		}
		for _, h := range cfg.CustomHeaders {
			k := strings.TrimSpace(h.Key)
			v := strings.TrimSpace(h.Value)
			if k == "" {
				continue
			}
			if strings.ContainsAny(v, " \t") && !strings.HasPrefix(v, `"`) {
				v = `"` + strings.ReplaceAll(v, `"`, `\"`) + `"`
			}
			if v == "" {
				b.WriteString(fmt.Sprintf("\t\t-%s\n", k))
			} else {
				b.WriteString(fmt.Sprintf("\t\t%s %s\n", k, v))
			}
		}
		b.WriteString("\t}\n")
	}

	for _, up := range cfg.Upstreams {
		p := strings.TrimSpace(up.Path)
		target := strings.TrimSpace(up.Target)
		if target == "" {
			continue
		}
		proxyBlock := renderReverseProxy(target, up.WebSocket, "\t")
		if p == "" || p == "/" || p == "*" {
			b.WriteString(proxyBlock)
		} else if up.StripPrefix {
			b.WriteString(fmt.Sprintf("\thandle_path %s {\n%s\t}\n", p, renderReverseProxy(target, up.WebSocket, "\t\t")))
		} else {
			b.WriteString(fmt.Sprintf("\thandle %s {\n%s\t}\n", p, renderReverseProxy(target, up.WebSocket, "\t\t")))
		}
	}

	serveStatic := cfg.ServeStatic
	spaFallback := cfg.SPAFallback
	if d.ProcessMode == "static" && !serveStatic && len(cfg.Upstreams) == 0 && strings.TrimSpace(cfg.ExtraDirectives) == "" {
		serveStatic = true
		spaFallback = true
	}

	if serveStatic {
		rootDir := resolveStaticRoot(d, cfg)
		prefix := normalizeStaticPrefix(cfg.StaticPrefix)
		qRoot := quoteCaddyArg(rootDir)
		if prefix == "" {
			b.WriteString("\thandle {\n")
			b.WriteString(fmt.Sprintf("\t\troot * %s\n", qRoot))
			if spaFallback {
				b.WriteString("\t\ttry_files {path} /index.html\n")
			}
			if cfg.BrowseFiles {
				b.WriteString("\t\tfile_server browse\n")
			} else {
				b.WriteString("\t\tfile_server\n")
			}
			b.WriteString("\t}\n")
		} else {
			b.WriteString(fmt.Sprintf("\tredir %s %s/ 308\n", prefix, prefix))
			b.WriteString(fmt.Sprintf("\thandle_path %s/* {\n", prefix))
			b.WriteString(fmt.Sprintf("\t\troot * %s\n", qRoot))
			if spaFallback {
				b.WriteString("\t\ttry_files {path} /index.html\n")
			}
			if cfg.BrowseFiles {
				b.WriteString("\t\tfile_server browse\n")
			} else {
				b.WriteString("\t\tfile_server\n")
			}
			b.WriteString("\t}\n")
		}
	}

	if extra := strings.TrimSpace(cfg.ExtraDirectives); extra != "" {
		for _, line := range strings.Split(extra, "\n") {
			b.WriteString("\t" + line + "\n")
		}
	}

	b.WriteString("}\n")
	return b.String()
}

func resolveStaticRoot(d *model.Deployment, cfg model.CaddyConfig) string {
	baseRoot := path.Join(d.EffectiveRemoteDir(), "current")
	if custom := strings.TrimSpace(cfg.StaticRoot); custom != "" {
		if model.IsLocalHostID(d.HostID) && (custom == "~" || strings.HasPrefix(custom, "~/")) {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				custom = filepath.ToSlash(filepath.Join(home, strings.TrimPrefix(custom, "~")))
			}
		}
		if strings.HasPrefix(custom, "/") {
			baseRoot = path.Clean(custom)
		} else {
			baseRoot = path.Join(baseRoot, strings.Trim(custom, "/"))
		}
	}
	if sub := strings.Trim(strings.TrimSpace(cfg.StaticSub), "/"); sub != "" {
		baseRoot = path.Join(baseRoot, sub)
	}
	return baseRoot
}

func normalizeStaticPrefix(raw string) string {
	p := strings.TrimSpace(raw)
	p = strings.TrimSuffix(p, "/*")
	p = strings.TrimRight(p, "/")
	if p == "" || p == "/" {
		return ""
	}
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	if strings.ContainsAny(p, " \t\r\n{}\"") {
		return ""
	}
	return path.Clean(p)
}

func quoteCaddyArg(s string) string {
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func formatListenAddr(mode, raw string) string {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		switch mode {
		case "domain_custom_https":
			return "https://example.com:8443"
		case "domain_http":
			return "http://example.com"
		case "port":
			return "http://:8080"
		default:
			return ":80"
		}
	}
	switch mode {
	case "port":
		if !strings.HasPrefix(addr, "http://") && !strings.HasPrefix(addr, "https://") {
			if !strings.HasPrefix(addr, ":") && !strings.Contains(addr, ":") {
				addr = ":" + addr
			}
			addr = "http://" + addr
		}
	case "domain_http":
		addr = strings.TrimPrefix(addr, "https://")
		if !strings.HasPrefix(addr, "http://") {
			addr = "http://" + addr
		}
	case "domain_custom_https":
		addr = strings.TrimPrefix(addr, "http://")
		if !strings.HasPrefix(addr, "https://") {
			addr = "https://" + addr
		}
		// Ensure custom port exists
		withoutProto := strings.TrimPrefix(addr, "https://")
		if !strings.Contains(withoutProto, ":") {
			addr += ":8443"
		}
	}
	return addr
}

func renderReverseProxy(target string, ws bool, indent string) string {
	if !ws {
		return fmt.Sprintf("%sreverse_proxy %s\n", indent, target)
	}
	return fmt.Sprintf("%sreverse_proxy %s {\n%s\tflush_interval -1\n%s}\n",
		indent, target, indent, indent)
}

// Apply writes /etc/caddy/conf.d/<slug>.caddy, validates via `caddy validate`, and reloads Caddy.
// If validation OR reload fails, it automatically restores the previous snippet and returns detailed diagnostics.
func Apply(client sshkit.Target, d *model.Deployment, onLog func(string)) error {
	return ApplySite(client, d.CaddyKey(), RenderSnippet(d), onLog)
}

// ApplySite writes /etc/caddy/conf.d/<slug>.caddy, detects the host's active Caddyfile
// (reusing non-standard paths such as /etc/Caddyfile and non-systemd Caddy processes),
// validates the whole Caddyfile and reloads Caddy, restoring both the site snippet and
// any main Caddyfile edit when validation or the reload fails.
func ApplySite(client sshkit.Target, slug, snippet string, onLog func(string)) error {
	logf := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}

	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	backupPath := fmt.Sprintf("/tmp/dashbord-caddy-bak-%s.caddy", slug)
	mainBackupPath := fmt.Sprintf("/tmp/dashbord-caddyfile-bak-%s", slug)
	mainMarkerPath := fmt.Sprintf("/tmp/dashbord-caddyfile-touched-%s", slug)

	logf("[Caddy] 探测宿主机 Caddy 运行状态与主配置文件路径...")
	probeOut, err := client.RunSudo(svcmgr.CaddyProbeScript(client.Host()))
	if err != nil {
		return fmt.Errorf("准备 Caddy 环境失败: %w (%s)", err, strings.TrimSpace(probeOut))
	}
	env := svcmgr.ParseCaddyEnv(probeOut)
	if msg := env.FormatErr(); msg != "" {
		return fmt.Errorf("%s", msg)
	}
	mainCfg := env.Config
	if mainCfg == "" {
		mainCfg = svcmgr.DefaultCaddyConfig
	}

	switch env.Mode {
	case "systemd":
		if mainCfg == svcmgr.DefaultCaddyConfig {
			logf("[Caddy] 检测到 systemd caddy.service 运行中，使用配置 %s", mainCfg)
		} else {
			logf("[Caddy] 检测到 systemd caddy.service 运行中，自动复用非标准配置 %s", mainCfg)
		}
	case "custom_systemd":
		logf("[Caddy] 检测到自定义服务 %s (PID %s) 运行中，自动复用配置 %s", env.Unit, env.PID, mainCfg)
	case "manual":
		logf("[Caddy] 检测到运行中的 Caddy 进程 (PID %s)，自动复用配置 %s", env.PID, mainCfg)
	case "launchd":
		logf("[Caddy] 检测到 launchd %s 运行中，使用配置 %s", env.Unit, mainCfg)
	default:
		logf("[Caddy] 当前未运行 Caddy，将在校验后启动（主配置：%s）", mainCfg)
	}

	qConf := sshkit.ShellQuote(confPath)
	qBak := sshkit.ShellQuote(backupPath)
	qMain := sshkit.ShellQuote(mainCfg)
	qMainBak := sshkit.ShellQuote(mainBackupPath)
	qMainMark := sshkit.ShellQuote(mainMarkerPath)

	restoreBackup := func() {
		rollbackScript := fmt.Sprintf(`
if [ -f %s ]; then
  mv -f %s %s
else
  rm -f %s
fi
if [ -f %s ]; then
  if [ -f %s ]; then
    mv -f %s %s
  else
    rm -f %s
  fi
  rm -f %s
fi
`, qBak, qBak, qConf, qConf, qMainMark, qMainBak, qMainBak, qMain, qMain, qMainMark)
		_, _ = client.RunSudo(rollbackScript)
	}

	logOwner := "caddy:caddy"
	if env.User != "" {
		logOwner = env.User
	}

	logf("[Caddy] 检查 conf.d 模块化配置与 %s 引入关系...", mainCfg)
	prepScript := fmt.Sprintf(`set -e
mkdir -p /etc/caddy/conf.d /var/log/caddy "$(dirname %s)"
chown -R %s /var/log/caddy 2>/dev/null || chown -R caddy:caddy /var/log/caddy 2>/dev/null || true
rm -f %s %s
if [ ! -f %s ]; then
  touch %s
  printf '# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' > %s
elif ! grep -qE '^[[:space:]]*import[[:space:]]+/etc/caddy/conf\.d/\*\.caddy([[:space:]]|$)' %s; then
  cp -f %s %s
  touch %s
  printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> %s
fi
if [ -f %s ]; then
  cp -f %s %s
else
  rm -f %s
fi
`, qMain, sshkit.ShellQuote(logOwner), qMainBak, qMainMark,
		qMain, qMainMark, qMain,
		qMain, qMain, qMainBak, qMainMark, qMain,
		qConf, qConf, qBak, qBak)

	if out, err := client.RunSudo(prepScript); err != nil {
		return fmt.Errorf("准备 Caddy 环境失败: %w (%s)", err, strings.TrimSpace(out))
	}

	logf("[Caddy] 写入站点配置 %s", confPath)
	if err := client.WriteRemoteFileSudo(confPath, snippet, "0644"); err != nil {
		restoreBackup()
		return err
	}

	logf("[Caddy] 执行 caddy validate 校验配置语法（%s）...", mainCfg)
	valOut, valErr := client.RunSudo("caddy validate --config " + qMain + " --adapter caddyfile")
	if valErr != nil {
		logf("[Caddy] 语法校验失败，正在自动回滚旧配置...")
		restoreBackup()
		return fmt.Errorf("Caddy 语法校验失败（已自动还原旧配置）:\n%s", strings.TrimSpace(valOut))
	}

	logf("[Caddy] 校验通过，正在平滑重载 Caddy...")
	reloadScript := svcmgr.CaddyReloadWithEnvScript(client.Host(), env)
	if out, err := client.RunSudo(reloadScript); err != nil {
		logf("[Caddy] 重载失败，正在自动回滚旧配置并抓取详细报错日志...")
		diagOut, _ := client.RunSudo(svcmgr.CaddyDiagWithEnvScript(client.Host(), env))
		restoreBackup()

		hint := DiagnoseReloadError(out, diagOut)
		return fmt.Errorf("重载 Caddy 失败（已自动还原旧配置）:\n%s\n%s%s",
			strings.TrimSpace(out), strings.TrimSpace(diagOut), hint)
	}

	_, _ = client.RunSudo("rm -f " + qBak + " " + qMainBak + " " + qMainMark)
	logf("[Caddy] 配置已生效并平滑重载完成")
	return nil
}

// DiagnoseReloadError inspects reload stderr and diagnostic logs (ignoring the port-owner listing
// section so open ports listed by `ss`/`lsof` are not confused with the actual bind error).
func DiagnoseReloadError(reloadOut, diagOut string) string {
	errSection := diagOut
	for _, marker := range []string{"=== 当前运行中的 Caddy 进程 ===", "=== 80 / 443"} {
		if idx := strings.Index(errSection, marker); idx >= 0 {
			errSection = errSection[:idx]
		}
	}
	combined := reloadOut + "\n" + errSection
	lower := strings.ToLower(combined)

	if strings.Contains(combined, ":2019") && strings.Contains(lower, "address already in use") {
		return "\n提示：检测到 Caddy 管理端口 127.0.0.1:2019 已被占用，说明宿主机上已有其他 Caddy 进程在运行；请检查上方进程列表，或将其迁移到标准 systemd caddy.service。"
	}
	if strings.Contains(combined, ":2019") && strings.Contains(lower, "connection refused") {
		return "\n提示：无法连接运行中 Caddy 的管理接口（127.0.0.1:2019），可能配置了 admin off 或自定义 admin 地址导致无法热重载。"
	}
	if strings.Contains(combined, ":443") && strings.Contains(lower, "address already in use") {
		return "\n提示：检测到 443 端口已被其他进程占用！可改用「域名仅 HTTP (80)」或「域名自定义 HTTPS 端口（如 :8443）」避开 443 冲突。"
	}
	if strings.Contains(combined, ":80") && strings.Contains(lower, "address already in use") {
		return "\n提示：检测到 80 端口已被其他进程占用！请检查上方占用进程或改用其他监听端口。"
	}
	return ""
}

// ReadCurrent fetches the live /etc/caddy/conf.d/<slug>.caddy from the remote host.
func ReadCurrent(client sshkit.Target, slug string) (string, error) {
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	return client.ReadRemoteFile(confPath)
}

// Remove deletes the site snippet and reloads Caddy.
func Remove(client sshkit.Target, slug string) error {
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	script := fmt.Sprintf("set -e\nrm -f %s\n", sshkit.ShellQuote(confPath)) + svcmgr.CaddyReloadIfRunningScript(client.Host())
	out, err := client.RunSudo(script)
	if err != nil {
		return fmt.Errorf("移除 Caddy 配置失败: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}
