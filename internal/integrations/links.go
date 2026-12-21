// Package integrations wires the external-tool integrations into dashbord and links them to the
// built-in modules through the event bus. Each link is a subscription that degrades to a no-op
// (recorded in the event log) when the target integration is disabled or unreachable.
package integrations

import (
	"context"
	"fmt"

	"dashbord/internal/connector"
	"dashbord/internal/events"
	"dashbord/internal/integrations/proxyd"
	"dashbord/internal/integrations/tailscale"
)

// Set holds the integrations so modules can call them directly when needed.
type Set struct {
	Manager   *connector.Manager
	Proxyd    *proxyd.Integration
	Tailscale *tailscale.Integration
}

// Link subscribes the cross-module reactions.
func Link(bus *events.Bus, s Set) {
	s.Tailscale.OnChange = func() {
		bus.Publish(events.Event{Type: events.TypeConnectorDetail, Source: tailscale.ID, Summary: "Tailscale 状态已变化"})
	}

	bus.Subscribe(events.TypeHeadscaleInstalled, "proxyd · Tailscale 兼容", func(ctx context.Context, ev events.Event) (string, error) {
		hs := ev.Payload.(events.HeadscaleInstalled)
		if !s.Manager.Enabled(proxyd.ID) {
			return "proxyd 未启用，跳过", nil
		}
		changed, err := s.Proxyd.AddControlHost(ctx, hs.Domain)
		if err != nil {
			return "", fmt.Errorf("写入 proxyd control-hosts 失败: %w", err)
		}
		if !changed {
			return hs.Domain + " 已在 proxyd control-hosts 中", nil
		}
		return "已将 " + hs.Domain + " 加入 proxyd 的 Tailscale 兼容 control-hosts", nil
	})

	bus.Subscribe(events.TypeHeadscaleInstalled, "Tailscale · 常用控制服务器", func(ctx context.Context, ev events.Event) (string, error) {
		hs := ev.Payload.(events.HeadscaleInstalled)
		changed, err := s.Tailscale.AddLoginServer(hs.ServerURL)
		if err != nil {
			return "", err
		}
		_, _ = s.Tailscale.UpsertControlProfile(hs.Domain, hs.ServerURL, hs.HostID, hs.User)
		if !changed {
			return hs.ServerURL + " 已在列表中", nil
		}
		return "已将 " + hs.ServerURL + " 加入 Tailscale 常用控制服务器", nil
	})

	bus.Subscribe(events.TypeHeadscaleInstalled, "Tailscale · Headscale 机器与用户", func(ctx context.Context, ev events.Event) (string, error) {
		hs := ev.Payload.(events.HeadscaleInstalled)
		if hs.HostID != "" {
			if _, err := s.Tailscale.SetHeadscaleHost(connector.HostTarget(hs.HostID)); err != nil {
				return "", err
			}
		}
		if hs.User == "" {
			return "已记录 Headscale 所在机器（安装时未创建用户）", nil
		}
		changed, err := s.Tailscale.SetHeadscaleUser(hs.User)
		if err != nil {
			return "", err
		}
		if !changed {
			return "已设置过 Headscale 用户，保持不变", nil
		}
		return "已将 Tailscale 的 Headscale 用户设为 " + hs.User, nil
	})

	bus.Subscribe(events.TypeNodeDeployed, "proxyd · 手动节点", func(ctx context.Context, ev events.Event) (string, error) {
		n := ev.Payload.(events.NodeDeployed)
		if !s.Manager.Enabled(proxyd.ID) {
			return "proxyd 未启用，跳过（可在节点详情中复制分享链接手动导入）", nil
		}
		if err := s.Proxyd.AddManualNode(ctx, n.Name, n.ShareLink); err != nil {
			return "", fmt.Errorf("添加 proxyd 手动节点失败: %w", err)
		}
		return "已将节点 " + n.Name + " 加入 proxyd 手动节点", nil
	})
}

// ProxyResolver returns proxyd's mixed (SOCKS5) proxy address for SSH "via proxy" hosts.
func (s Set) ProxyResolver(ctx context.Context) (string, error) {
	if !s.Manager.Enabled(proxyd.ID) {
		return "", fmt.Errorf("proxyd 未启用：请在「外部工具」中配置 proxyd，或取消该机器的「经 proxyd 代理连接」")
	}
	return s.Proxyd.MixedProxyAddr(ctx)
}
