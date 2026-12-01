package frp

import (
	"sort"
	"strings"

	"dashbord/internal/store"
)

// ClientFromRecords builds the full frpc configuration of a stored client: connection details
// from its server, and every enabled tunnel.
func ClientFromRecords(srv *store.FrpServer, c *store.FrpClient, proxies []*store.FrpProxy) ClientOptions {
	o := ClientOptions{
		ServerAddr: srv.Addr,
		ServerPort: srv.BindPort,
		Token:      srv.Token,
		User:       c.Name,
		AdminPort:  c.AdminPort,
		AdminUser:  c.AdminUser,
		AdminPass:  c.AdminPass,
		Extra:      c.Extra,
	}
	for _, p := range proxies {
		if !p.Enabled {
			continue
		}
		o.Proxies = append(o.Proxies, Proxy{
			Name: p.Name, Type: p.Type, LocalIP: p.LocalIP, LocalPort: p.LocalPort,
			RemotePort: p.RemotePort, Subdomain: p.Subdomain,
		})
	}
	return o
}

// ServerSubdomains lists the distinct, sorted subdomains of the enabled HTTP tunnels of a server.
func ServerSubdomains(proxies []*store.FrpProxy) []string {
	seen := map[string]bool{}
	var out []string
	for _, p := range proxies {
		if p.Enabled && p.Type == TypeHTTP && p.Subdomain != "" && !seen[p.Subdomain] {
			seen[p.Subdomain] = true
			out = append(out, p.Subdomain)
		}
	}
	sort.Strings(out)
	return out
}

// ParseVersionMarker extracts the installed version printed by the install scripts.
func ParseVersionMarker(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "__FRP_VERSION__="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
