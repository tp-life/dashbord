// 本机服务通过自身能力管理受托进程，通过宿主事件解除已经失效的项目引用。
package localsvc

import (
	"context"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"

	"dashbord/modules/hostkit/eventx"
	"dashbord/modules/localsvc/contract"
)

var _ host.Registrar = (*Module)(nil)

// projectDeletedEvent 沿用项目删除事件的稳定名称，消费者只读取解绑需要的标识。
const projectDeletedEvent = "projects.deleted"

// projectDeleted 是本机服务对删除事件的本地投影。服务属于设备，不产生跨端出站。
type projectDeleted struct {
	ProjectID string `json:"project_id"`
}

// Register 接收 h（host.Context），注册本机服务与项目解绑事件，成功返回 nil，缺少事件总线时不订阅。
func (m *Module) Register(h host.Context) error {
	// 宿主在消息到达时鉴权。检查端口、加载登记和等待退出都可能跨过权限变更，
	// 因此给进程管理器保留实时查询入口。注册阶段只赋值一次，独立装配沿用调用方授权。
	features, caps := h.Features(), h.Capabilities()
	if m.sup != nil {
		// 无参数，返回当前是否允许内置项目调用方委托本机进程，无错误。旗舰按项目开关控制入口，
		// 独立宿主还可以单独停用提供方。两端都只读取宿主公开的开关和执行授权。
		m.sup.workflowAllowed = func() bool {
			return features.Enabled(m.ID()) && features.Enabled("projects") &&
				caps.Available("local.services") && caps.Available("projects.scripts")
		}
	}
	if m.Events == nil {
		m.Events = h.Bus()
	}
	// 回调接收运行上下文和 p（projectDeleted），仅清理关联，不删除本机服务。返回空回执及数据库错误。
	eventx.SubscribeFrom(h.Bus(), projectDeletedEvent, m.ID(), "projects", func(_ context.Context, p projectDeleted) (string, error) {
		return "", m.st.UnlinkProject(p.ProjectID)
	})
	m.RegisterCapabilities(h.Broker())
	return nil
}

// RegisterCapabilities 将服务能力注册到 b（宿主总线），无返回值。缺少总线时不注册。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	m.projectBus = b
	if b == nil {
		return
	}
	man := m.Manifest()
	// 认证只允许原生写入。不得为该能力提供 JSON 回退，否则面板可能冒用内置身份。
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(sudoInputV1), nil, m.provideSudoInput)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(referenceLookupV1), nil, m.lookupReferences)
	// 只提供原生处理器，避免 HTTP 调用者通过 JSON 接口获取进程控制或日志。
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(workflowProcessV1), nil, m.handleWorkflowProcess)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(projectImpactV1), nil, m.handleProjectImpact)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(deploymentProcessV1), nil, m.handleDeploymentProcess)
	_ = contract.RefStatusV1.Provide(b, m.ID(), man.MustCapability(contract.RefStatusV1.ID),
		func(ctx context.Context, _ broker.Caller, r contract.ServiceRef) (contract.RefStatus, error) {
			return contractStatus(m.StatusOfRef(ctx, r.Kind, r.Scope, r.Ref)), nil
		})
	_ = contract.ControlRefV1.Provide(b, m.ID(), man.MustCapability(contract.ControlRefV1.ID),
		func(ctx context.Context, _ broker.Caller, r contract.ControlReq) (contract.RefStatus, error) {
			st, err := m.ControlRef(ctx, r.Kind, r.Scope, r.Ref, r.Action)
			return contractStatus(st), err
		})
	_ = contract.RegisterV1.Provide(b, m.ID(), man.MustCapability(contract.RegisterV1.ID),
		func(_ context.Context, _ broker.Caller, r contract.Registration) (contract.RegisterRes, error) {
			return m.registerRef(r)
		})
	_ = contract.UnregisterV1.Provide(b, m.ID(), man.MustCapability(contract.UnregisterV1.ID),
		func(_ context.Context, _ broker.Caller, r contract.ServiceRef) (contract.UnregisterRes, error) {
			return m.unregisterRef(r)
		})
}

func contractStatus(s RefStatus) contract.RefStatus {
	return contract.RefStatus{State: s.State, Managed: s.Managed, ServiceID: s.ServiceID, Message: s.Message}
}

func (m *Module) registerRef(r contract.Registration) (contract.RegisterRes, error) {
	if strings.TrimSpace(r.Kind) == "" || strings.TrimSpace(r.Ref) == "" {
		return contract.RegisterRes{}, errors.New("kind 与 ref 不能为空")
	}
	list, err := m.st.ListLocalServices()
	if err != nil {
		return contract.RegisterRes{}, err
	}
	for _, s := range list {
		if s.Kind == r.Kind && s.Ref == r.Ref && s.Scope == r.Scope {
			return contract.RegisterRes{ID: s.ID, Existed: true}, nil
		}
	}
	svc := LocalService{Name: r.Name, GroupName: r.GroupName, Kind: r.Kind, Ref: r.Ref, Scope: r.Scope, ConfigPaths: r.ConfigPaths, Notes: r.Notes}
	svc.Spec.LogPath = r.LogPath
	created, err := m.st.CreateLocalService(svc)
	if err != nil {
		return contract.RegisterRes{}, err
	}
	return contract.RegisterRes{ID: created.ID}, nil
}

func (m *Module) unregisterRef(r contract.ServiceRef) (contract.UnregisterRes, error) {
	list, err := m.st.ListLocalServices()
	if err != nil {
		return contract.UnregisterRes{}, err
	}
	var res contract.UnregisterRes
	for _, s := range list {
		if s.Kind == r.Kind && s.Ref == r.Ref && s.Scope == r.Scope {
			if err := m.st.DeleteLocalService(s.ID); err != nil {
				return res, err
			}
			res.Removed++
		}
	}
	return res, nil
}
