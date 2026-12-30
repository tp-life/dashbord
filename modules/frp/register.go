// FRP 通过宿主总线解析主机与控制本机服务，外部模块缺席时保留配置。
package frp

import (
	"context"
	"errors"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/hostkit/eventx"

	"dashbord/modules/hostkit/sshkit"
)

// capLocalFrpc 是宿主控制本机运行 frpc 的权限。
const capLocalFrpc = "frp.local"

var _ host.Registrar = (*Module)(nil)

// hostDeletedEvent 是既有的主机删除事件，消费者仅解析稳定标识。
const hostDeletedEvent = "deploy.host_deleted"

// deletedHost 只消费被删除主机的标识，空标识由仓储忽略。
type deletedHost struct {
	HostID string `json:"host_id"`
}

// hostNameQuery 和 hostNameReply 只传递展示名称，禁止把主机凭据带入 FRP 配置和同步。
type hostNameQuery struct {
	ID string `json:"id"`
}
type hostNameReply struct {
	Found bool   `json:"found"`
	Name  string `json:"name"`
}

var hostLookupV1 = broker.Cap[hostNameQuery, hostNameReply]("deploy.host_lookup.v1")

// Register 接收 h（host.Context），装配本机运行、主机名称查询与删除订阅。返回注册结果，缺少可选提供者时按能力降级。
func (m *Module) Register(h host.Context) error {
	m.Bus = h.Bus()
	// 接收事件上下文和 p（deletedHost），仅处理明确删除。返回空回执，底层沿用既有清理语义。
	eventx.SubscribeFrom(h.Bus(), hostDeletedEvent, m.ID(), "deploy", func(_ context.Context, p deletedHost) (string, error) {
		if err := m.st.DeleteFrpByHost(p.HostID); err != nil {
			return "", err
		}
		if p.HostID != "" {
			m.emitChanged("已清理删除主机的穿透记录")
		}
		return "", nil
	})
	if caps := h.Capabilities(); caps != nil {
		// 无参数，返回宿主的本机运行权限错误，执行时重新检查。
		m.LocalAllowed = func() error { return caps.Check(capLocalFrpc) }
	}
	b := h.Broker()
	m.bus = b
	if b != nil {
		if err := b.ProvideWithLocal(m.ID(), m.Manifest().MustCapability(hostProbeV1), nil, m.hostProbe); err != nil {
			return err
		}
		if err := b.ProvideWithLocal(m.ID(), m.Manifest().MustCapability(hostComponentV1), nil, m.hostComponent); err != nil {
			return err
		}
	}
	if m.st.HostName == nil {
		// 按 hostID（string）查询名称，主机不存在或能力拒绝时返回空串，不删引用。
		m.st.HostName = func(hostID string) string {
			if hostID == "" {
				return ""
			}
			// 名称仅用于展示。仓储钩子没有上游请求上下文，限制单次等待时间并禁止重试。
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			res, err := hostLookupV1.Invoke(ctx, b, m.ID(), hostNameQuery{ID: hostID})
			if err != nil || !res.Found {
				return ""
			}
			return res.Name
		}
	}
	if _, none := m.local.(noLocal); none || m.local == nil {
		m.local = brokerLocal{b: b, caller: m.ID()}
	}
	// 接收任务上下文、连接和日志回调，返回代理安装错误。宿主逐次校验权限，连接由任务持有。
	m.EnsureCaddy = func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
		if b == nil {
			return broker.ErrCapabilityUnavailable
		}
		_, err := b.CallLocal(ctx, broker.BuiltinCaller(m.ID()), ensureCaddyV1, struct {
			Client *sshkit.Client
			Emit   func(string)
		}{client, emit})
		return err
	}
	// 接收任务上下文、目标连接、域名、覆盖值及日志回调，返回解析错误。目标信息从连接获取，避免另传主机或凭据。
	m.UpsertWildcardDNS = func(ctx context.Context, client *sshkit.Client, name, override string, emit func(string)) error {
		if b == nil {
			return broker.ErrCapabilityUnavailable
		}
		_, err := b.CallLocal(ctx, broker.BuiltinCaller(m.ID()), upsertWildcardDNSV1, struct {
			Client         *sshkit.Client
			Name, Override string
			Emit           func(string)
		}{client, name, override, emit})
		return err
	}
	return nil
}

// brokerLocal 通过总线控制本模块的本机单元，不直接访问本机服务仓储。
type brokerLocal struct {
	b      *broker.Broker
	caller string
}

// StatusOfRef 接收上下文及单元类型、作用域、名称（string），返回状态，无法访问时标记未知。
func (l brokerLocal) StatusOfRef(ctx context.Context, kind, scope, ref string) UnitStatus {
	st, err := unitStatusV1.Invoke(ctx, l.b, l.caller, ServiceRef{Kind: kind, Scope: scope, Ref: ref})
	if err != nil {
		return UnitStatus{State: stateUnknown, Message: err.Error()}
	}
	return st
}

// ControlRef 接收上下文及单元类型、作用域、名称和动作（string），返回状态与能力调用错误。
func (l brokerLocal) ControlRef(ctx context.Context, kind, scope, ref, action string) (UnitStatus, error) {
	return unitControlV1.Invoke(ctx, l.b, l.caller, unitAction{
		ServiceRef: ServiceRef{Kind: kind, Scope: scope, Ref: ref}, Action: action,
	})
}

// EnsureListed 接收上下文及 reg（UnitRegistration），返回登记错误，未装配时跳过。
func (l brokerLocal) EnsureListed(ctx context.Context, reg UnitRegistration) error {
	_, err := unitRegisterV1.Invoke(ctx, l.b, l.caller, reg)
	return err
}

// Unlist 接收上下文及 ref（ServiceRef），返回撤销错误，未装配时跳过。
func (l brokerLocal) Unlist(ctx context.Context, ref ServiceRef) error {
	_, err := unitUnregisterV1.Invoke(ctx, l.b, l.caller, ref)
	return err
}

// noLocal 在宿主尚未装配时不运行本机操作，读取结果保持未知。
type noLocal struct{}

// StatusOfRef 接收上下文及单元类型、作用域、名称（string），返回状态，无法访问时标记未知。
func (noLocal) StatusOfRef(context.Context, string, string, string) UnitStatus {
	return UnitStatus{State: stateUnknown}
}

// ControlRef 接收上下文及单元类型、作用域、名称和动作（string），返回状态与能力调用错误。
func (noLocal) ControlRef(context.Context, string, string, string, string) (UnitStatus, error) {
	return UnitStatus{}, broker.ErrCapabilityUnavailable
}

// EnsureListed 接收上下文及 reg（UnitRegistration），返回登记错误，未装配时跳过。
func (noLocal) EnsureListed(context.Context, UnitRegistration) error { return nil }

// Unlist 接收上下文及 ref（ServiceRef），返回撤销错误，未装配时跳过。
func (noLocal) Unlist(context.Context, ServiceRef) error { return nil }

// sudoInputV1 是穿透模块在导入本机服务配置时消费的可选原生协议。
const sudoInputV1 = "local.sudo_input.v1"

// NewLocalRunner 接收 b（当前工作台的能力总线），返回穿透模块专用执行器，无构造错误。
// 必须由宿主显式选择本机执行，空执行器或测试替身不能隐式获得系统命令权限。
func NewLocalRunner(b *broker.Broker) cmdkit.Runner {
	// 接收 ctx（命令上下文）和 input（单次写入口），返回授权、读取或取消错误。
	// 原生调用沿用内核超时上限，不自动重试。缺席时只用系统免密模式，停用和拒绝则中止。
	return cmdkit.NewAuthorizedRunner(func(ctx context.Context, input cmdkit.SudoInput) error {
		if b == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(ctx, broker.DefaultTimeout)
		defer cancel()
		_, err := b.CallLocal(ctx, broker.BuiltinCaller("frp"), sudoInputV1, input)
		if broker.IsUnavailable(err) && !errors.Is(err, module.ErrModuleDisabled) {
			return nil
		}
		return err
	})
}
