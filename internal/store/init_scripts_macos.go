package store

// macOS init scripts run as root via sudo like the Linux ones, but Homebrew refuses to run as root,
// so every brew call is dropped back to the SSH login user ($SUDO_USER). Scripts are self-contained
// (no hidden prelude) so what the user sees in the script library is exactly what runs.

const darwinUserHeader = `set -e
U="${SUDO_USER:-}"
if [ -z "$U" ] || [ "$U" = "root" ]; then
  echo "Homebrew 不允许以 root 运行：请在「项目 · 机器」中使用普通管理员账号（非 root）登录这台 Mac" >&2
  exit 1
fi
export PATH="/opt/homebrew/bin:/opt/homebrew/sbin:/usr/local/bin:/usr/local/sbin:$PATH"
brew_u() { sudo -u "$U" -H env PATH="$PATH" HOMEBREW_NO_AUTO_UPDATE=1 HOMEBREW_NO_INSTALL_CLEANUP=1 brew "$@"; }
if ! command -v brew >/dev/null 2>&1; then
  echo "未检测到 Homebrew，请先执行「macOS：安装 Command Line Tools + Homebrew」" >&2
  exit 1
fi
`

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

func darwinBuiltinInitScripts() []InitScript {
	return []InitScript{
		{
			ID:          "builtin-darwin-homebrew",
			Name:        "macOS：安装 Command Line Tools + Homebrew",
			Description: "无界面安装 Xcode Command Line Tools 与 Homebrew（需以非 root 管理员账号登录；安装期间临时授予免密 sudo，结束后自动撤销）",
			Category:    "builtin",
			Platforms:   OSDarwin,
			Script: `set -e
U="${SUDO_USER:-}"
if [ -z "$U" ] || [ "$U" = "root" ]; then
  echo "Homebrew 不允许以 root 运行：请在「项目 · 机器」中使用普通管理员账号（非 root）登录这台 Mac" >&2
  exit 1
fi
if ! xcode-select -p >/dev/null 2>&1; then
  echo ">>> 安装 Xcode Command Line Tools（无界面方式，可能需要数分钟）..."
  MARK=/tmp/.com.apple.dt.CommandLineTools.installondemand.in-progress
  touch "$MARK"
  PROD=$(softwareupdate -l 2>/dev/null | grep -E '\*.*Command Line Tools' | tail -n 1 | sed -e 's/^.*\*[[:space:]]*//' -e 's/^Label:[[:space:]]*//')
  if [ -z "$PROD" ]; then
    rm -f "$MARK"
    echo "未在软件更新中找到 Command Line Tools，请在这台 Mac 上手动执行 xcode-select --install" >&2
    exit 1
  fi
  softwareupdate -i "$PROD" --verbose
  rm -f "$MARK"
fi
export PATH="/opt/homebrew/bin:/usr/local/bin:$PATH"
if command -v brew >/dev/null 2>&1; then
  echo ">>> Homebrew 已安装: $(brew --prefix)"
else
  echo ">>> 安装 Homebrew（以 $U 身份运行官方安装脚本）..."
  SUDOERS=/etc/sudoers.d/dashbord-brew-install
  trap 'rm -f "$SUDOERS"' EXIT
  printf '%s ALL=(ALL) NOPASSWD: ALL\n' "$U" > "$SUDOERS"
  chmod 0440 "$SUDOERS"
  sudo -u "$U" -H env NONINTERACTIVE=1 /bin/bash -c "$(curl -fsSL https://raw.githubusercontent.com/Homebrew/install/HEAD/install.sh)"
  rm -f "$SUDOERS"
  trap - EXIT
fi
sudo -u "$U" -H env PATH="$PATH" brew --version
echo ">>> Command Line Tools + Homebrew 就绪"
`,
		},
		{
			ID:          "builtin-darwin-base-tools",
			Name:        "macOS：基础运维工具与时区初始化",
			Description: "通过 Homebrew 安装 wget、git、jq、zstd、rsync、coreutils，并将系统时区设为 Asia/Shanghai",
			Category:    "builtin",
			Platforms:   OSDarwin,
			Script: darwinUserHeader + `brew_u install wget git jq zstd rsync coreutils
systemsetup -settimezone Asia/Shanghai >/dev/null 2>&1 || true
echo ">>> 基础工具与时区初始化完成"
`,
		},
		{
			ID:          "builtin-darwin-caddy",
			Name:        "macOS：安装 Caddy 并启用 conf.d 模块化目录",
			Description: "通过 Homebrew 安装 Caddy，注册 com.dashbord.caddy 系统守护（launchd，开机自启），配置 /etc/caddy/conf.d/*.caddy 模块化引入",
			Category:    "builtin",
			Platforms:   OSDarwin,
			Script: darwinUserHeader + `brew_u install caddy
` + DarwinCaddyDaemonScript + `caddy version
echo ">>> Caddy 安装并注册 launchd 守护完成"
`,
		},
		{
			ID:          "builtin-darwin-nodejs",
			Name:        "macOS：安装 Node.js 22 LTS + pnpm",
			Description: "通过 Homebrew 安装 node@22 并链接为默认 node，同时安装 pnpm",
			Category:    "builtin",
			Platforms:   OSDarwin,
			Script: darwinUserHeader + `brew_u install node@22 pnpm
brew_u link --overwrite --force node@22
node -v
pnpm -v
echo ">>> Node.js 22 LTS + pnpm 安装完成"
`,
		},
		{
			ID:          "builtin-darwin-python-uv",
			Name:        "macOS：安装 Python3 + uv",
			Description: "通过 Homebrew 安装 python 与极速包管理器 uv",
			Category:    "builtin",
			Platforms:   OSDarwin,
			Script: darwinUserHeader + `brew_u install python uv
python3 --version
uv --version
echo ">>> Python3 + uv 安装完成"
`,
		},
		{
			ID:   "builtin-darwin-docker",
			Name: "macOS：安装 Docker（colima）+ Compose",
			Description: "通过 Homebrew 安装 colima、docker CLI 与 compose 插件，挂载 /opt/dashbord 与用户目录后启动，" +
				"并登记为登录项（colima 在该用户登录后自启）",
			Category:  "builtin",
			Platforms: OSDarwin,
			Script: darwinUserHeader + `brew_u install colima docker docker-compose
PREFIX=$(sudo -u "$U" -H env PATH="$PATH" brew --prefix)
mkdir -p /usr/local/lib/docker/cli-plugins /opt/dashbord
ln -sfn "$PREFIX/opt/docker-compose/bin/docker-compose" /usr/local/lib/docker/cli-plugins/docker-compose
UHOME=$(dscl . -read "/Users/$U" NFSHomeDirectory 2>/dev/null | awk '{print $2}')
UHOME=${UHOME:-/Users/$U}
sudo -u "$U" -H mkdir -p "$UHOME/.docker/cli-plugins"
sudo -u "$U" -H ln -sfn "$PREFIX/opt/docker-compose/bin/docker-compose" "$UHOME/.docker/cli-plugins/docker-compose"
if ! sudo -u "$U" -H env PATH="$PATH" colima status >/dev/null 2>&1; then
  sudo -u "$U" -H env PATH="$PATH" colima start --mount /opt/dashbord:w --mount "$UHOME:w"
fi
brew_u services start colima >/dev/null 2>&1 || true
export DOCKER_HOST="unix://$UHOME/.colima/default/docker.sock"
docker --version
docker compose version
echo ">>> Docker (colima) 安装并启动完成"
`,
		},
	}
}
