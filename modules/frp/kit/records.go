package frp

import (
	"encoding/json"
	"sort"
	"strings"

	"dashbord/modules/frp/model"
)

// TargetLookup 用目标隧道标识解析可访问的隧道及所属用户，缺失或停用返回否。
type TargetLookup func(targetID string) (target *model.FrpProxy, ownerUser string, ok bool)

// RecordSource 是隧道解析所需的只读端口，数据库实现留在模块仓储。
type RecordSource interface {
	GetFrpProxy(id string) (*model.FrpProxy, error)
	GetFrpClient(id string) (*model.FrpClient, error)
}

// StoreLookup 接收 st（只读记录端口），返回访问端解析函数，无错误。
func StoreLookup(st RecordSource) TargetLookup {
	// 接收目标标识，返回隧道、用户和可用性。查询失败或类型不兼容时不生成访问端配置。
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

// ClientFromRecords 按 srv（服务端）、c（客户端）、proxies（隧道列表）和 lookup（访问端解析函数）生成客户端配置。失效引用和停用隧道跳过，无返回错误。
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

// ProxyFromRecord 接收 p（普通隧道记录），返回客户端隧道配置及可选参数解析错误。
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

// WriteRecord 接收 r（目标记录），原地写入隧道字段，无返回值。可选参数编码失败时留空，密码单独交给仓储加密。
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

// ServerSubdomains 接收 proxies（隧道列表），返回已启用的子域名，去重并排序，无错误。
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

// ParseVersionMarker 接收 out（安装命令输出），返回版本标记，没有标记时返回空串，无错误。
func ParseVersionMarker(out string) string {
	for _, line := range strings.Split(out, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "__FRP_VERSION__="); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
