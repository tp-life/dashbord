#!/usr/bin/env bash
set -euo pipefail

# Same label as the panel's own 开机启动 setting, so the two never register two agents.
PLIST_PATH="$HOME/Library/LaunchAgents/com.dashbord.panel.plist"
LEGACY_PLIST="$HOME/Library/LaunchAgents/com.local.dashbord.plist"
for p in "$PLIST_PATH" "$LEGACY_PLIST"; do
  launchctl unload "$p" 2>/dev/null || true
  rm -f "$p"
done
echo "已卸载 Dashbord 后台自启服务"
