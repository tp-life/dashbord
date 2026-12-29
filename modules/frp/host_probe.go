// 穿透组件探测由本模块维护。部署只借出本次巡检的连接，不参与配置文件查找或解析。
package frp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

const hostProbeV1 = "frp.host_probe.v1"

// probeStatus 仅返回组件状态、版本和展示摘要，不传输配置文件、密钥或命令输出。
type probeStatus struct {
	Installed bool   `json:"installed"`
	Running   bool   `json:"running"`
	Managed   bool   `json:"managed"`
	Version   string `json:"version"`
	Summary   string `json:"summary"`
}

// hostProbe 接收 ctx（巡检上下文）、caller（宿主身份）及 arg（借用的 SSH 连接）。
// 返回两个组件状态的 JSON 字节。授权、连接、脚本或解析失败均返回错误，禁止部分结果覆盖旧缓存。
func (m *Module) hostProbe(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.ID != "deploy" || caller.Kind != module.KindBuiltin {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	client, ok := arg.(*sshkit.Client)
	if !ok || client == nil {
		return nil, errors.New("缺少穿透巡检连接")
	}
	h := client.Host()
	if h == nil || strings.TrimSpace(h.ID) == "" || model.IsLocalHostID(h.ID) {
		return nil, errors.New("穿透巡检只支持远端主机")
	}
	// 可选巡检与主机检查共用一次拨号。单独限制会话运行时间，失败后等待下一轮，避免阻塞同一主机的部署检查。
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, err := client.RunPOSIXScriptContext(ctx, hostProbeScript)
	if err != nil {
		return nil, err
	}
	return parseHostProbe(out)
}

// parseHostProbe 接收 out（脚本标准输出），返回完整的状态回执或格式错误。
// 忽略登录提示等无关内容。必须恰好收到两种组件各一行，明确的未安装结果才允许清除旧状态。
func parseHostProbe(out string) ([]byte, error) {
	result := make(map[string]probeStatus, 2)
	for _, line := range strings.Split(out, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok || (key != "COMP_FRPS" && key != "COMP_FRPC") {
			continue
		}
		name := strings.ToLower(strings.TrimPrefix(key, "COMP_"))
		fields := strings.Split(value, "|")
		if _, dup := result[name]; dup || len(fields) != 5 || len(value) > 1024 {
			return nil, errors.New("穿透巡检结果格式错误")
		}
		for _, v := range fields[:3] {
			if v != "1" && v != "0" {
				return nil, errors.New("穿透巡检状态无效")
			}
		}
		result[name] = probeStatus{Installed: fields[0] == "1", Running: fields[1] == "1", Managed: fields[2] == "1", Version: fields[3], Summary: fields[4]}
	}
	if len(result) != 2 {
		return nil, errors.New("穿透巡检结果不完整")
	}
	return json.Marshal(result)
}

// hostProbeScript 只读已知服务、进程与配置摘要，使用固定参数，禁止调用方传脚本。
const hostProbeScript = `
export LC_ALL=C
export PATH="$PATH:/usr/local/sbin:/usr/local/bin:/opt/homebrew/sbin:/opt/homebrew/bin"
KERNEL=$(uname -s)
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

# 探测服务端与客户端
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

probe_frp frps
probe_frp frpc
`
