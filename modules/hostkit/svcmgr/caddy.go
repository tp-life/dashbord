package svcmgr

import (
	"fmt"
	"strings"

	"github.com/tp-life/dashbord/modules/hostkit/model"
	"github.com/tp-life/dashbord/modules/hostkit/sshkit"
)

// ---------- Caddy (host-wide daemon) ----------

// DefaultCaddyConfig is the standard Caddyfile path used when no running Caddy specifies another path.
const DefaultCaddyConfig = "/etc/caddy/Caddyfile"

// CaddyLaunchdLabel is the LaunchDaemon that runs Caddy on macOS hosts.
const CaddyLaunchdLabel = "com.dashbord.caddy"

// CaddyEnv describes the detected Caddy runtime on a target host.
type CaddyEnv struct {
	Mode   string // systemd | custom_systemd | launchd | manual | container | stopped
	PID    string
	Unit   string // systemd unit or launchd label when managed by init
	Config string // active Caddyfile path (e.g. /etc/Caddyfile or /etc/caddy/Caddyfile)
	User   string // OS user owning the running caddy process
	Err    string // non-empty when reusing would be unsafe (json_config:..., non_caddyfile_adapter:..., container_caddy, unknown_live_config)
}

// FormatErr turns a structured CaddyEnv.Err code into a user-facing Chinese error message.
func (e CaddyEnv) FormatErr() string {
	switch {
	case e.Err == "":
		return ""
	case e.Err == "container_caddy":
		return fmt.Sprintf("检测到宿主机上存在运行在容器中的 Caddy (PID %s)，无法通过宿主机 /etc/caddy/conf.d 直接热重载；请停止容器内 Caddy 或在宿主机改用 systemd caddy.service 后重试", e.PID)
	case e.Err == "unknown_live_config":
		return fmt.Sprintf("检测到运行中的 Caddy (PID %s) 已有在线配置，但无法从启动参数或常见路径（/etc/caddy/Caddyfile、/etc/Caddyfile 等）确定其 Caddyfile；为避免重载覆盖现有站点，请改用 `caddy run --config <路径>` 启动或迁移到 systemd caddy.service 后重试", e.PID)
	case strings.HasPrefix(e.Err, "json_config:"):
		cfg := strings.TrimPrefix(e.Err, "json_config:")
		return fmt.Sprintf("检测到运行中的 Caddy 正在使用 JSON 配置（%s），无法自动追加 Caddyfile 的 import 指令；请改用 Caddyfile 启动后再托管反代", cfg)
	case strings.HasPrefix(e.Err, "non_caddyfile_adapter:"):
		rest := strings.TrimPrefix(e.Err, "non_caddyfile_adapter:")
		parts := strings.SplitN(rest, ":", 2)
		if len(parts) == 2 {
			return fmt.Sprintf("检测到运行中的 Caddy 使用了非 caddyfile 适配器（%s，配置 %s），无法自动追加 import 指令", parts[0], parts[1])
		}
		return fmt.Sprintf("检测到运行中的 Caddy 使用了非 caddyfile 适配器（%s），无法自动追加 import 指令", rest)
	default:
		return fmt.Sprintf("检测宿主机 Caddy 配置失败: %s", e.Err)
	}
}

// ParseCaddyEnv parses the key=value output produced by CaddyProbeScript.
func ParseCaddyEnv(out string) CaddyEnv {
	var env CaddyEnv
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		switch k {
		case "MODE":
			env.Mode = v
		case "PID":
			env.PID = v
		case "UNIT":
			env.Unit = v
		case "CONFIG":
			env.Config = v
		case "USER":
			env.User = v
		case "ERR":
			env.Err = v
		}
	}
	if env.Mode == "" {
		env.Mode = "stopped"
	}
	if env.Config == "" && env.Err == "" {
		env.Config = DefaultCaddyConfig
	}
	return env
}

// CaddyActiveCmd prints "active" when any host Caddy daemon is running (systemd/launchd or manual).
func CaddyActiveCmd(h *model.Host) string {
	if h != nil && h.IsDarwin() {
		return "if launchctl print system/" + CaddyLaunchdLabel + " 2>/dev/null | grep -q 'state = running' || pgrep -x caddy >/dev/null 2>&1; then echo active; else echo inactive; fi"
	}
	return "if systemctl is-active --quiet caddy 2>/dev/null || pgrep -x caddy >/dev/null 2>&1; then echo active; else echo inactive; fi"
}

// CaddyDetectShellFunc defines POSIX-compatible shell helpers including __dashbord_detect_caddy,
// which populates CADDY_MODE, CADDY_PID, CADDY_UNIT, CADDY_CONFIG, CADDY_USER, and CADDY_CONFIG_ERR.
func CaddyDetectShellFunc(darwin bool) string {
	common := `__dashbord_is_stub_caddyfile() {
  [ -f "$1" ] || return 1
  __rest=$(grep -vE '^[[:space:]]*(#.*)?$|^[[:space:]]*import[[:space:]]+/etc/caddy/conf\.d/\*\.caddy([[:space:]]|$)' "$1" 2>/dev/null || true)
  [ -z "$__rest" ]
}
__dashbord_resolve_path() {
  case "$1" in
    "") printf '' ;;
    /*) printf '%s' "$1" ;;
    *)
      if [ -n "$2" ]; then
        printf '%s/%s' "${2%/}" "${1#./}"
      else
        printf '%s' "$1"
      fi
      ;;
  esac
}
__dashbord_extract_caddy_flags() {
  __CFG_ARG=""
  __ADAPTER_ARG=""
  __IS_RUN=0
  __want=""
  while IFS= read -r __arg; do
    if [ -n "$__want" ]; then
      if [ "$__want" = "cfg" ]; then __CFG_ARG="$__arg"; else __ADAPTER_ARG="$__arg"; fi
      __want=""
      continue
    fi
    case "$__arg" in
      run) __IS_RUN=1 ;;
      --config|-c) __want="cfg" ;;
      --config=*) __CFG_ARG="${__arg#--config=}" ;;
      -c=*) __CFG_ARG="${__arg#-c=}" ;;
      --adapter|-a) __want="adapter" ;;
      --adapter=*) __ADAPTER_ARG="${__arg#--adapter=}" ;;
      -a=*) __ADAPTER_ARG="${__arg#-a=}" ;;
    esac
  done
  unset __want __arg
}
__dashbord_fetch_live_caddy_config() {
  __admin_url="${DASHBORD_CADDY_ADMIN_URL:-http://127.0.0.1:2019/config/}"
  if command -v curl >/dev/null 2>&1; then
    curl -sf --max-time 2 "$__admin_url" 2>/dev/null || true
  elif command -v wget >/dev/null 2>&1; then
    wget -qO- --timeout=2 "$__admin_url" 2>/dev/null || true
  fi
}
__dashbord_pick_candidate_caddyfile() {
  __PICKED_CFG=""
  __PICKED_ERR=""
  __cwd="$1"
  if [ -n "$__cwd" ] && [ -f "$__cwd/Caddyfile" ] && ! __dashbord_is_stub_caddyfile "$__cwd/Caddyfile"; then
    __PICKED_CFG="$__cwd/Caddyfile"
    return 0
  fi
  __default_cfg="${DASHBORD_CADDY_DEFAULT_CONFIG:-/etc/caddy/Caddyfile}"
  __conf_d="${DASHBORD_CADDY_CONF_D:-/etc/caddy/conf.d}"
  __search="$2"
  __found_count=0
  __found_first=""
  __found_list=""
  __old_ifs="$IFS"
  IFS=':'
  for __cand in $__search; do
    [ -n "$__cand" ] && [ -f "$__cand" ] || continue
    if ! __dashbord_is_stub_caddyfile "$__cand"; then
      __found_count=$((__found_count + 1))
      [ -n "$__found_first" ] || __found_first="$__cand"
      __found_list="${__found_list}${__cand}
"
    fi
  done
  IFS="$__old_ifs"
  if [ "$__found_count" -eq 1 ]; then
    __PICKED_CFG="$__found_first"
    return 0
  fi
  if [ "$__found_count" -gt 1 ]; then
    __live=$(__dashbord_fetch_live_caddy_config)
    if [ -n "$__live" ]; then
      __best_cand=""
      __best_score=0
      while IFS= read -r __cand; do
        [ -n "$__cand" ] || continue
        __score=0
        __sites=$(sed -n 's/^[[:space:]]*\([^#{[:space:]][^#{]*\)[[:space:]]*{[[:space:]]*$/\1/p' "$__cand" 2>/dev/null || true)
        for __s in $__sites; do
          __h=$(printf '%s' "$__s" | sed 's|^https\?://||; s|/.*||; s|:.*||; s|,||g' || true)
          if [ -n "$__h" ] && printf '%s' "$__live" | grep -Fq "\"$__h\""; then
            __score=$((__score + 1))
          fi
        done
        if [ "$__score" -gt "$__best_score" ]; then
          __best_score="$__score"
          __best_cand="$__cand"
        fi
      done <<EOF
$__found_list
EOF
      if [ -n "$__best_cand" ]; then
        __PICKED_CFG="$__best_cand"
        return 0
      fi
    fi
    __PICKED_CFG="$__found_first"
    return 0
  fi
  if [ -f "$__default_cfg" ] && ls "$__conf_d"/*.caddy >/dev/null 2>&1; then
    __PICKED_CFG="$__default_cfg"
    return 0
  fi
  __live=$(__dashbord_fetch_live_caddy_config)
  if printf '%s' "$__live" | grep -q '"servers"'; then
    __PICKED_ERR="unknown_live_config"
    return 1
  fi
  __PICKED_CFG="$__default_cfg"
  return 0
}
__dashbord_check_caddy_adapter() {
  if [ -n "$__ADAPTER_ARG" ] && [ "$__ADAPTER_ARG" != "caddyfile" ]; then
    CADDY_CONFIG_ERR="non_caddyfile_adapter:${__ADAPTER_ARG}:${CADDY_CONFIG}"
    return 1
  fi
  case "$CADDY_CONFIG" in
    *.json)
      if [ "$__ADAPTER_ARG" != "caddyfile" ]; then
        CADDY_CONFIG_ERR="json_config:${CADDY_CONFIG}"
        return 1
      fi
      ;;
  esac
  return 0
}
`

	if darwin {
		return common + `__dashbord_detect_caddy() {
  CADDY_MODE="stopped"
  CADDY_PID=""
  CADDY_UNIT=""
  CADDY_CONFIG=""
  CADDY_USER=""
  CADDY_CONFIG_ERR=""
  __default_cfg="${DASHBORD_CADDY_DEFAULT_CONFIG:-/etc/caddy/Caddyfile}"
  __search="${DASHBORD_CADDY_SEARCH_PATHS:-/etc/caddy/Caddyfile:/opt/homebrew/etc/Caddyfile:/usr/local/etc/Caddyfile:/etc/Caddyfile}"
  if launchctl print system/` + CaddyLaunchdLabel + ` 2>/dev/null | grep -q 'state = running'; then
    CADDY_MODE="launchd"
    CADDY_UNIT="` + CaddyLaunchdLabel + `"
    CADDY_PID=$(launchctl print system/` + CaddyLaunchdLabel + ` 2>/dev/null | awk '/pid =/{print $3; exit}' || true)
  else
    __pids=$(pgrep -x caddy 2>/dev/null || true)
    for __p in $__pids; do
      __args=$(ps -p "$__p" -o args= 2>/dev/null || true)
      [ -n "$__args" ] || continue
      CADDY_PID="$__p"
      case "$__args" in
        *" run "*) break ;;
      esac
    done
    if [ -n "$CADDY_PID" ]; then
      CADDY_MODE="manual"
    fi
  fi
  __cwd=""
  __CFG_ARG=""
  __ADAPTER_ARG=""
  if [ -n "$CADDY_PID" ]; then
    CADDY_USER=$(ps -p "$CADDY_PID" -o user= 2>/dev/null | tr -d ' \t' || true)
    __cwd=$(lsof -a -p "$CADDY_PID" -d cwd -Fn 2>/dev/null | sed -n 's/^n//p' | head -n 1 || true)
    __args=$(ps -p "$CADDY_PID" -o args= 2>/dev/null || true)
    if [ -n "$__args" ]; then
      __oldf="$-"
      set -f
      __lines=""
      for __tok in $__args; do
        __lines="${__lines}${__tok}
"
      done
      case "$__oldf" in *f*) ;; *) set +f ;; esac
      __dashbord_extract_caddy_flags <<EOF
$__lines
EOF
      if [ -n "$__CFG_ARG" ]; then
        CADDY_CONFIG=$(__dashbord_resolve_path "$__CFG_ARG" "$__cwd")
      fi
    fi
  fi
  if [ "$CADDY_MODE" = "stopped" ]; then
    CADDY_CONFIG="$__default_cfg"
    return 0
  fi
  if [ -n "$CADDY_CONFIG" ]; then
    __dashbord_check_caddy_adapter || true
    return 0
  fi
  if __dashbord_pick_candidate_caddyfile "$__cwd" "$__search"; then
    CADDY_CONFIG="$__PICKED_CFG"
  else
    CADDY_CONFIG_ERR="$__PICKED_ERR"
  fi
}
`
	}

	return common + `__dashbord_extract_unit_config() {
  __CFG_ARG=""
  __ADAPTER_ARG=""
  command -v systemctl >/dev/null 2>&1 || return 0
  __exec=$(systemctl show -p ExecStart --value "$1" 2>/dev/null || true)
  __argv=$(printf '%s\n' "$__exec" | sed -n 's/.*argv\[\]=\([^;]*\).*/\1/p' | head -n 1 || true)
  [ -n "$__argv" ] || return 0
  __oldf="$-"
  set -f
  __lines=""
  for __tok in $__argv; do
    __tok="${__tok#\"}"
    __tok="${__tok%\"}"
    __tok="${__tok#\'}"
    __tok="${__tok%\'}"
    __lines="${__lines}${__tok}
"
  done
  case "$__oldf" in *f*) ;; *) set +f ;; esac
  __dashbord_extract_caddy_flags <<EOF
$__lines
EOF
  if [ -n "$__CFG_ARG" ]; then
    __wd=$(systemctl show -p WorkingDirectory --value "$1" 2>/dev/null || true)
    __CFG_ARG=$(__dashbord_resolve_path "$__CFG_ARG" "$__wd")
  fi
}
__dashbord_detect_caddy() {
  CADDY_MODE="stopped"
  CADDY_PID=""
  CADDY_UNIT=""
  CADDY_CONFIG=""
  CADDY_USER=""
  CADDY_CONFIG_ERR=""
  __proc="${DASHBORD_CADDY_PROC_ROOT:-/proc}"
  __default_cfg="${DASHBORD_CADDY_DEFAULT_CONFIG:-/etc/caddy/Caddyfile}"
  __search="${DASHBORD_CADDY_SEARCH_PATHS:-/etc/caddy/Caddyfile:/etc/Caddyfile:/usr/local/etc/caddy/Caddyfile:/usr/local/etc/Caddyfile}"
  if command -v systemctl >/dev/null 2>&1 && systemctl is-active --quiet caddy 2>/dev/null; then
    CADDY_MODE="systemd"
    CADDY_UNIT="caddy.service"
    CADDY_PID=$(systemctl show -p MainPID --value caddy 2>/dev/null || true)
    if [ "$CADDY_PID" = "0" ]; then CADDY_PID=""; fi
  else
    __init_mnt=$(readlink "$__proc/1/ns/mnt" 2>/dev/null || true)
    __container_pid=""
    __pids=$(pgrep -x caddy 2>/dev/null || pidof caddy 2>/dev/null || true)
    for __p in $__pids; do
      [ -r "$__proc/$__p/cmdline" ] || continue
      if [ -n "$__init_mnt" ]; then
        __pmnt=$(readlink "$__proc/$__p/ns/mnt" 2>/dev/null || true)
        if [ -n "$__pmnt" ] && [ "$__pmnt" != "$__init_mnt" ]; then
          [ -n "$__container_pid" ] || __container_pid="$__p"
          continue
        fi
      fi
      __dashbord_extract_caddy_flags <<EOF
$(tr '\0' '\n' < "$__proc/$__p/cmdline" 2>/dev/null || true)
EOF
      if [ "$__IS_RUN" = "1" ] || [ -z "$CADDY_PID" ]; then
        CADDY_PID="$__p"
        if [ "$__IS_RUN" = "1" ]; then break; fi
      fi
    done
    if [ -n "$CADDY_PID" ]; then
      __u=$(ps -o unit= -p "$CADDY_PID" 2>/dev/null | tr -d ' \t' || true)
      case "$__u" in
        *.service)
          if command -v systemctl >/dev/null 2>&1; then
            __umpid=$(systemctl show -p MainPID --value "$__u" 2>/dev/null || true)
            __uexec=$(systemctl show -p ExecStart --value "$__u" 2>/dev/null || true)
            if [ "$__umpid" = "$CADDY_PID" ] || printf '%s' "$__uexec" | grep -q 'caddy'; then
              CADDY_MODE="custom_systemd"
              CADDY_UNIT="$__u"
            fi
          fi
          ;;
      esac
      if [ "$CADDY_MODE" = "stopped" ]; then
        CADDY_MODE="manual"
      fi
    elif [ -n "$__container_pid" ]; then
      CADDY_MODE="container"
      CADDY_PID="$__container_pid"
      CADDY_CONFIG_ERR="container_caddy"
      return 0
    fi
  fi
  __cwd=""
  __CFG_ARG=""
  __ADAPTER_ARG=""
  if [ -n "$CADDY_PID" ]; then
    CADDY_USER=$(ps -o user= -p "$CADDY_PID" 2>/dev/null | tr -d ' \t' || true)
    __cwd=$(readlink -f "$__proc/$CADDY_PID/cwd" 2>/dev/null || true)
    if [ -r "$__proc/$CADDY_PID/cmdline" ]; then
      __dashbord_extract_caddy_flags <<EOF
$(tr '\0' '\n' < "$__proc/$CADDY_PID/cmdline" 2>/dev/null || true)
EOF
      if [ -n "$__CFG_ARG" ]; then
        CADDY_CONFIG=$(__dashbord_resolve_path "$__CFG_ARG" "$__cwd")
      fi
    fi
  fi
  if [ -z "$CADDY_CONFIG" ] && [ -n "$CADDY_UNIT" ]; then
    __dashbord_extract_unit_config "$CADDY_UNIT"
    if [ -n "$__CFG_ARG" ]; then
      CADDY_CONFIG="$__CFG_ARG"
    fi
  fi
  if [ "$CADDY_MODE" = "stopped" ]; then
    __dashbord_extract_unit_config "caddy.service"
    if [ -n "$__CFG_ARG" ]; then
      CADDY_CONFIG="$__CFG_ARG"
    else
      CADDY_CONFIG="$__default_cfg"
    fi
  fi
  if [ -n "$CADDY_CONFIG" ]; then
    __dashbord_check_caddy_adapter || true
    return 0
  fi
  if __dashbord_pick_candidate_caddyfile "$__cwd" "$__search"; then
    CADDY_CONFIG="$__PICKED_CFG"
  else
    CADDY_CONFIG_ERR="$__PICKED_ERR"
  fi
}
`
}

// CaddyProbeScript checks that caddy is installed and prints structured key=value lines
// describing the detected host Caddy environment (parsed via ParseCaddyEnv).
func CaddyProbeScript(h *model.Host) string {
	darwin := h != nil && h.IsDarwin()
	return `set -e
if ! command -v caddy >/dev/null 2>&1; then
  echo "目标机器未安装 Caddy，请先在「新机初始化脚本」中一键安装 Caddy" >&2
  exit 1
fi
` + CaddyDetectShellFunc(darwin) + `__dashbord_detect_caddy
printf 'MODE=%s\nPID=%s\nUNIT=%s\nCONFIG=%s\nUSER=%s\nERR=%s\n' "$CADDY_MODE" "$CADDY_PID" "$CADDY_UNIT" "$CADDY_CONFIG" "$CADDY_USER" "$CADDY_CONFIG_ERR"
`
}

// CaddyReloadWithEnvScript reloads a running Caddy (matching its detected mode & config path)
// or starts the standard daemon when no Caddy process is running.
func CaddyReloadWithEnvScript(h *model.Host, env CaddyEnv) string {
	cfg := env.Config
	if cfg == "" {
		cfg = DefaultCaddyConfig
	}
	qCfg := sshkit.ShellQuote(cfg)

	if h != nil && h.IsDarwin() {
		switch env.Mode {
		case "launchd", "manual":
			return "set -e\ncaddy reload --config " + qCfg + " --adapter caddyfile\n"
		default:
			return "set -e\n" +
				model.DarwinCaddyDaemonScript +
				"launchctl kickstart -k system/" + CaddyLaunchdLabel + "\n" +
				"sleep 1\n" +
				"launchctl print system/" + CaddyLaunchdLabel + " | grep -q 'state = running'\n"
		}
	}

	switch env.Mode {
	case "systemd":
		if cfg == DefaultCaddyConfig {
			return "set -e\nsystemctl reload caddy\n"
		}
		return "set -e\ncaddy reload --config " + qCfg + " --adapter caddyfile\n"
	case "custom_systemd":
		if env.Unit != "" {
			return "set -e\ncaddy reload --config " + qCfg + " --adapter caddyfile || systemctl reload " + sshkit.ShellQuote(env.Unit) + "\n"
		}
		return "set -e\ncaddy reload --config " + qCfg + " --adapter caddyfile\n"
	case "manual":
		return "set -e\ncaddy reload --config " + qCfg + " --adapter caddyfile\n"
	default:
		return `set -e
systemctl enable caddy >/dev/null 2>&1 || true
systemctl start caddy
`
	}
}

// CaddyReloadScript auto-detects any running Caddy (including non-standard config paths or manual
// processes) and reloads it, or starts the standard daemon when no Caddy is running.
func CaddyReloadScript(h *model.Host) string {
	darwin := h != nil && h.IsDarwin()
	if darwin {
		return "set -e\n" + CaddyDetectShellFunc(true) + `__dashbord_detect_caddy
if [ -n "$CADDY_CONFIG_ERR" ]; then
  echo "无法重载 Caddy ($CADDY_CONFIG_ERR)" >&2
  exit 1
fi
case "$CADDY_MODE" in
  launchd|manual)
    caddy reload --config "$CADDY_CONFIG" --adapter caddyfile
    ;;
  *)
` + model.DarwinCaddyDaemonScript + `    launchctl kickstart -k system/` + CaddyLaunchdLabel + `
    sleep 1
    launchctl print system/` + CaddyLaunchdLabel + ` | grep -q 'state = running'
    ;;
esac
`
	}
	return "set -e\n" + CaddyDetectShellFunc(false) + `__dashbord_detect_caddy
if [ -n "$CADDY_CONFIG_ERR" ]; then
  echo "无法重载 Caddy ($CADDY_CONFIG_ERR)" >&2
  exit 1
fi
case "$CADDY_MODE" in
  systemd)
    if [ "$CADDY_CONFIG" = "/etc/caddy/Caddyfile" ]; then
      systemctl reload caddy
    else
      caddy reload --config "$CADDY_CONFIG" --adapter caddyfile
    fi
    ;;
  custom_systemd)
    caddy reload --config "$CADDY_CONFIG" --adapter caddyfile || systemctl reload "$CADDY_UNIT"
    ;;
  manual)
    caddy reload --config "$CADDY_CONFIG" --adapter caddyfile
    ;;
  *)
    systemctl enable caddy >/dev/null 2>&1 || true
    systemctl start caddy
    ;;
esac
`
}

// CaddyReloadIfRunningScript reloads any running Caddy (systemd, custom unit, launchd, or manual)
// using its active Caddyfile; it is a no-op when Caddy is not running.
func CaddyReloadIfRunningScript(h *model.Host) string {
	darwin := h != nil && h.IsDarwin()
	if darwin {
		return CaddyDetectShellFunc(true) + `__dashbord_detect_caddy
if [ -z "$CADDY_CONFIG_ERR" ] && { [ "$CADDY_MODE" = "launchd" ] || [ "$CADDY_MODE" = "manual" ]; }; then
  caddy reload --config "$CADDY_CONFIG" --adapter caddyfile
fi
`
	}
	return CaddyDetectShellFunc(false) + `__dashbord_detect_caddy
if [ -z "$CADDY_CONFIG_ERR" ]; then
  case "$CADDY_MODE" in
    systemd)
      if [ "$CADDY_CONFIG" = "/etc/caddy/Caddyfile" ]; then
        systemctl reload caddy
      else
        caddy reload --config "$CADDY_CONFIG" --adapter caddyfile
      fi
      ;;
    custom_systemd)
      caddy reload --config "$CADDY_CONFIG" --adapter caddyfile || systemctl reload "$CADDY_UNIT"
      ;;
    manual)
      caddy reload --config "$CADDY_CONFIG" --adapter caddyfile
      ;;
  esac
fi
`
}

// CaddyDiagScript prints recent Caddy errors, running Caddy processes, and who holds ports 80/443/2019.
func CaddyDiagScript(h *model.Host) string {
	return CaddyDiagWithEnvScript(h, CaddyEnv{})
}

// CaddyDiagWithEnvScript prints targeted diagnostics for the detected Caddy environment.
func CaddyDiagWithEnvScript(h *model.Host, env CaddyEnv) string {
	if h != nil && h.IsDarwin() {
		return `echo "=== Caddy 最近错误日志 ==="
tail -n 40 /var/log/caddy/caddy.log 2>/dev/null | grep -iE 'error|bind|fail|listen|tls|denied' | tail -n 6 || true
echo "=== 当前运行中的 Caddy 进程 ==="
ps -eo pid,user,args 2>/dev/null | grep '[c]addy' || echo "(无运行中的 Caddy 进程)"
echo "=== 80 / 443 / 2019 端口当前占用 ==="
lsof -nP -iTCP:80 -iTCP:443 -iTCP:2019 -sTCP:LISTEN 2>/dev/null || echo "(80/443/2019 未被占用)"`
	}
	unit := "caddy"
	if env.Unit != "" {
		unit = env.Unit
	}
	qUnit := sshkit.ShellQuote(unit)
	return `echo "=== Caddy 最近错误日志 ==="
journalctl -u ` + qUnit + ` -n 12 --no-pager 2>/dev/null | grep -iE 'error|bind|fail|listen|tls|denied' | tail -n 6 || journalctl -u ` + qUnit + ` -n 8 --no-pager 2>/dev/null || true
echo "=== 当前运行中的 Caddy 进程 ==="
ps -eo pid,user,args 2>/dev/null | grep '[c]addy' || echo "(无运行中的 Caddy 进程)"
echo "=== 80 / 443 / 2019 端口当前占用 ==="
ss -tlnp 2>/dev/null | grep -E ':80 |:443 |:2019 ' || echo "(80/443/2019 未被占用)"`
}

// CaddyLogsCmd follows the Caddy daemon log.
func CaddyLogsCmd(h *model.Host) (cmd, label string) {
	if h != nil && h.IsDarwin() {
		return "tail -n 200 -F /var/log/caddy/caddy.log", "/var/log/caddy/caddy.log"
	}
	return "journalctl -u caddy -n 200 -f --no-pager", "journalctl -u caddy"
}

// CaddyApplySiteShell renders a self-contained Linux bash snippet (safe under `set -euo pipefail`,
// assuming the caller defines a `log()` helper) that writes siteB64 to sitePath, auto-detects
// the active Caddyfile (including non-standard paths such as /etc/Caddyfile and non-systemd
// Caddy processes), injects `import /etc/caddy/conf.d/*.caddy`, validates, and reloads Caddy
// with full rollback on error.
func CaddyApplySiteShell(sitePath, siteB64, missingCaddyMsg string) string {
	if missingCaddyMsg == "" {
		missingCaddyMsg = "目标机器未安装 Caddy"
	}
	return fmt.Sprintf(`if ! command -v caddy >/dev/null 2>&1; then echo %s >&2; exit 1; fi
`, sshkit.ShellQuote(missingCaddyMsg)) + CaddyDetectShellFunc(false) + fmt.Sprintf(`__dashbord_detect_caddy
if [ -n "$CADDY_CONFIG_ERR" ]; then
  echo "无法自动复用当前 Caddy（$CADDY_CONFIG_ERR），请检查运行中的 Caddy 配置或改用标准 systemd caddy.service" >&2
  exit 1
fi
SITE=%s
mkdir -p /etc/caddy/conf.d "$(dirname "$CADDY_CONFIG")"
__SITE_BAK="$(mktemp)"
__SITE_EXISTED=0
if [ -f "$SITE" ]; then cp -f "$SITE" "$__SITE_BAK"; __SITE_EXISTED=1; fi
__MAIN_BAK="$(mktemp)"
__MAIN_TOUCHED=0
__MAIN_EXISTED=0
if [ ! -f "$CADDY_CONFIG" ]; then
  __MAIN_TOUCHED=1
  printf '# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' > "$CADDY_CONFIG"
elif ! grep -qE '^[[:space:]]*import[[:space:]]+/etc/caddy/conf\.d/\*\.caddy([[:space:]]|$)' "$CADDY_CONFIG"; then
  cp -f "$CADDY_CONFIG" "$__MAIN_BAK"
  __MAIN_EXISTED=1
  __MAIN_TOUCHED=1
  printf '\n# Managed by Dashbord\nimport /etc/caddy/conf.d/*.caddy\n' >> "$CADDY_CONFIG"
fi
restore_caddy_site() {
  if [ "$__SITE_EXISTED" = "1" ]; then cp -f "$__SITE_BAK" "$SITE"; else rm -f "$SITE"; fi
  if [ "$__MAIN_TOUCHED" = "1" ]; then
    if [ "$__MAIN_EXISTED" = "1" ]; then cp -f "$__MAIN_BAK" "$CADDY_CONFIG"; else rm -f "$CADDY_CONFIG"; fi
  fi
  rm -f "$__SITE_BAK" "$__MAIN_BAK"
}
printf '%%s' %s | base64 -d > "$SITE"
if ! __VAL_OUT=$(caddy validate --config "$CADDY_CONFIG" --adapter caddyfile 2>&1); then
  restore_caddy_site
  printf '%%s\n' "$__VAL_OUT" >&2
  echo "Caddy 配置校验失败，已还原" >&2
  exit 1
fi
CADDY_FAIL=""
case "$CADDY_MODE" in
  systemd)
    if [ "$CADDY_CONFIG" = "/etc/caddy/Caddyfile" ]; then
      systemctl reload caddy || CADDY_FAIL=systemd
    else
      caddy reload --config "$CADDY_CONFIG" --adapter caddyfile || CADDY_FAIL=reload
      if [ -z "$CADDY_FAIL" ]; then log "已复用非标准 Caddy 配置 $CADDY_CONFIG 并热加载"; fi
    fi
    ;;
  custom_systemd)
    caddy reload --config "$CADDY_CONFIG" --adapter caddyfile || systemctl reload "$CADDY_UNIT" || CADDY_FAIL=custom_systemd
    if [ -z "$CADDY_FAIL" ]; then log "已复用自定义服务 $CADDY_UNIT ($CADDY_CONFIG) 并热加载"; fi
    ;;
  manual)
    caddy reload --config "$CADDY_CONFIG" --adapter caddyfile || CADDY_FAIL=manual
    if [ -z "$CADDY_FAIL" ]; then log "Caddy 不是由 systemd 管理（PID $CADDY_PID，配置 $CADDY_CONFIG），已通过 caddy reload 热加载"; fi
    ;;
  *)
    systemctl enable caddy >/dev/null 2>&1 || true
    systemctl start caddy || CADDY_FAIL=systemd
    ;;
esac
if [ -n "$CADDY_FAIL" ]; then
  restore_caddy_site
  journalctl -u "${CADDY_UNIT:-caddy}" -n 15 --no-pager >&2 2>/dev/null || true
  ps -eo pid,user,args 2>/dev/null | grep '[c]addy' >&2 || true
  if command -v ss >/dev/null 2>&1; then ss -ltnp 2>/dev/null | grep -E ':(80|443|2019) ' >&2 || true; fi
  echo "Caddy 重载失败，已还原（若 80/443/2019 被其他程序占用，请先检查运行中的进程或改用 systemctl 管理 Caddy）" >&2
  exit 1
fi
rm -f "$__SITE_BAK" "$__MAIN_BAK"
`, sshkit.ShellQuote(sitePath), sshkit.ShellQuote(siteB64))
}
