package headscale

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalizeDefaultsAndValidation(t *testing.T) {
	o := Options{Domain: " HTTPS://Hs.Example.com. "}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	if o.Domain != "hs.example.com" || o.TLSMode != TLSCaddy || o.ListenPort != 8080 || o.Version != "latest" {
		t.Fatalf("unexpected defaults: %+v", o)
	}
	if o.ServerURL() != "https://hs.example.com" {
		t.Fatalf("server url = %s", o.ServerURL())
	}

	bad := []Options{
		{},
		{Domain: "hs.example.com; rm -rf /"},
		{Domain: "hs.example.com", BaseDomain: "example.com"},
		{Domain: "hs.example.com", BaseDomain: "hs.example.com"},
		{Domain: "hs.example.com", Version: "1.0; id"},
		{Domain: "hs.example.com", Nameservers: []string{"dns.google"}},
		{Domain: "hs.example.com", IPv4Prefix: "fd00::/8"},
		{Domain: "hs.example.com", InitialUser: "Bad User"},
		{Domain: "hs.example.com", TLSMode: "none", EmbeddedDERP: true},
		{Domain: "hs.example.com", ACMEEmail: `a"b@x.com`},
		{Domain: "hs.example.com", KeyExpiry: "1d"},
		{Domain: "hs.example.com", Version: "0.30.0"},
		{Domain: "hs.example.com", Version: "0.22.3"},
		{Domain: "hs.example.com", Version: "1.0.0"},
	}
	for i, b := range bad {
		if err := b.Normalize(); err == nil {
			t.Errorf("case %d: expected error for %+v", i, b)
		}
	}
}

func TestConfigAvoidsRemovedKeys(t *testing.T) {
	o := Options{Domain: "hs.example.com", Version: "v0.29.8"}
	if err := o.Normalize(); err != nil || o.Version != "0.29.8" {
		t.Fatalf("0.29.8 should be accepted: %v %s", err, o.Version)
	}
	cfg := o.RenderConfig()
	// Keys removed in 0.29 that make headscale refuse to start.
	for _, bad := range []string{"randomize_client_port", "ephemeral_node_inactivity_timeout"} {
		if strings.Contains(cfg, bad) {
			t.Errorf("config must not contain removed key %q", bad)
		}
	}
	if !strings.Contains(cfg, "node:\n  ephemeral:\n    inactivity_timeout: 30m") {
		t.Errorf("missing node.ephemeral.inactivity_timeout")
	}
}

func TestRenderConfigPerMode(t *testing.T) {
	o := Options{Domain: "hs.example.com", TLSMode: TLSBuiltin, MagicDNS: true, BaseDomain: "tailnet.example.com", ACMEEmail: "ops@example.com"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	cfg := o.RenderConfig()
	for _, want := range []string{
		`server_url: "https://hs.example.com"`,
		`listen_addr: "0.0.0.0:443"`,
		`tls_letsencrypt_hostname: "hs.example.com"`,
		`base_domain: "tailnet.example.com"`,
		`magic_dns: true`,
		`acme_email: "ops@example.com"`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config missing %q", want)
		}
	}

	o = Options{Domain: "hs.example.com", TLSMode: TLSNone, ListenPort: 8081, IPv6Prefix: ""}
	_ = o.Normalize()
	cfg = o.RenderConfig()
	if !strings.Contains(cfg, `server_url: "http://hs.example.com:8081"`) || !strings.Contains(cfg, `listen_addr: "0.0.0.0:8081"`) {
		t.Errorf("none-mode config wrong:\n%s", cfg)
	}
	if strings.Contains(cfg, "  v6:") {
		t.Errorf("v6 prefix should be omitted when empty")
	}
}

func TestInstallScriptIsValidBash(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	for _, mode := range []string{TLSCaddy, TLSBuiltin, TLSNone} {
		o := Options{Domain: "hs.example.com", TLSMode: mode, InitialUser: "admin", OpenFirewall: true, MagicDNS: true, EmbeddedDERP: mode != TLSNone, Overwrite: mode == TLSBuiltin}
		if err := o.Normalize(); err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(t.TempDir(), "install.sh")
		if err := os.WriteFile(p, []byte(o.RenderInstallScript()), 0o600); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
			t.Errorf("mode %s: bash -n failed: %v\n%s", mode, err, out)
		}
	}
}
