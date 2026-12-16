package frp

import (
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
)

const macFrpc = `serverAddr = "frp.example.com"
serverPort = 7001
auth.method = "token"
auth.token = "secret-token"
loginFailExit = true
log.to = "/opt/homebrew/var/log/frpc.log"
webServer.port = 7400
includes = ["./confd/*.toml"]
transport.protocol = "kcp"

[[proxies]]
name = "ssh"
type = "tcp"
localIP = "127.0.0.1"
localPort = 22
remotePort = 6000

[[proxies]]
name = "web"
type = "http"
localPort = 3000
subdomain = "blog"

[[proxies]]
name = "secure"
type = "tcp"
localPort = 5432
remotePort = 6432
transport.useEncryption = true

[[proxies]]
name = "grouped"
type = "tcp"
localPort = 5433
remotePort = 6433
loadBalancer.group = "db"

[[proxies]]
name = "files"
type = "tcp"
remotePort = 6100
[proxies.plugin]
type = "static_file"
localPath = "/Users/me/Public"

[[visitors]]
name = "p2p"
type = "xtcp"
serverName = "nas"
secretKey = "k"
bindPort = 9000
`

func TestParseClientConfigSplitsManagedAndKept(t *testing.T) {
	ic, err := ParseClientConfig("toml", macFrpc, "/opt/homebrew/etc/frp")
	if err != nil {
		t.Fatal(err)
	}
	if ic.ServerAddr != "frp.example.com" || ic.ServerPort != 7001 || ic.Token != "secret-token" || ic.User != "" {
		t.Fatalf("connection: %+v", ic)
	}
	if len(ic.Proxies) != 4 || ic.Proxies[0].Name != "ssh" || ic.Proxies[1].Subdomain != "blog" {
		t.Fatalf("managed: %+v", ic.Proxies)
	}
	if len(ic.Kept) != 2 { // grouped, visitor
		t.Fatalf("kept: %v", ic.Kept)
	}
	ic.Demote("web", "服务端未登记子域名根域")
	extra, err := ic.Extra()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"/opt/homebrew/etc/frp/confd/*.toml", "[proxies.loadBalancer]", "[[visitors]]", `protocol = "kcp"`, `subdomain = "blog"`} {
		if !strings.Contains(extra, want) {
			t.Errorf("extra lacks %q:\n%s", want, extra)
		}
	}
	for _, gone := range []string{"serverAddr", "secret-token", "loginFailExit", "frpc.log", "7400"} {
		if strings.Contains(extra, gone) {
			t.Errorf("extra keeps %q:\n%s", gone, extra)
		}
	}
	if err := ValidateClientExtra(extra, true); err != nil {
		t.Fatal(err)
	}

	// The generated config with the kept part must be valid TOML holding every proxy once.
	o := ClientOptions{ServerAddr: ic.ServerAddr, ServerPort: ic.ServerPort, Token: ic.Token, User: ic.User, Proxies: ic.Proxies, Extra: extra}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	m := map[string]any{}
	if _, err := toml.Decode(o.RenderConfig(), &m); err != nil {
		t.Fatalf("rendered config invalid: %v\n%s", err, o.RenderConfig())
	}
	names := map[string]bool{}
	for _, p := range tableList(m["proxies"]) {
		names[toStr(p["name"])] = true
	}
	if len(names) != 5 || !names["grouped"] || !names["ssh"] || !names["web"] || !names["secure"] || !names["files"] || len(tableList(m["visitors"])) != 1 {
		t.Fatalf("proxies: %v\n%s", names, o.RenderConfig())
	}
	if strAt(m, "transport", "protocol") != "kcp" || strAt(m, "auth", "token") != "secret-token" {
		t.Fatalf("settings lost:\n%s", o.RenderConfig())
	}
}

func TestParseClientConfigYAMLAndINI(t *testing.T) {
	ic, err := ParseClientConfig("yaml", "serverAddr: 1.2.3.4\nuser: mac\nproxies:\n  - name: ssh\n    type: tcp\n    localPort: 22\n    remotePort: 6022\n", "")
	if err != nil || ic.User != "mac" || len(ic.Proxies) != 1 || ic.ServerPort != 7000 {
		t.Fatalf("yaml: %+v %v", ic, err)
	}
	ini := "[common]\nserver_addr = 5.6.7.8\nserver_port = 7000\ntoken = tk\n[ssh]\ntype = tcp\nlocal_ip = 127.0.0.1\nlocal_port = 22\nremote_port = 6000\n[secret]\ntype = stcp\nsk = x\nlocal_port = 1\n"
	ic, err = ParseClientConfig("ini", ini, "")
	if err != nil || ic.Token != "tk" || len(ic.Proxies) != 1 || len(ic.Warnings) != 1 {
		t.Fatalf("ini: %+v %v", ic, err)
	}
	if _, err := ParseClientConfig("toml", `serverPort = 7000`, ""); err == nil {
		t.Fatal("missing serverAddr accepted")
	}

	// Numeric token in YAML and UTF-8 BOM in INI must not drop the token.
	icNum, err := ParseClientConfig("yaml", "serverAddr: 1.2.3.4\nauth:\n  token: 12345678\n", "")
	if err != nil || icNum.Token != "12345678" || !icNum.HasToken {
		t.Fatalf("yaml numeric token: %+v %v", icNum, err)
	}
	icBOM, err := ParseClientConfig("ini", "\uFEFF[common]\nserver_addr = 1.2.3.4\ntoken = bomtok\n", "")
	if err != nil || icBOM.Token != "bomtok" {
		t.Fatalf("ini BOM: %+v %v", icBOM, err)
	}
}

func TestValidateClientExtra(t *testing.T) {
	for _, bad := range []string{"serverAddr = \"x\"", "[webServer]\nport = 1", "not toml =", "auth.token = \"x\""} {
		if err := ValidateClientExtra(bad, true); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := ValidateClientExtra("auth.method = \"oidc\"", false); err != nil {
		t.Fatal(err)
	}
}
