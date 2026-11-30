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
TS_HAS=0; TS_IPS=""
if [ -n "$TS_BIN" ]; then TS_HAS=1; TS_IPS=$("$TS_BIN" ip 2>/dev/null | tr '\n' ' '); fi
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
`
