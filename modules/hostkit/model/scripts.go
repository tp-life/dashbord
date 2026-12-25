package model

// DarwinCaddyDaemonScript installs (or refreshes) the com.dashbord.caddy LaunchDaemon that runs Caddy as root
// against /etc/caddy/Caddyfile, mirroring the Linux layout so conf.d snippets work identically.
// It is shared with the caddy package, which calls it when a deployment enables Caddy on a Mac.
const DarwinCaddyDaemonScript = `CADDY_BIN=$(command -v caddy || true)
if [ -z "$CADDY_BIN" ]; then echo "目标 Mac 未安装 Caddy，请先执行「macOS：安装 Caddy」初始化脚本" >&2; exit 1; fi
mkdir -p /etc/caddy/conf.d /var/log/caddy
if [ ! -f /etc/caddy/Caddyfile ]; then
  printf '# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' > /etc/caddy/Caddyfile
elif ! grep -q "import /etc/caddy/conf.d/\*.caddy" /etc/caddy/Caddyfile; then
  printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> /etc/caddy/Caddyfile
fi
PLIST=/Library/LaunchDaemons/com.dashbord.caddy.plist
cat > "$PLIST.tmp" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key><string>com.dashbord.caddy</string>
  <key>ProgramArguments</key>
  <array>
    <string>$CADDY_BIN</string><string>run</string>
    <string>--config</string><string>/etc/caddy/Caddyfile</string>
    <string>--adapter</string><string>caddyfile</string>
  </array>
  <key>EnvironmentVariables</key><dict><key>HOME</key><string>/var/root</string></dict>
  <key>RunAtLoad</key><true/>
  <key>KeepAlive</key><true/>
  <key>StandardOutPath</key><string>/var/log/caddy/caddy.log</string>
  <key>StandardErrorPath</key><string>/var/log/caddy/caddy.log</string>
</dict>
</plist>
EOF
if ! cmp -s "$PLIST.tmp" "$PLIST" 2>/dev/null; then
  mv -f "$PLIST.tmp" "$PLIST"
  chown root:wheel "$PLIST"; chmod 0644 "$PLIST"
  launchctl bootout system/com.dashbord.caddy >/dev/null 2>&1 || true
fi
rm -f "$PLIST.tmp"
if ! launchctl print system/com.dashbord.caddy >/dev/null 2>&1; then
  launchctl bootstrap system "$PLIST"
fi
launchctl enable system/com.dashbord.caddy
`
