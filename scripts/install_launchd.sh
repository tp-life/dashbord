#!/usr/bin/env bash
set -euo pipefail

ROOT_DIR="$(cd "$(dirname "$0")/.." && pwd)"
BIN_PATH="$ROOT_DIR/bin/dashbord"
# Same label as the panel's own 开机启动 setting, so the two never register two agents.
PLIST_PATH="$HOME/Library/LaunchAgents/com.dashbord.panel.plist"
LEGACY_PLIST="$HOME/Library/LaunchAgents/com.local.dashbord.plist"

if [ ! -x "$BIN_PATH" ]; then
  echo "未找到可执行文件 ${BIN_PATH}，请先运行 make build"
  exit 1
fi

mkdir -p "$HOME/Library/LaunchAgents" "$HOME/.dashbord/logs"

cat > "$PLIST_PATH" <<EOF
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
  <key>Label</key>
  <string>com.dashbord.panel</string>
  <key>ProgramArguments</key>
  <array>
    <string>${BIN_PATH}</string>
  </array>
  <key>RunAtLoad</key>
  <true/>
  <key>KeepAlive</key>
  <true/>
  <key>EnvironmentVariables</key>
  <dict>
    <key>PATH</key>
    <string>/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin</string>
  </dict>
  <key>StandardOutPath</key>
  <string>${HOME}/.dashbord/logs/stdout.log</string>
  <key>StandardErrorPath</key>
  <string>${HOME}/.dashbord/logs/stderr.log</string>
</dict>
</plist>
EOF

if [ -f "$LEGACY_PLIST" ]; then
  launchctl unload "$LEGACY_PLIST" 2>/dev/null || true
  rm -f "$LEGACY_PLIST"
fi
launchctl unload "$PLIST_PATH" 2>/dev/null || true
launchctl load -w "$PLIST_PATH"
echo "Dashbord 已注册为 macOS 后台自启服务 -> http://127.0.0.1:9527"
