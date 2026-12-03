package monitor

// hostProbeScript is POSIX sh (run via `sh -s`, independent of the login shell: bash, zsh on macOS, fish...)
// and prints KEY=VALUE lines. It covers Linux (any distro) and macOS.
const hostProbeScript = `
export LC_ALL=C
export PATH="$PATH:/usr/local/sbin:/usr/local/bin:/opt/homebrew/sbin:/opt/homebrew/bin"
KERNEL=$(uname -s)
ARCH=$(uname -m)
if [ "$KERNEL" = "Darwin" ]; then
  OS_FAMILY=darwin
  OS_INFO="macOS $(sw_vers -productVersion 2>/dev/null)"
  BT=$(sysctl -n kern.boottime 2>/dev/null | sed -E 's/.*sec = ([0-9]+).*/\1/')
  BOOT_TIME=""
  [ -n "$BT" ] && BOOT_TIME=$(date -r "$BT" '+%Y-%m-%d %H:%M:%S' 2>/dev/null)
  UPTIME_TXT=$(uptime | sed -E 's/.* up +//; s/, +[0-9]+ users?.*//; s/, +load average.*//')
  CPU=$(top -l 2 -n 0 -s 1 2>/dev/null | awk '/^CPU usage/{v=$7} END{gsub(/%/,"",v); if(v!="") printf "%.1f", 100-v; else print "0"}')
  PS=$(sysctl -n hw.pagesize 2>/dev/null)
  TOTAL=$(sysctl -n hw.memsize 2>/dev/null)
  MEM=$(vm_stat 2>/dev/null | awk -v ps="$PS" -v t="$TOTAL" '
    /Pages active/{a=$3} /Pages wired down/{w=$4} /occupied by compressor/{c=$5}
    END{gsub(/\./,"",a); gsub(/\./,"",w); gsub(/\./,"",c); if(t>0) printf "%.1f", (a+w+c)*ps/t*100; else print "0"}')
  DISK=$( (df -P /System/Volumes/Data 2>/dev/null || df -P /) | awk 'NR==2{ gsub(/%/,"",$5); print $5 }')
else
  if [ -r /etc/os-release ]; then . /etc/os-release; fi
  OS_INFO=${PRETTY_NAME:-$(uname -sr)}
  case " ${ID:-} ${ID_LIKE:-} " in
    *" debian "*|*" ubuntu "*) OS_FAMILY=debian ;;
    *" rhel "*|*" fedora "*|*" centos "*) OS_FAMILY=rhel ;;
    *" arch "*) OS_FAMILY=arch ;;
    *" suse "*|*" opensuse "*|*" sles "*) OS_FAMILY=suse ;;
    *" alpine "*) OS_FAMILY=alpine ;;
    *) OS_FAMILY=linux ;;
  esac
  BOOT_TIME=$(uptime -s 2>/dev/null || who -b 2>/dev/null | awk '{print $3" "$4}')
  UPTIME_TXT=$(uptime -p 2>/dev/null || uptime | awk -F'up ' '{print $2}' | awk -F',' '{print $1}')
  CPU=$(top -bn1 2>/dev/null | awk -F'id,' '/Cpu\(s\)/{ split($1,a,","); gsub(/[^0-9.]/,"",a[length(a)]); printf "%.1f", 100 - a[length(a)] }')
  MEM=$(free 2>/dev/null | awk '/Mem:/{ if($2>0) printf "%.1f", ($3/$2)*100; else print "0" }')
  DISK=$(df -P / 2>/dev/null | awk 'NR==2{ gsub(/%/,"",$5); print $5 }')
fi
has_cmd() { command -v "$1" >/dev/null 2>&1 && echo 1 || echo 0; }
TS_BIN=$(command -v tailscale 2>/dev/null)
if [ -z "$TS_BIN" ] && [ -x /Applications/Tailscale.app/Contents/MacOS/Tailscale ]; then TS_BIN=/Applications/Tailscale.app/Contents/MacOS/Tailscale; fi
TS_HAS=0; TS_IPS=""; TS_RUN=0; TS_VER=""; TS_SUM=""
if [ -n "$TS_BIN" ]; then
  TS_HAS=1
  TS_IPS=$("$TS_BIN" ip 2>/dev/null | tr '\n' ' ')
  TS_VER=$("$TS_BIN" version 2>/dev/null | head -n1 | awk '{print $1}')
  if [ -n "$(printf '%s' "$TS_IPS" | tr -d ' ')" ]; then
    TS_RUN=1
    TS_SUM=$(printf '%s' "$TS_IPS" | awk '{print $1}')
  elif [ "$KERNEL" != "Darwin" ] && command -v systemctl >/dev/null 2>&1 && [ "$(systemctl is-active tailscaled 2>/dev/null)" = "active" ]; then
    TS_SUM="未加入 tailnet"
  fi
fi

svc_active() {
  if [ "$KERNEL" = "Darwin" ]; then
    launchctl print "system/com.dashbord.$1" 2>/dev/null | grep -q 'state = running' && return 0
    pgrep -x "$1" >/dev/null 2>&1 && return 0
    return 1
  fi
  if command -v systemctl >/dev/null 2>&1 && [ "$(systemctl is-active "$1" 2>/dev/null)" = "active" ]; then return 0; fi
  pgrep -x "$1" >/dev/null 2>&1 && return 0
  return 1
}

# Headscale
HS_BIN=$(command -v headscale 2>/dev/null)
HS_INST=0; HS_RUN=0; HS_MGD=0; HS_VER=""; HS_SUM=""
if [ -n "$HS_BIN" ] || [ -f /etc/headscale/config.yaml ] || [ -f /etc/systemd/system/headscale.service ]; then
  HS_INST=1
  if svc_active headscale; then HS_RUN=1; fi
  if [ -r /etc/headscale/config.yaml ]; then
    grep -qi 'Managed by Dashbord' /etc/headscale/config.yaml 2>/dev/null && HS_MGD=1
    HS_SUM=$(grep -m1 '^[[:space:]]*server_url:' /etc/headscale/config.yaml 2>/dev/null | sed 's/^[[:space:]]*server_url:[[:space:]]*//; s/["'\'']//g' | tr -d '\r|')
  fi
  if [ -n "$HS_BIN" ]; then
    HS_VER=$("$HS_BIN" version 2>/dev/null | head -n1 | sed 's/^headscale version //' | awk '{print $1}' | tr -d '|')
  fi
fi

# frps / frpc
probe_frp() {
  _name="$1"
  _bin=$(command -v "$_name" 2>/dev/null)
  [ -z "$_bin" ] && [ -x "/usr/local/bin/$_name" ] && _bin="/usr/local/bin/$_name"
  _cfg=""
  for _f in "/etc/frp/$_name.toml" "/etc/frp/$_name.ini" "/usr/local/etc/frp/$_name.toml" "/opt/homebrew/etc/frp/$_name.toml"; do
    if [ -f "$_f" ]; then _cfg="$_f"; break; fi
  done
  _unit=""
  if [ "$KERNEL" = "Darwin" ]; then
    [ -f "/Library/LaunchDaemons/com.dashbord.$_name.plist" ] && _unit="/Library/LaunchDaemons/com.dashbord.$_name.plist"
  else
    [ -f "/etc/systemd/system/$_name.service" ] && _unit="/etc/systemd/system/$_name.service"
  fi
  _inst=0; _run=0; _mgd=0; _ver=""; _sum=""
  if [ -n "$_bin" ] || [ -n "$_cfg" ] || [ -n "$_unit" ]; then
    _inst=1
    if svc_active "$_name"; then _run=1; fi
    if [ -n "$_cfg" ] && [ -r "$_cfg" ] && grep -qi 'Managed by Dashbord' "$_cfg" 2>/dev/null; then _mgd=1; fi
    if [ -n "$_unit" ] && [ -r "$_unit" ] && grep -qi 'managed by Dashbord' "$_unit" 2>/dev/null; then _mgd=1; fi
    if [ -n "$_bin" ]; then _ver=$("$_bin" -v 2>/dev/null | head -n1 | tr -d '\r|'); fi
    if [ -n "$_cfg" ] && [ -r "$_cfg" ]; then
      if [ "$_name" = "frps" ]; then
        _p=$(grep -m1 -E '^[[:space:]]*(bindPort|bind_port)[[:space:]]*=' "$_cfg" 2>/dev/null | sed 's/.*=[[:space:]]*//' | tr -dc '0-9')
        [ -n "$_p" ] && _sum=":$_p"
      else
        _s=$(grep -m1 -E '^[[:space:]]*(serverAddr|server_addr)[[:space:]]*=' "$_cfg" 2>/dev/null | sed 's/.*=[[:space:]]*//; s/["'\'']//g' | tr -d ' \r|')
        [ -n "$_s" ] && _sum="$_s"
      fi
    fi
  fi
  echo "COMP_$(printf '%s' "$_name" | tr 'a-z' 'A-Z')=$_inst|$_run|$_mgd|$_ver|$_sum"
}

# Xray ProxyNode (VLESS+Reality)
XR_BIN=$(command -v xray 2>/dev/null)
[ -z "$XR_BIN" ] && [ -x /usr/local/bin/xray ] && XR_BIN=/usr/local/bin/xray
XR_CFG=/usr/local/etc/xray/config.json
XR_INST=0; XR_RUN=0; XR_MGD=0; XR_VER=""; XR_SUM=""
if [ -n "$XR_BIN" ] || [ -f "$XR_CFG" ]; then
  XR_INST=1
  if svc_active xray; then XR_RUN=1; fi
  if [ -r "$XR_CFG" ]; then
    grep -q 'dashbord-managed' "$XR_CFG" 2>/dev/null && XR_MGD=1
    _xp=$(grep -m1 '"port"' "$XR_CFG" 2>/dev/null | tr -dc '0-9')
    [ -n "$_xp" ] && XR_SUM=":$_xp"
  fi
  if [ -n "$XR_BIN" ]; then
    XR_VER=$("$XR_BIN" version 2>/dev/null | head -n1 | awk '{print $2}' | tr -d '|')
  fi
fi

echo "OS_INFO=$OS_INFO"
echo "OS_FAMILY=$OS_FAMILY"
echo "ARCH=$ARCH"
echo "BOOT_TIME=$BOOT_TIME"
echo "UPTIME_TXT=$UPTIME_TXT"
echo "CPU=${CPU:-0}"
echo "MEM=${MEM:-0}"
echo "DISK=${DISK:-0}"
echo "TOOLS=$(has_cmd caddy),$(has_cmd docker),$(has_cmd node),$(has_cmd python3),$(has_cmd uv),$(has_cmd rsync),$(has_cmd nginx),$TS_HAS"
echo "TS_IPS=$TS_IPS"
echo "COMP_TAILSCALE=$TS_HAS|$TS_RUN|0|$TS_VER|$TS_SUM"
echo "COMP_HEADSCALE=$HS_INST|$HS_RUN|$HS_MGD|$HS_VER|$HS_SUM"
probe_frp frps
probe_frp frpc
echo "COMP_PROXYNODE=$XR_INST|$XR_RUN|$XR_MGD|$XR_VER|$XR_SUM"
`
