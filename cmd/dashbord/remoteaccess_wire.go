package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strings"

	"dashbord/internal/config"
	"dashbord/internal/features"
	"dashbord/internal/integrations/tailscale"
	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/modules/remoteaccess"
	"dashbord/modules/remoteaccess/domain"
)

type hostTailscaleCatalog struct {
	ts *tailscale.Integration
}

// Snapshot 用 ctx（context.Context）读取当前网络与已授权路由。返回快照或查询错误，未启用时返回离线视图。
func (c hostTailscaleCatalog) Snapshot(ctx context.Context) (*remoteaccess.NetworkSnapshot, error) {
	if c.ts == nil || !c.ts.Enabled() {
		return &remoteaccess.NetworkSnapshot{
			Enabled:      false,
			Connected:    false,
			BackendState: "Disabled",
			Where:        "本机",
		}, nil
	}
	st, err := c.ts.CurrentStatus(ctx)
	if err != nil {
		return nil, err
	}
	if st == nil {
		return &remoteaccess.NetworkSnapshot{
			Enabled:      false,
			Connected:    false,
			BackendState: "NoState",
			Where:        "本机",
		}, nil
	}
	ctrlURL := ""
	if st.Prefs != nil {
		ctrlURL = st.Prefs.ControlURL
	}
	netID := st.Tailnet
	if netID == "" {
		netID = st.MagicDNSSuffix
	}
	snap := &remoteaccess.NetworkSnapshot{
		Enabled:      true,
		Connected:    st.BackendState == "Running",
		BackendState: st.BackendState,
		Where:        st.Where,
		Remote:       st.Remote,
		ExecHostID:   st.TargetHostID,
		ControlURL:   ctrlURL,
		NetworkID:    netID,
		AccountScope: st.LoginName,
		SourceUser:   st.CurrentUser,
		SelfIPs:      st.IPs,
	}
	if st.Self != nil {
		snap.SourceNodeName = st.Self.HostName
	}
	routeSet := map[string]bool{}
	acceptRoutes := st.Prefs == nil || st.Prefs.RouteAll
	addRoutes := func(list []string) {
		for _, r := range list {
			r = strings.TrimSpace(r)
			// 过滤出口节点默认路由（0.0.0.0/0、::/0），防止把手动子网授权放宽为任意公网/私网地址。
			if r == "" || r == "0.0.0.0/0" || r == "::/0" {
				continue
			}
			if !routeSet[r] {
				routeSet[r] = true
				snap.AuthorizedRoutes = append(snap.AuthorizedRoutes, r)
			}
		}
	}
	seenIPs := map[string]bool{}
	seenHosts := map[string]bool{}
	for _, ip := range st.IPs {
		seenIPs[strings.TrimSpace(ip)] = true
	}
	for _, p := range st.Peers {
		if p.Online && acceptRoutes {
			addRoutes(p.Routes)
		}
		for _, ip := range p.IPs {
			seenIPs[strings.TrimSpace(ip)] = true
		}
		if hn := strings.ToLower(strings.TrimSpace(p.HostName)); hn != "" {
			seenHosts[hn] = true
		}
		snap.Peers = append(snap.Peers, remoteaccess.NetworkPeer{
			NodeID:            p.ID,
			HostName:          p.HostName,
			DNSName:           p.DNSName,
			OS:                p.OS,
			IPs:               p.IPs,
			Routes:            p.Routes,
			Tags:              p.Tags,
			Online:            p.Online,
			Active:            p.Active,
			Direct:            p.Direct,
			Relay:             p.Relay,
			LastSeen:          p.LastSeen,
			CandidateHostID:   p.DeployHostID,
			CandidateHostName: p.DeployHostName,
		})
	}
	// 如当前激活控制面为已配置的 Headscale，补充同一控制面下的注册节点（去重，不混入其他控制面）。
	if ctrlURL != "" {
		for _, n := range c.ts.CurrentHeadscaleNodes(ctx, ctrlURL) {
			dup := false
			for _, ip := range n.IPAddresses {
				if seenIPs[strings.TrimSpace(ip)] {
					dup = true
					break
				}
			}
			name := strings.TrimSpace(n.GivenName)
			if name == "" {
				name = strings.TrimSpace(n.Name)
			}
			if dup || (name != "" && seenHosts[strings.ToLower(name)]) {
				continue
			}
			routes := append([]string(nil), n.ApprovedRoutes...)
			if n.Online && acceptRoutes {
				addRoutes(n.ApprovedRoutes)
			}
			tags := append([]string(nil), n.ValidTags...)
			if len(tags) == 0 {
				tags = append(tags, n.ForcedTags...)
			}
			snap.Peers = append(snap.Peers, remoteaccess.NetworkPeer{
				NodeID:   "hs:" + strings.TrimSpace(n.ID),
				HostName: name,
				IPs:      n.IPAddresses,
				Routes:   routes,
				Tags:     tags,
				Online:   n.Online,
			})
		}
	}
	return snap, nil
}

type hostCredentialResolver struct {
	st *store.Store
}

// GetSSHKey 按 id（字符串）读取仅供拨号的密钥，返回密钥材料或宿主查询错误。
func (r hostCredentialResolver) GetSSHKey(id string) (*remoteaccess.ManagedSSHKey, error) {
	k, err := r.st.GetSSHKey(id)
	if err != nil {
		return nil, err
	}
	return &remoteaccess.ManagedSSHKey{
		ID:         k.ID,
		Name:       k.Name,
		PrivateKey: k.PrivateKey,
		Passphrase: k.Passphrase,
	}, nil
}

// SSHKeyExists 检查 id（字符串）对应密钥是否可用，查询失败返回 false。
func (r hostCredentialResolver) SSHKeyExists(id string) bool {
	_, err := r.st.GetSSHKey(id)
	return err == nil
}

type hostAuthState struct {
	st   *store.Store
	cfg  *config.Config
	caps *features.Capabilities
}

// AuthGeneration 无参数，返回面板会话代次摘要，无口令时返回 open，不暴露令牌。
func (a hostAuthState) AuthGeneration() string {
	tok := a.st.PanelSessionToken(strings.TrimSpace(os.Getenv("DASHBORD_TOKEN")))
	if tok == "" {
		return "open"
	}
	sum := sha256.Sum256([]byte("ra-auth-gen:" + tok))
	return hex.EncodeToString(sum[:12])
}

// IsServerProfile 无参数，返回是否需执行服务器中转检查，未配置时返回 false。
func (a hostAuthState) IsServerProfile() bool {
	return a.cfg != nil && a.cfg.IsServer()
}

// LocalInstallAllowed 无参数，返回宿主禁止本地安装时的错误，允许时返回 nil。
func (a hostAuthState) LocalInstallAllowed() error {
	if a.caps == nil {
		return nil
	}
	return a.caps.Check(features.CapLocalInstall)
}

// LocalServicesAllowed 无参数，返回宿主禁止服务管理时的错误，允许时返回 nil。
func (a hostAuthState) LocalServicesAllowed() error {
	if a.caps == nil {
		return nil
	}
	return a.caps.Check(features.CapLocalServices)
}

// buildSearchNetworkPeers 为 ⌘K 全局搜索提供当前可见节点及其远程访问别名，过滤无权访问的目标。
func buildSearchNetworkPeers(h *hostServices, raMod *remoteaccess.Module) func(ctx context.Context) []search.NetworkPeer {
	return func(ctx context.Context) []search.NetworkPeer {
		if h.tailscaleInteg == nil || !h.tailscaleInteg.Enabled() {
			return nil
		}
		st, err := h.tailscaleInteg.CurrentStatus(ctx)
		if err != nil || st == nil {
			return nil
		}
		aliasByKey := map[string]string{}
		pol := domain.DefaultAccessPolicy()
		if raMod != nil && (raMod.Enabled == nil || raMod.Enabled()) && raMod.Store() != nil {
			if devs, err := raMod.Store().ListDevices(); err == nil {
				for _, d := range devs {
					if d.Alias != "" {
						aliasByKey[d.Identity.TargetKey] = d.Alias
					}
				}
			}
			if loaded, err := raMod.Store().GetPolicy(); err == nil {
				pol = loaded
			}
		}
		isServer := h.cfg != nil && h.cfg.IsServer()
		granted := map[string]bool{}
		if isServer && pol.RelayEnabled {
			for _, g := range pol.RelayGrants {
				if len(g.Protocols) > 0 {
					granted[g.TargetKey] = true
				}
			}
		}

		out := make([]search.NetworkPeer, 0, len(st.Peers))
		for _, p := range st.Peers {
			// 服务器模式未授权中转时过滤掉无权访问的节点。
			if isServer && (!pol.RelayEnabled || !granted[p.ID]) {
				continue
			}
			ip := ""
			for _, addr := range p.IPs {
				if !strings.Contains(addr, ":") {
					ip = addr
					break
				}
			}
			if ip == "" && len(p.IPs) > 0 {
				ip = p.IPs[0]
			}
			name := p.HostName
			if alias := aliasByKey[p.ID]; alias != "" {
				name = alias + " (" + p.HostName + ")"
			}
			out = append(out, search.NetworkPeer{
				ID:       p.ID,
				HostName: name,
				DNSName:  p.DNSName,
				IP:       ip,
				Online:   p.Online,
				Tags:     p.Tags,
			})
		}
		return out
	}
}
