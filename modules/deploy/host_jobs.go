// 部署为受信任模块提供主机预检和后台任务。配置、脚本及执行结果的业务归属留在提交方。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/deploy/monitor"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// 仅共享版本化协议。消息结构由两端各自定义，连接和日志回调仅限当前进程。
const (
	capDeployHostDialV1 = "deploy.host_dial.v1"
	ensureCaddyV1       = "deploy.ensure_caddy.v1"
	upsertWildcardDNSV1 = "deploy.upsert_wildcard_dns.v1"
	hostTargetV1        = "deploy.host_target.v1"
	hostJobV1           = "deploy.host_job.v1"
	frpComponentV1      = "frp.host_component.v1"
)

// hostJobMessage 描述原生消息形状。闭包只在当前进程内传递，任务日志与快照不序列化回调或安装参数。
type hostJobMessage = struct {
	HostID string
	Title  string
	Run    func(context.Context, *sshkit.Client, func(string)) error
}

// allowHostJobs 校验 caller（宿主身份），返回是否允许提交原生任务，不信任外部声明的模块名。
func allowHostJobs(caller broker.Caller) bool {
	return caller.Internal && caller.Kind == module.KindBuiltin && caller.ID == "frp"
}

// hostTarget 接收 ctx（请求上下文）、caller（宿主身份）和 arg（JSON 原文）。
// 返回名称、主机地址及平台，绝不返回 SSH 密钥或 DNS 凭据。授权、格式或配置错误直接返回。
func (s *Server) hostTarget(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !allowHostJobs(caller) {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var q struct {
		ID       string `json:"id"`
		CheckDNS bool   `json:"check_dns"`
	}
	raw, ok := arg.(json.RawMessage)
	if !ok || json.Unmarshal(raw, &q) != nil {
		return nil, errors.New("主机预检请求无效")
	}
	if q.CheckDNS {
		// 预览尚未选择机器时只检查账号是否就绪，不向 DNS 服务发送请求。
		if _, err := s.newCFClient(""); err != nil {
			return nil, err
		}
		if q.ID == "" {
			return json.Marshal(struct{}{})
		}
	}
	id := strings.TrimSpace(q.ID)
	if id == "" || model.IsLocalHostID(id) {
		return nil, errors.New("请选择远端主机")
	}
	h, err := s.Store.GetHost(id)
	// 只有确定缺失才允许消费方进入悬空引用修复流程，停用、鉴权失败或暂时性错误必须与缺失区分。
	if errors.Is(err, model.ErrNotFound) {
		return json.Marshal(map[string]any{"id": id, "found": false})
	}
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]any{"found": true, "id": h.ID, "name": h.Name, "host": h.Host, "darwin": h.IsDarwin()})
}

// hostJob 接收 ctx（提交上下文）、caller（宿主身份）和 arg（原生任务消息），返回任务快照字节或校验、排队错误。
// 远程安装使用主机初始化队列，延续原有取消、互斥和进度订阅。任务启动后独立于 HTTP 连接。
func (s *Server) hostJob(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !allowHostJobs(caller) {
		return nil, broker.ErrCapabilityDenied
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	q, ok := arg.(hostJobMessage)
	if !ok || q.Run == nil || strings.TrimSpace(q.HostID) == "" || model.IsLocalHostID(strings.TrimSpace(q.HostID)) || strings.TrimSpace(q.Title) == "" || len(q.Title) > 128 {
		return nil, errors.New("主机任务参数无效")
	}
	// 回调接收独立任务上下文、主机和日志出口，返回建连或执行错误。SSH 只在任务内打开，所有路径均关闭。
	snap, err := s.InitTasks.StartJob(q.HostID, q.Title, func(jobCtx context.Context, h *deploymodel.Host, emit func(string)) error {
		// HTTP 返回后提供方或发起方可能已停用，建连前按两端当前注册状态再判断。
		if !broker.Available(s.bus, hostJobV1) || !broker.Available(s.bus, frpComponentV1) {
			return broker.ErrCapabilityUnavailable
		}
		emit(fmt.Sprintf("正在连接目标机器 %s (%s@%s)...", h.Name, h.Username, h.Host))
		client, err := sshkit.DialContext(jobCtx, h.Connection(), hostDialTimeout)
		if err != nil {
			return err
		}
		defer client.Close()
		if err := q.Run(jobCtx, client, emit); err != nil {
			return err
		}
		// 安装成功后刷新主机组件。探测失败不改变安装结果，后续巡检可重试。
		_, _ = monitor.ProbeHost(jobCtx, s.Store, h.ID, s.probeFRP)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return json.Marshal(snap)
}
