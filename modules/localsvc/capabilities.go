package localsvc

import (
	"context"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/eventx"
	"dashbord/modules/localsvc/contract"
	projectscontract "dashbord/modules/projects/contract"
)

var _ host.Registrar = (*Module)(nil)

// Register implements host.Registrar: 本机服务 takes the event bus from the host (unless the host
// set one already) and publishes the capabilities sibling modules use to run their own units
// (frp's local frpc).
func (m *Module) Register(h host.Context) error {
	if m.Events == nil {
		m.Events = h.Bus()
	}
	eventx.Subscribe(h.Bus(), projectscontract.EventDeleted, m.ID(), func(_ context.Context, p projectscontract.DeletedEvent) (string, error) {
		return "", m.st.UnlinkProject(p.ProjectID)
	})
	m.RegisterCapabilities(h.Broker())
	return nil
}

// RegisterCapabilities publishes local.ref_status / control_ref / register / unregister.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	spec := func(title, desc, effect string) module.CapabilitySpec {
		return module.CapabilitySpec{Title: title, Description: desc, Effect: effect, Visibility: "compiled_only"}
	}
	_ = contract.RefStatusV1.Provide(b, m.ID(), spec("查询本机服务状态", "按类型 / 作用域 / 名称查询服务状态（不必在本机服务列表中）", "read"),
		func(ctx context.Context, _ broker.Caller, r contract.ServiceRef) (contract.RefStatus, error) {
			return contractStatus(m.StatusOfRef(ctx, r.Kind, r.Scope, r.Ref)), nil
		})
	_ = contract.ControlRefV1.Provide(b, m.ID(), spec("启停本机服务", "按类型 / 作用域 / 名称启动、停止或重启服务（调用方只能控制自己管理的服务）", "write"),
		func(ctx context.Context, _ broker.Caller, r contract.ControlReq) (contract.RefStatus, error) {
			st, err := m.ControlRef(ctx, r.Kind, r.Scope, r.Ref, r.Action)
			return contractStatus(st), err
		})
	_ = contract.RegisterV1.Provide(b, m.ID(), spec("登记本机服务", "将服务加入本机服务列表（同类型 / 作用域 / 名称已存在时不重复登记）", "write"),
		func(_ context.Context, _ broker.Caller, r contract.Registration) (contract.RegisterRes, error) {
			return m.registerRef(r)
		})
	_ = contract.UnregisterV1.Provide(b, m.ID(), spec("移除本机服务登记", "从本机服务列表移除指定类型 / 作用域 / 名称的服务", "write"),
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
