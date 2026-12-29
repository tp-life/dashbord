// 穿透模块只依赖当前宿主的主机能力和 SSH 基础库。远端主机缺席时保留本机配置和原始引用。
package frp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"

	"dashbord/modules/hostkit/sshkit"
)

// 仅共享版本化协议。消息结构由两端各自定义，连接和日志回调仅限当前进程。
const (
	capDeployHostDialV1 = "deploy.host_dial.v1"
	ensureCaddyV1       = "deploy.ensure_caddy.v1"
	upsertWildcardDNSV1 = "deploy.upsert_wildcard_dns.v1"
	hostTargetV1        = "deploy.host_target.v1"
	hostJobV1           = "deploy.host_job.v1"
	hostComponentV1     = "frp.host_component.v1"
)

// remoteTarget 为本模块的只读主机投影，地址仅用作接管时的默认值，不携带连接凭据。
type remoteTarget struct {
	Found  *bool  `json:"found"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Host   string `json:"host"`
	Darwin bool   `json:"darwin"`
}

// errTargetMissing 只代表提供方明确确认主机不存在，不能用于权限错误。
var errTargetMissing = errors.New("未找到目标机器")

// hostTarget 通过 ctx（请求上下文）和 id（主机标识）读取目标，checkDNS 表示校验域名账号。
// 返回目标投影或权限、缺失及解码错误。预览时允许只校验账号，禁止将设备自身当作远端。
func (m *Module) hostTarget(ctx context.Context, id string, checkDNS bool) (remoteTarget, error) {
	var target remoteTarget
	if m.bus == nil {
		return target, broker.ErrCapabilityUnavailable
	}
	raw, err := json.Marshal(map[string]any{"id": id, "check_dns": checkDNS})
	if err != nil {
		return target, err
	}
	// 只读预检不建立网络连接，使用短时限防止宿主关闭时阻塞界面。
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	v, err := m.bus.CallLocal(ctx, broker.BuiltinCaller(m.ID()), hostTargetV1, json.RawMessage(raw))
	if err != nil {
		return target, err
	}
	data, ok := v.([]byte)
	if !ok || json.Unmarshal(data, &target) != nil || target.ID != id || (id != "" && target.Found == nil) {
		return remoteTarget{}, errors.New("主机预检响应无效")
	}
	if target.Found != nil && !*target.Found {
		return remoteTarget{}, errTargetMissing
	}
	return target, nil
}

// writeTargetError 接收 w（响应）和 err（目标查询错误），无返回值。仅确实缺失时报告找不到主机，避免误导用户重建引用。
func writeTargetError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errTargetMissing):
		httpx.WriteErr(w, http.StatusNotFound, err)
	case errors.Is(err, broker.ErrCapabilityDenied):
		httpx.WriteErr(w, http.StatusForbidden, errors.New("没有访问目标机器的权限"))
	default:
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("远端主机能力不可用"))
	}
}

// startHostJob 以 ctx（提交上下文）、id 和 title（主机标识及任务名）、run（原生任务回调）申请排队。
// 返回既有任务快照 JSON 或授权、入队错误。提交结果未知时禁止自动重试，防止重复安装。
func (m *Module) startHostJob(ctx context.Context, id, title string, run func(context.Context, *sshkit.Client, func(string)) error) (json.RawMessage, error) {
	if m.bus == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	arg := struct {
		HostID string
		Title  string
		Run    func(context.Context, *sshkit.Client, func(string)) error
	}{id, title, run}
	v, err := m.bus.CallLocal(ctx, broker.BuiltinCaller(m.ID()), hostJobV1, arg)
	if err != nil {
		return nil, err
	}
	data, ok := v.([]byte)
	if !ok || !json.Valid(data) {
		return nil, errors.New("主机任务回执无效，请检查任务列表")
	}
	return json.RawMessage(data), nil
}
