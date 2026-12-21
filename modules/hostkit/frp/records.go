package frp

import (
	"encoding/json"
	"sort"
	"strings"

	"github.com/tp-life/dashbord/modules/hostkit/model"
)

// ClientFromRecords builds the full frpc configuration of a stored client: connection details
// from its server, and every enabled tunnel.
// TargetLookup resolves the stcp / xtcp tunnel a visitor opens and the frp user (client name) of
// the client that provides it; ok is false when it no longer exists or is disabled.
type TargetLookup func(targetID string) (target *model.FrpProxy, ownerUser string, ok bool)

// RecordSource is the frp record store StoreLookup reads (the frp module's store, or the flagship store).
type RecordSource interface {
	GetFrpProxy(id string) (*model.FrpProxy, error)
	GetFrpClient(id string) (*model.FrpClient, error)
}

// StoreLookup resolves visitor targets from the database.
func StoreLookup(st RecordSource) TargetLookup {
	return func(id string) (*model.FrpProxy, string, bool) {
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

func ClientFromRecords(srv *model.FrpServer, c *model.FrpClient, proxies []*model.FrpProxy, lookup TargetLookup) ClientOptions {
	o := ClientOptions{
		ServerAddr: srv.Addr,
		ServerPort: srv.BindPort,
		Token:      srv.Token,
		User:       c.Name,
		AdminPort:  c.AdminPort,
		AdminUser:  c.AdminUser,
		AdminPass:  c.AdminPass,
		ProxyURL:   c.ProxyURL,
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
		kp, _ := ProxyFromRecord(p)
		o.Proxies = append(o.Proxies, kp)
	}
	return o
}

// ProxyFromRecord converts a stored tunnel (not a visitor) into its frpc form.
func ProxyFromRecord(p *model.FrpProxy) (Proxy, error) {
	var ex ProxyExtraOptions
	var err error
	if strings.TrimSpace(p.Options) != "" {
		err = json.Unmarshal([]byte(p.Options), &ex)
	}
	return Proxy{
		Name: p.Name, Type: p.Type, LocalIP: p.LocalIP, LocalPort: p.LocalPort,
		RemotePort: p.RemotePort, Subdomain: p.Subdomain, SecretKey: p.SecretKey,
		CustomDomains: ex.CustomDomains, Locations: ex.Locations, HTTPUser: ex.HTTPUser,
		HTTPPass: p.HTTPPass, HostHeaderRewrite: ex.HostHeaderRewrite, RequestHeaders: ex.RequestHeaders,
		Plugin: ex.Plugin, PluginPath: ex.PluginPath, PluginStripPrefix: ex.PluginStripPrefix,
		UseEncryption: ex.UseEncryption, UseCompression: ex.UseCompression,
		BandwidthLimit: ex.BandwidthLimit, ProxyProtocolVersion: ex.ProxyProtocolVersion,
		HealthCheckType: ex.HealthCheckType, HealthCheckURL: ex.HealthCheckURL,
		HealthCheckTimeout: ex.HealthCheckTimeout, HealthCheckInterval: ex.HealthCheckInterval,
		HealthCheckMaxFailed: ex.HealthCheckMaxFailed,
	}, err
}

// WriteRecord copies p into a stored tunnel; the password goes to its encrypted field.
func (p *Proxy) WriteRecord(r *model.FrpProxy) {
	r.Name, r.Type, r.LocalIP, r.LocalPort = p.Name, p.Type, p.LocalIP, p.LocalPort
	r.RemotePort, r.Subdomain, r.SecretKey, r.HTTPPass = p.RemotePort, p.Subdomain, p.SecretKey, p.HTTPPass
	r.Options = ""
	b, err := json.Marshal(ProxyExtraOptions{
		CustomDomains: p.CustomDomains, Locations: p.Locations, HTTPUser: p.HTTPUser,
		HostHeaderRewrite: p.HostHeaderRewrite, RequestHeaders: p.RequestHeaders,
		Plugin: p.Plugin, PluginPath: p.PluginPath, PluginStripPrefix: p.PluginStripPrefix,
		UseEncryption: p.UseEncryption, UseCompression: p.UseCompression,
		BandwidthLimit: p.BandwidthLimit, ProxyProtocolVersion: p.ProxyProtocolVersion,
		HealthCheckType: p.HealthCheckType, HealthCheckURL: p.HealthCheckURL,
		HealthCheckTimeout: p.HealthCheckTimeout, HealthCheckInterval: p.HealthCheckInterval,
		HealthCheckMaxFailed: p.HealthCheckMaxFailed,
	})
	if err == nil && string(b) != "{}" {
		r.Options = string(b)
	}
}

// ServerSubdomains lists the distinct, sorted subdomains of the enabled HTTP tunnels of a server.
func ServerSubdomains(proxies []*model.FrpProxy) []string {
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
