// Package caddy 将部署实例的站点规则转换为配置，管理现场备份、校验、重载和失败恢复。
package caddy

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/bcrypt"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	"dashbord/modules/hostkit/svcmgr"
)

// RenderSnippet 接收 d（部署实例），返回站点配置字符串，仅渲染不执行，配置有效性由应用阶段检查。
func RenderSnippet(d *deploymodel.Deployment) string {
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

// resolveStaticRoot 按 d（实例）和 cfg（站点配置）解析静态目录，返回发布目录内的路径或指定绝对路径，无错误。
func resolveStaticRoot(d *deploymodel.Deployment, cfg deploymodel.CaddyConfig) string {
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

// normalizeStaticPrefix 将 raw（路径字符串）规范为站点前缀，无效或根路径返回空串，无错误。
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

// quoteCaddyArg 按配置语法转义 s（字符串）并返回参数，避免空格切分，无错误。
func quoteCaddyArg(s string) string {
	if strings.ContainsAny(s, " \t\"") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

// formatListenAddr 按 mode（站点模式）和 raw（输入地址）返回监听地址，缺失时按模式回退，无错误。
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
		// 自定义安全端口必须显式出现在监听地址中。
		withoutProto := strings.TrimPrefix(addr, "https://")
		if !strings.Contains(withoutProto, ":") {
			addr += ":8443"
		}
	}
	return addr
}

// renderReverseProxy 按 target（目标地址）、ws（升级标记）、indent（缩进字符串）返回代理配置，无错误。
func renderReverseProxy(target string, ws bool, indent string) string {
	if !ws {
		return fmt.Sprintf("%sreverse_proxy %s\n", indent, target)
	}
	return fmt.Sprintf("%sreverse_proxy %s {\n%s\tflush_interval -1\n%s}\n",
		indent, target, indent, indent)
}

// Apply 使用 client（目标连接）和 d（部署实例）应用站点，向 onLog（可选回调）写入进度，返回写入、校验或重载错误。
func Apply(client sshkit.Target, d *deploymodel.Deployment, onLog func(string)) error {
	return ApplySite(client, d.CaddyKey(), RenderSnippet(d), onLog)
}

// ApplySite 按 client（目标连接）、slug（站点标识）、snippet（配置文本）写入配置，onLog 为可选日志回调。
// 先探测当前主配置，重载前验证完整站点集。校验或重载失败时尝试恢复两份文件并返回诊断错误。
func ApplySite(client sshkit.Target, slug, snippet string, onLog func(string)) error {
	return applySite(context.Background(), client, slug, snippet, onLog, nil)
}

// applySite 接收 ctx（调用上下文）、目标、站点名与配置正文、日志回调和可选的重载后检查，返回探测、替换、重载或恢复错误。
// 互斥范围从探测覆盖到检查完成，确保同一主机后续站点不会误用未确认的主配置。
func applySite(ctx context.Context, client sshkit.Target, slug, snippet string, onLog func(string), check func() error) error {
	if !validSiteName(slug) {
		return fmt.Errorf("无效的代理站点名")
	}
	defer lockProxy(client)()
	// 同机任务可能已在前一次重载期间取消，获得互斥锁后必须在首次接触目标前再次核对。
	if err := ctx.Err(); err != nil {
		return err
	}
	// 以 format（格式字符串）和 args（变长参数）转发进度，无回调时跳过，无返回值及错误。
	logf := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}

	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	logf("[Caddy] 探测宿主机 Caddy 运行状态与主配置文件路径...")
	probeOut, err := client.RunSudo(svcmgr.CaddyProbeScript(client.Host()))
	if err != nil {
		return fmt.Errorf("准备 Caddy 环境失败，请核对目标权限与服务状态")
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

	return installSite(ctx, client, env, mainCfg, confPath, snippet, logf, check)
}

// validSiteName 接收 slug（string，站点标识），返回是否可用作单个配置文件名，无错误。
// 主配置只应加载 conf.d 内的站点，路径分隔符和控制字符不能进入目标路径。
func validSiteName(slug string) bool {
	return strings.TrimSpace(slug) != "" && slug != "." && slug != ".." && !strings.ContainsAny(slug, "/\\\r\n\x00")
}

// DiagnoseReloadError 分析 reloadOut 和 diagOut（重载输出及诊断字符串），返回原因提示，未知时为空。忽略单纯的端口列表以免误判。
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

// ReadCurrent 通过 client（目标连接）读取 slug（站点标识）对应的配置，返回文本或读取错误。
func ReadCurrent(client sshkit.Target, slug string) (string, error) {
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	return client.ReadRemoteFile(confPath)
}

// Remove 通过 client（目标连接）移除 slug（站点标识）对应的配置，返回删除或重载错误。
func Remove(client sshkit.Target, slug string) error {
	if !validSiteName(slug) {
		return fmt.Errorf("无效的代理站点名")
	}
	defer lockProxy(client)()
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	script := fmt.Sprintf("set -e\nrm -f %s\n", sshkit.ShellQuote(confPath)) + svcmgr.CaddyReloadIfRunningScript(client.Host())
	out, err := client.RunSudo(script)
	if err != nil {
		return fmt.Errorf("移除 Caddy 配置失败: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}
