package tailscale

// Linking tailnet nodes to the deploy module's managed hosts, so a node row can open the host's
// terminal / upload / deploy actions and an unmanaged node can be added as a host in one step.

import (
	"strings"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
)

// linkHosts fills DeployHostID/DeployHostName on the peers (and self) that are managed hosts. A host
// matches a node when its SSH address is one of the node's Tailscale IPs or MagicDNS names, or when
// its last probe reported one of the node's Tailscale IPs (host managed via public IP or a jump).
func linkHosts(hosts []hostmodel.Host, self *Peer, peers []Peer) {
	if len(hosts) == 0 {
		return
	}
	byAddr := map[string]*hostmodel.Host{}
	byIP := map[string]*hostmodel.Host{}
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

func matchHost(p *Peer, byAddr, byIP map[string]*hostmodel.Host) *hostmodel.Host {
	for _, ip := range p.IPs {
		if h := byAddr[ip]; h != nil {
			return h
		}
	}
	if dns := normAddr(p.DNSName); dns != "" {
		if h := byAddr[dns]; h != nil {
			return h
		}
		// MagicDNS short name ("web1" for "web1.tailnet.ts.net").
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

func normAddr(s string) string {
	return strings.TrimSuffix(strings.ToLower(strings.TrimSpace(s)), ".")
}
