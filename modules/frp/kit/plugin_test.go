package frp

import (
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"

	"dashbord/modules/frp/model"
)

// samplePlugins 无参数，返回覆盖不同插件的样例配置，无错误。
func samplePlugins() []Proxy {
	return []Proxy{
		{Name: "nas", Type: "http", LocalIP: "192.168.1.5", LocalPort: 5001, Subdomain: "nas", Plugin: PluginHTTP2HTTPS,
			HTTPUser: "me", HTTPPass: "pw", HealthCheckType: "tcp", HealthCheckInterval: 10, HealthCheckTimeout: 3, HealthCheckMaxFailed: 2},
		{Name: "v6", Type: "http", LocalIP: "::1", LocalPort: 5173, CustomDomains: []string{"dev.example.com"}, Locations: []string{"/", "/api"},
			HostHeaderRewrite: "localhost", RequestHeaders: map[string]string{"X-From-Where": "frp \"q\"", "X-A": "1"}},
		{Name: "files", Type: "tcp", RemotePort: 6100, Plugin: PluginStaticFile, PluginPath: "/srv/share/", PluginStripPrefix: "/static/",
			HTTPUser: "u", HTTPPass: "p", UseEncryption: true, UseCompression: true, BandwidthLimit: "2MB"},
		{Name: "share", Type: "http", Subdomain: "share", Plugin: PluginStaticFile, PluginPath: "/srv/share"},
		{Name: "socks", Type: "tcp", RemotePort: 6101, Plugin: PluginSocks5, HTTPUser: "u", HTTPPass: "long-password"},
		{Name: "hp", Type: "tcp", RemotePort: 6102, Plugin: PluginHTTPProxy, HTTPUser: "u", HTTPPass: "long-password"},
	}
}

// renderSample 使用 t（测试上下文）返回样例配置和渲染文本，校验失败时终止测试。
func renderSample(t *testing.T) (ClientOptions, string) {
	t.Helper()
	o := ClientOptions{ServerAddr: "frp.example.com", Token: "tok-12345678", Protocol: "wss", DNSServer: "223.5.5.5",
		StunServer: "stun.example.com:3478", ProxyURL: "socks5://u:secret-pw@127.0.0.1:1080"}
	for _, p := range samplePlugins() {
		if err := p.Normalize("frp.example.com", nil); err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		o.Proxies = append(o.Proxies, p)
	}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	return o, o.RenderConfig()
}

// TestPluginRoundTrips 接收 t（测试上下文），无返回值。存储、导入和渲染不一致时失败。
func TestPluginRoundTrips(t *testing.T) {
	o, cfg := renderSample(t)
	m := map[string]any{}
	if _, err := toml.Decode(cfg, &m); err != nil {
		t.Fatalf("invalid toml: %v\n%s", err, cfg)
	}
	if strAt(m, "transport", "proxyURL") != o.ProxyURL || strAt(m, "dnsServer") != "223.5.5.5" || strAt(m, "natHoleStunServer") != "stun.example.com:3478" {
		t.Fatalf("network settings:\n%s", cfg)
	}
	ic, err := ParseClientConfig("toml", cfg, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(ic.Kept) != 0 || len(ic.Proxies) != len(o.Proxies) {
		t.Fatalf("kept %v, managed %d", ic.Kept, len(ic.Proxies))
	}
	for i, want := range o.Proxies {
		if !reflect.DeepEqual(ic.Proxies[i], want) {
			t.Errorf("import of %s:\n got %+v\nwant %+v", want.Name, ic.Proxies[i], want)
		}
		var rec model.FrpProxy
		want.WriteRecord(&rec)
		if strings.Contains(rec.Options, "long-password") {
			t.Errorf("%s: password stored in plain options: %s", want.Name, rec.Options)
		}
		got, err := ProxyFromRecord(&rec)
		if err != nil {
			t.Fatal(err)
		}
		if err := got.Normalize("frp.example.com", nil); err != nil || !reflect.DeepEqual(got, want) {
			t.Errorf("record of %s: %v\n got %+v\nwant %+v", want.Name, err, got, want)
		}
	}
}

// TestPluginRejects 接收 t（测试上下文），无返回值。接受非法插件参数时失败。
func TestPluginRejects(t *testing.T) {
	for name, p := range map[string]Proxy{
		"open socks":       {Type: "tcp", RemotePort: 1, Plugin: PluginSocks5},
		"short password":   {Type: "tcp", RemotePort: 1, Plugin: PluginHTTPProxy, HTTPUser: "u", HTTPPass: "short"},
		"socks over http":  {Type: "http", Subdomain: "x", Plugin: PluginSocks5, HTTPUser: "u", HTTPPass: "long-password"},
		"whole disk":       {Type: "tcp", RemotePort: 1, Plugin: PluginStaticFile, PluginPath: "/srv/.."},
		"relative folder":  {Type: "tcp", RemotePort: 1, Plugin: PluginStaticFile, PluginPath: "share"},
		"user only":        {Type: "tcp", RemotePort: 1, Plugin: PluginStaticFile, PluginPath: "/srv/x", HTTPUser: "u"},
		"https over tcp":   {Type: "tcp", RemotePort: 1, LocalPort: 443, Plugin: PluginHTTP2HTTPS},
		"https no port":    {Type: "http", Subdomain: "x", Plugin: PluginHTTP2HTTPS},
		"unknown plugin":   {Type: "tcp", RemotePort: 1, LocalPort: 1, Plugin: "unix_domain_socket"},
		"bad header":       {Type: "http", Subdomain: "x", LocalPort: 1, RequestHeaders: map[string]string{"a b": "x"}},
		"header injection": {Type: "http", Subdomain: "x", LocalPort: 1, RequestHeaders: map[string]string{"a": "x\r\ny: z"}},
	} {
		p.Name = "x"
		if err := p.Normalize("frp.example.com", nil); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
}

// TestClientNetworkSettings 接收 t（测试上下文），无返回值。配置校验或凭据遮盖不符合预期时失败。
func TestClientNetworkSettings(t *testing.T) {
	for name, o := range map[string]ClientOptions{
		"proxy over udp": {Protocol: "quic", ProxyURL: "http://127.0.0.1:8080"},
		"proxy scheme":   {ProxyURL: "ftp://127.0.0.1:21"},
		"proxy port":     {ProxyURL: "http://:hunter2pass@proxy"},
		"dns name":       {DNSServer: "dns.example.com"},
		"stun port":      {StunServer: "stun.example.com"},
	} {
		o.ServerAddr = "1.2.3.4"
		err := o.Normalize()
		if err == nil {
			t.Errorf("%s accepted", name)
		} else if strings.Contains(err.Error(), "hunter2pass") {
			t.Errorf("%s: password in error: %v", name, err)
		}
	}
	if got := MaskProxyURL("http://me:pw@host:1"); got != "http://me:******@host:1" {
		t.Errorf("mask: %s", got)
	}
	if got := MaskProxyURL("http://host:1"); got != "http://host:1" {
		t.Errorf("mask without password: %s", got)
	}
	o := ClientOptions{DNSServer: "1.1.1.1"}
	if err := ValidateClientExtraForOptions(`dnsServer = "8.8.8.8"`, &o); err == nil {
		t.Error("dnsServer set twice accepted")
	}
	if err := ValidateClientExtraForOptions(`natHoleStunServer = "a:1"`, &o); err != nil {
		t.Errorf("unrelated key refused: %v", err)
	}
	o = ClientOptions{ProxyURL: "http://h:1"}
	if err := ValidateClientExtraForOptions(`transport.protocol = "tcp"`, &o); err == nil {
		t.Error("transport set twice accepted")
	}
}

// TestVerifyWithRealFrpc 接收 t（测试上下文），无返回值。未指定本机程序则跳过，渲染结果不合法时失败。
func TestVerifyWithRealFrpc(t *testing.T) {
	bin := os.Getenv("FRPC_BIN")
	if bin == "" {
		t.Skip("FRPC_BIN not set")
	}
	_, cfg := renderSample(t)
	f := filepath.Join(t.TempDir(), "frpc.toml")
	if err := os.WriteFile(f, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bin, "verify", "-c", f).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s\n%s", err, out, cfg)
	}
}
