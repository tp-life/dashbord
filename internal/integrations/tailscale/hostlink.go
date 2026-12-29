package tailscale

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/workbench/broker"
)

// linkedHost 是节点匹配需要的本地投影，不保留主机凭据、路径或执行回调。
type linkedHost struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Host         string   `json:"host"`
	TailscaleIPs []string `json:"tailscale_ips"`
}

// linkedHosts 用 ctx（当前组网刷新上下文）按需读取主机投影，返回可匹配节点。
// 能力未注册、停用、拒绝或格式无效时跳过关联，不影响组网本身，也不缓存或重试失败结果。
func (t *Integration) linkedHosts(ctx context.Context) []linkedHost {
	if t.HostBroker == nil {
		return nil
	}
	raw, err := t.HostBroker.CallLocal(ctx, broker.BuiltinCaller("connectors"), "deploy.host_links.v1", nil)
	if err != nil {
		return nil
	}
	data, ok := raw.([]byte)
	var refs []linkedHost
	if !ok || json.Unmarshal(data, &refs) != nil {
		return nil
	}
	return refs
}

// linkHosts 以 hosts（只读主机投影）、self（可空本机节点）和 peers（节点列表）填充匹配标识，无返回值。未匹配时保持原值。
func linkHosts(hosts []linkedHost, self *Peer, peers []Peer) {
	if len(hosts) == 0 {
		return
	}
	byAddr := map[string]*linkedHost{}
	byIP := map[string]*linkedHost{}
	for i := range hosts {
		h := &hosts[i]
		if a := normAddr(h.Host); a != "" {
			if _, dup := byAddr[a]; !dup {
				byAddr[a] = h
			}
		}
		for _, ip := range h.TailscaleIPs {
			if _, dup := byIP[ip]; !dup {
				byIP[ip] = h
			}
		}
	}
	// 接收可空节点并填充关联，无返回值。未启用本机节点时跳过。
	link := func(p *Peer) {
		if p == nil {
			return
		}
		if h := matchHost(p, byAddr, byIP); h != nil {
			p.DeployHostID, p.DeployHostName = h.ID, h.Name
		}
	}
	link(self)
	for i := range peers {
		link(&peers[i])
	}
}

// matchHost 接收 p（节点）与 byAddr、byIP（地址索引），优先精确地址和域名，再用最近巡检结果匹配，未命中返回 nil。
func matchHost(p *Peer, byAddr, byIP map[string]*linkedHost) *linkedHost {
	for _, ip := range p.IPs {
		if h := byAddr[ip]; h != nil {
			return h
		}
	}
	if dns := normAddr(p.DNSName); dns != "" {
		if h := byAddr[dns]; h != nil {
			return h
		}
		// 兼容用户用短主机名登记的节点。
		if short, _, ok := strings.Cut(dns, "."); ok {
			if h := byAddr[short]; h != nil {
				return h
			}
		}
	}
	for _, ip := range p.IPs {
		if h := byIP[ip]; h != nil {
			return h
		}
	}
	return nil
}

// normAddr 接收 s（地址），返回忽略大小写和域名尾点的比较键，无错误。
func normAddr(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
}
