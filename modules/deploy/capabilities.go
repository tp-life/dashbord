// 部署的宿主能力适配器按来源和调用方式限制可见数据。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/deploy/contract"
	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
)

// detectProjectV1 只使用进程内 JSON 消息，项目端按自己的字段投影解码。
const detectProjectV1 = "deploy.detect_project.v1"

// hostDialTimeout 限制主机握手时间，避免失联目标长期占用连接。
const hostDialTimeout = 15 * time.Second

// RegisterCapabilities 接收 b（当前宿主能力总线），登记部署提供的原生能力和主机名称查询。
// 无返回值，缺少总线时跳过。路径、连接及凭据不能通过通用 JSON 入口传递。
func (s *Server) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := s.Manifest()
	_ = b.ProvideWithLocal(s.ID(), man.MustCapability(searchTargetsV1), nil, s.searchTargets)
	_ = b.ProvideWithLocal(s.ID(), man.MustCapability(referenceLookupV1), nil, s.lookupReferences)
	_ = b.ProvideWithLocal(contract.ModuleID, man.MustCapability(projectImpactV1), nil, s.projectImpact)
	s.bus = b
	// 仅在宿主装配时绑定只读端口。运行中的发布任务不持有平台凭据或项目内部类型。
	if s.DeployTasks != nil {
		s.DeployTasks.Checks = records.NewProjectReader(b)
	}
	// 注册后只读，初始化任务和定时巡检使用同一宿主的可选探测端口。
	if s.InitTasks != nil {
		s.InitTasks.ProbeComponents = s.probeFRP
	}
	// 原生能力没有通用 JSON 处理器，外部请求不能注入任务或读取连接属性。
	_ = b.ProvideWithLocal(contract.ModuleID, man.MustCapability(sshTargetV1), nil, s.sshTarget)
	_ = b.ProvideWithLocal(contract.ModuleID, man.MustCapability(connectorTargetV1), nil, s.connectorTarget)
	_ = b.ProvideWithLocal(contract.ModuleID, man.MustCapability(hostLinksV1), nil, s.hostLinks)
	_ = b.ProvideWithLocal(contract.ModuleID, man.MustCapability(hostTargetV1), nil, s.hostTarget)
	_ = b.ProvideWithLocal(contract.ModuleID, man.MustCapability(hostJobV1), nil, s.hostJob)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(ensureCaddyV1),
		nil,
		// 接收 ctx（调用上下文）、caller（宿主身份）和 arg（原生消息），返回能力结果或授权、参数和执行错误。
		func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
			if !allowHostJobs(caller) {
				return nil, broker.ErrCapabilityDenied
			}
			req, ok := arg.(struct {
				Client *sshkit.Client
				Emit   func(string)
			})
			if !ok || req.Client == nil || req.Client.Host() == nil || req.Emit == nil {
				return nil, errors.New("invalid EnsureCaddyArg")
			}
			return nil, s.EnsureCaddy(ctx, req.Client, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(upsertWildcardDNSV1),
		nil,
		// 接收 ctx（调用上下文）、caller（宿主身份）和 arg（原生消息），返回能力结果或授权、参数和执行错误。
		func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
			if !allowHostJobs(caller) {
				return nil, broker.ErrCapabilityDenied
			}
			req, ok := arg.(struct {
				Client         *sshkit.Client
				Name, Override string
				Emit           func(string)
			})
			if !ok || req.Client == nil || req.Client.Host() == nil || req.Emit == nil {
				return nil, errors.New("invalid UpsertWildcardDNSArg")
			}
			return nil, s.UpsertWildcardDNS(ctx, req.Client.Host(), req.Client, req.Name, req.Override, req.Emit)
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(detectProjectV1),
		nil,
		// 按 caller（宿主身份）解析 arg（JSON 原文），返回探测结果字节或授权、输入和访问错误。
		// 禁用通用调用入口，防止面板通过自报模块名获取本机路径。
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			// 参数为 JSON 原文，拒绝其他类型以及空消息，避免把缺失路径当作当前工作目录。
			raw, ok := arg.(json.RawMessage)
			if !ok {
				return nil, errors.New("项目探测消息无效")
			}
			var q struct {
				Path    string `json:"path"`
				DirOnly bool   `json:"dir_only"`
			}
			if err := json.Unmarshal(raw, &q); err != nil {
				return nil, err
			}
			d, err := detectForProjects(caller, q.Path, q.DirOnly)
			if err != nil {
				return nil, err
			}
			return json.Marshal(d)
		},
	)

	_ = contract.HostLookupV1.Provide(b, contract.ModuleID, man.MustCapability(contract.HostLookupV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.HostLookupReq) (contract.HostLookupRes, error) {
			h, err := s.Store.GetHost(strings.TrimSpace(req.ID))
			if err != nil || h == nil {
				return contract.HostLookupRes{}, nil
			}
			return contract.HostLookupRes{Found: true, Name: h.Name}, nil
		})

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(capDeployHostDialV1),
		nil,
		// 接收 ctx（调用上下文）、caller（宿主身份）和 arg（原生消息），返回能力结果或授权、参数和执行错误。
		func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
			if !caller.Internal || caller.Kind != module.KindBuiltin || (caller.ID != "frp" && caller.ID != "notes" && caller.ID != "connectors") {
				return nil, broker.ErrCapabilityDenied
			}
			req, ok := arg.(struct{ HostID string })
			if !ok || strings.TrimSpace(req.HostID) == "" || model.IsLocalHostID(strings.TrimSpace(req.HostID)) {
				return nil, errors.New("invalid HostDialArg")
			}
			h, err := s.Store.GetHost(strings.TrimSpace(req.HostID))
			if err != nil {
				return nil, err
			}
			return sshkit.DialContext(ctx, h.Connection(), hostDialTimeout)
		},
	)
}

// detectForProjects 仅允许调用者 caller（broker.Caller）以项目身份探测路径 p（string）。
// dirOnly（bool）指定快速目录识别。返回识别结果，非授权调用、空路径或探测失败均返回错误。
func detectForProjects(caller broker.Caller, p string, dirOnly bool) (DetectedProject, error) {
	if !caller.Internal || caller.ID != "projects" || caller.Kind != module.KindBuiltin {
		return DetectedProject{}, broker.ErrCapabilityDenied
	}
	if strings.TrimSpace(p) == "" {
		return DetectedProject{}, errors.New("缺少项目路径")
	}
	if dirOnly {
		return DetectLocalProject(p), nil
	}
	return DetectLocalPath(p)
}
