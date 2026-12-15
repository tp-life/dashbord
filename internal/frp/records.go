package frp

import (
	"encoding/json"
	"sort"
	"strings"

	"dashbord/internal/store"
)

// ClientFromRecords builds the full frpc configuration of a stored client: connection details
// from its server, and every enabled tunnel.
// TargetLookup resolves the stcp / xtcp tunnel a visitor opens and the frp user (client name) of
// the client that provides it; ok is false when it no longer exists or is disabled.
type TargetLookup func(targetID string) (target *store.FrpProxy, ownerUser string, ok bool)

// StoreLookup resolves visitor targets from the database.
func StoreLookup(st *store.Store) TargetLookup {
	return func(id string) (*store.FrpProxy, string, bool) {
		t, err := st.GetFrpProxy(id)
		if err != nil || !t.Enabled || (t.Type != TypeSTCP && t.Type != TypeXTCP && t.Type != TypeSUDP) {
			return nil, "", false
		}
		c, err := st.GetFrpClient(t.ClientID)
		if err != nil {
			return nil, "", false
		}
		return t, c.Name, true
	}
}

func ClientFromRecords(srv *store.FrpServer, c *store.FrpClient, proxies []*store.FrpProxy, lookup TargetLookup) ClientOptions {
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
	o.ApplySettings(ParseClientSavedSettings(c.Options))
	for _, p := range proxies {
		if !p.Enabled {
			continue
		}
		if p.Type == TypeVisitor {
			if lookup == nil {
				continue
			}
			t, owner, ok := lookup(p.TargetID)
			if !ok {
				continue
			}
			o.Visitors = append(o.Visitors, Visitor{
				Name: p.Name, Type: t.Type, ServerUser: owner, ServerName: t.Name,
				SecretKey: t.SecretKey, BindAddr: p.LocalIP, BindPort: p.BindPort,
				FallbackTo: strings.TrimSpace(p.FallbackTo),
			})
			continue
		}
		var ex ProxyExtraOptions
		if strings.TrimSpace(p.Options) != "" {
			_ = json.Unmarshal([]byte(p.Options), &ex)
		}
		o.Proxies = append(o.Proxies, Proxy{
			Name: p.Name, Type: p.Type, LocalIP: p.LocalIP, LocalPort: p.LocalPort,
			RemotePort: p.RemotePort, Subdomain: p.Subdomain, SecretKey: p.SecretKey,
			CustomDomains: ex.CustomDomains, Locations: ex.Locations, HTTPUser: ex.HTTPUser,
			HTTPPass: p.HTTPPass, HostHeaderRewrite: ex.HostHeaderRewrite,
			UseEncryption: ex.UseEncryption, UseCompression: ex.UseCompression,
			BandwidthLimit: ex.BandwidthLimit, ProxyProtocolVersion: ex.ProxyProtocolVersion,
			HealthCheckType: ex.HealthCheckType, HealthCheckURL: ex.HealthCheckURL,
			HealthCheckTimeout: ex.HealthCheckTimeout, HealthCheckInterval: ex.HealthCheckInterval,
			HealthCheckMaxFailed: ex.HealthCheckMaxFailed,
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
