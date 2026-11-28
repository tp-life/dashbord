package caddy

import (
	"fmt"
	"path"
	"strings"

	"dashbord/internal/sshkit"
	"dashbord/internal/store"

	"golang.org/x/crypto/bcrypt"
)

// RenderSnippet renders a clean, modular Caddyfile block from a Deployment's CaddyConfig.
func RenderSnippet(d *store.Deployment) string {
	cfg := d.CaddyConfig
	if cfg.UseRaw && strings.TrimSpace(cfg.RawSnippet) != "" {
		return strings.TrimSpace(cfg.RawSnippet) + "\n"
	}

	addr := formatListenAddr(cfg.Mode, cfg.ListenAddr)
	slug := d.CaddyKey()

	var b strings.Builder
	b.WriteString(fmt.Sprintf("# Managed by Dashbord for %s\n", slug))
	b.WriteString(fmt.Sprintf("%s {\n", addr))

	if cfg.Mode == "internal_tls" {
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

	if cfg.ServeStatic {
		rootDir := path.Join(d.RemoteDir, "current")
		if sub := strings.Trim(strings.TrimSpace(cfg.StaticSub), "/"); sub != "" {
			rootDir = path.Join(rootDir, sub)
		}
		b.WriteString("\thandle {\n")
		b.WriteString(fmt.Sprintf("\t\troot * %s\n", rootDir))
		if cfg.SPAFallback {
			b.WriteString("\t\ttry_files {path} /index.html\n")
		}
		if cfg.BrowseFiles {
			b.WriteString("\t\tfile_server browse\n")
		} else {
			b.WriteString("\t\tfile_server\n")
		}
		b.WriteString("\t}\n")
	}

	if extra := strings.TrimSpace(cfg.ExtraDirectives); extra != "" {
		for _, line := range strings.Split(extra, "\n") {
			b.WriteString("\t" + line + "\n")
		}
	}

	b.WriteString("}\n")
	return b.String()
}

func formatListenAddr(mode, raw string) string {
	addr := strings.TrimSpace(raw)
	if addr == "" {
		switch mode {
		case "domain_custom_https":
			return "https://example.com:8443"
		case "domain_http":
			return "http://example.com"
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
	return fmt.Sprintf("%sreverse_proxy %s {\n%s\tflush_interval -1\n%s\theader_up Host {upstream_hostport}\n%s\theader_up X-Real-IP {remote_host}\n%s}\n",
		indent, target, indent, indent, indent, indent)
}

// Apply writes /etc/caddy/conf.d/<slug>.caddy, validates via `caddy validate`, and reloads Caddy.
// If validation OR reload fails, it automatically restores the previous snippet and returns detailed diagnostics.
func Apply(client *sshkit.Client, d *store.Deployment, onLog func(string)) error {
	logf := func(format string, args ...any) {
		if onLog != nil {
			onLog(fmt.Sprintf(format, args...))
		}
	}

	snippet := RenderSnippet(d)
	slug := d.CaddyKey()
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	backupPath := fmt.Sprintf("/tmp/dashbord-caddy-bak-%s.caddy", slug)

	restoreBackup := func() {
		rollbackScript := fmt.Sprintf(`
if [ -f %s ]; then
  mv -f %s %s
else
  rm -f %s
fi
`, sshkit.ShellQuote(backupPath), sshkit.ShellQuote(backupPath), sshkit.ShellQuote(confPath), sshkit.ShellQuote(confPath))
		_, _ = client.RunSudo(rollbackScript)
	}

	logf("[Caddy] 检查 Caddy 环境与 conf.d 模块化配置...")
	prepScript := fmt.Sprintf(`set -e
if ! command -v caddy >/dev/null 2>&1; then
  echo "目标机器未安装 Caddy，请先在「新机初始化脚本」中一键安装 Caddy" >&2
  exit 1
fi
mkdir -p /etc/caddy/conf.d /var/log/caddy
chown -R caddy:caddy /var/log/caddy 2>/dev/null || true
if [ ! -f /etc/caddy/Caddyfile ]; then
  printf '# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' > /etc/caddy/Caddyfile
elif ! grep -q "import /etc/caddy/conf.d/\*.caddy" /etc/caddy/Caddyfile; then
  printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> /etc/caddy/Caddyfile
fi
if [ -f %s ]; then
  cp -f %s %s
else
  rm -f %s
fi
`, sshkit.ShellQuote(confPath), sshkit.ShellQuote(confPath), sshkit.ShellQuote(backupPath), sshkit.ShellQuote(backupPath))

	if out, err := client.RunSudo(prepScript); err != nil {
		return fmt.Errorf("准备 Caddy 环境失败: %w (%s)", err, strings.TrimSpace(out))
	}

	logf("[Caddy] 写入站点配置 %s", confPath)
	if err := client.WriteRemoteFileSudo(confPath, snippet, "0644"); err != nil {
		return err
	}

	logf("[Caddy] 执行 caddy validate 校验配置语法...")
	valOut, valErr := client.RunSudo("caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile")
	if valErr != nil {
		logf("[Caddy] 语法校验失败，正在自动回滚旧配置...")
		restoreBackup()
		return fmt.Errorf("Caddy 语法校验失败（已自动还原旧配置）:\n%s", strings.TrimSpace(valOut))
	}

	logf("[Caddy] 校验通过，正在平滑重载 Caddy...")
	reloadScript := `set -e
systemctl enable caddy >/dev/null 2>&1 || true
if systemctl is-active --quiet caddy; then
  systemctl reload caddy
else
  systemctl start caddy
fi
`
	if out, err := client.RunSudo(reloadScript); err != nil {
		logf("[Caddy] 重载失败，正在自动回滚旧配置并抓取详细报错日志...")
		diagOut, _ := client.RunSudo(`echo "=== Caddy 最近错误日志 ==="
journalctl -u caddy -n 12 --no-pager | grep -iE 'error|bind|fail|listen|tls|denied' | tail -n 6 || journalctl -u caddy -n 8 --no-pager
echo "=== 80 / 443 端口当前占用 ==="
ss -tlnp 2>/dev/null | grep -E ':80 |:443 ' || echo "(80/443 未被占用)"`)
		restoreBackup()

		hint := ""
		if strings.Contains(diagOut, ":443") && strings.Contains(diagOut, "address already in use") {
			hint = "\n提示：检测到 443 端口已被其他进程占用！可改用「域名仅 HTTP (80)」或「域名自定义 HTTPS 端口（如 :8443）」避开 443 冲突。"
		} else if strings.Contains(diagOut, ":80") && strings.Contains(diagOut, "address already in use") {
			hint = "\n提示：检测到 80 端口已被其他进程占用！请检查上方占用进程或改用其他监听端口。"
		}
		return fmt.Errorf("重载 Caddy 失败（已自动还原旧配置）:\n%s\n%s%s",
			strings.TrimSpace(out), strings.TrimSpace(diagOut), hint)
	}

	_, _ = client.RunSudo("rm -f " + sshkit.ShellQuote(backupPath))
	logf("[Caddy] 配置已生效并平滑重载完成")
	return nil
}

// ReadCurrent fetches the live /etc/caddy/conf.d/<slug>.caddy from the remote host.
func ReadCurrent(client *sshkit.Client, slug string) (string, error) {
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	return client.ReadRemoteFile(confPath)
}

// Remove deletes the site snippet and reloads Caddy.
func Remove(client *sshkit.Client, slug string) error {
	confPath := fmt.Sprintf("/etc/caddy/conf.d/%s.caddy", slug)
	script := fmt.Sprintf(`set -e
rm -f %s
if systemctl is-active --quiet caddy; then
  systemctl reload caddy
fi
`, sshkit.ShellQuote(confPath))
	out, err := client.RunSudo(script)
	if err != nil {
		return fmt.Errorf("移除 Caddy 配置失败: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}
