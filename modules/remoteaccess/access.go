// 连接用例通过本地目录端口重新解析稳定身份，防止在等待确认或拨号期间复用失效的地址。
package remoteaccess

import (
	"context"
	"dashbord/modules/remoteaccess/domain"
	"fmt"
)

// checkRoute 检查快照 snap、设备标识 id、类型 kind、稳定键 key、作用域 scope 及原路由 route。
// 字符串参数均来自服务端准备记录。成功返回空，断网、切换执行机、节点消失或地址改变时拒绝继续。
func checkRoute(snap *NetworkSnapshot, id, kind, key, scope string, route domain.RouteSnapshot) error {
	if snap == nil || !snap.Connected || scope == "" || scope != scopeKeyFromSnapshot(snap) ||
		route.ExecHostID != snap.ExecHostID || (route.ExecMode == "remote_host") != snap.Remote || route.TargetAddr == "" {
		return domain.ErrScopeMismatch
	}
	identity := domain.DeviceIdentity{ControlURL: snap.ControlURL, NetworkID: snap.NetworkID, AccountScope: snap.AccountScope, TargetKind: kind, TargetKey: key}
	if identity.SyncEntityID() != id {
		return domain.ErrIdentityChanged
	}
	if kind == domain.TargetKindSubnet {
		if !domain.IsAddrInRoutes(route.TargetAddr, snap.AuthorizedRoutes) || identity.Normalize().TargetKey != route.TargetAddr {
			return domain.ErrNoRoute
		}
		return nil
	}
	for _, peer := range snap.Peers {
		if peer.NodeID == key && pickPrimaryIP(peer.IPs) == route.TargetAddr {
			return nil
		}
	}
	return fmt.Errorf("%w: 节点已离网或地址发生变化，请重新选择设备", domain.ErrIdentityChanged)
}

// recheckAccess 在握手结束和使用文件通道前复核授权。ctx 为请求上下文，ls 为活动会话，files 指定是否单独申请文件能力。
// 返回当前本机策略或目录、策略、身份错误。先复制会话再访问目录和只读仓储，避免持锁执行外部调用。
func (m *Module) recheckAccess(ctx context.Context, ls *liveSession, files bool) (domain.AccessPolicy, error) {
	if m.Enabled != nil && !m.Enabled() {
		return domain.AccessPolicy{}, domain.ErrPolicyDenied
	}
	pol, err := m.st.GetPolicy()
	if err != nil {
		return pol, err
	}
	ls.mu.Lock()
	meta, kind, key := ls.Meta, ls.TargetKind, ls.TargetKey
	ls.mu.Unlock()
	if meta.State == domain.SessionEnded || meta.State == domain.SessionFailed {
		return pol, domain.ErrSessionExpired
	}
	if meta.AuthGeneration != m.currentAuthGeneration() {
		return pol, domain.ErrAuthRequired
	}
	snap, err := m.Catalog.Snapshot(ctx)
	if err != nil {
		return pol, err
	}
	if err := checkRoute(snap, meta.DeviceID, kind, key, meta.ScopeKey, meta.Route); err != nil {
		return pol, err
	}
	protocol, purpose := meta.Protocol, meta.Purpose
	if files {
		if purpose != domain.PurposeTerminal && purpose != domain.PurposeFiles {
			return pol, domain.ErrPolicyDenied
		}
		protocol, purpose = domain.ProtocolSFTP, domain.PurposeFiles
	}
	return pol, domain.EvaluateAccess(pol, domain.AccessRequest{TargetKind: kind, TargetKey: key, TargetIP: meta.Route.TargetAddr, Protocol: protocol, Purpose: purpose, ViaServerRelay: m.isServerProfile() || meta.Route.ViaRelay, AuthorizedRoutes: snap.AuthorizedRoutes, WantFileTransfer: files})
}
