package proxynode

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestNormalize(t *testing.T) {
	o := Options{}
	if err := o.Normalize(); err != nil || o.Port != 443 || o.SNI != "www.microsoft.com" || o.Fingerprint != "chrome" {
		t.Fatalf("defaults: %+v %v", o, err)
	}
	for _, bad := range []Options{{Port: 70000}, {SNI: "bad sni"}, {Fingerprint: "x"}, {Name: "a;b`"}} {
		if err := bad.Normalize(); err == nil {
			t.Fatalf("should reject %+v", bad)
		}
	}
}

func TestCredentialsConfigAndLink(t *testing.T) {
	c, err := NewCredentials()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{c.PrivateKey, c.PublicKey} {
		if b, err := base64.RawURLEncoding.DecodeString(k); err != nil || len(b) != 32 {
			t.Fatalf("bad x25519 key %q", k)
		}
	}
	o := Options{Name: "东京 VPS", Port: 8443}
	_ = o.Normalize()
	cfg, err := RenderConfig(o, c)
	if err != nil || !json.Valid([]byte(cfg)) || !strings.Contains(cfg, MarkerKey) || !strings.Contains(cfg, c.PrivateKey) {
		t.Fatalf("config: %v\n%s", err, cfg)
	}
	link := ShareLink(o, c, "203.0.113.7")
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "vless" || u.User.Username() != c.UUID || u.Host != "203.0.113.7:8443" || u.Fragment != "东京 VPS" {
		t.Fatalf("link = %s", link)
	}
	q := u.Query()
	if q.Get("pbk") != c.PublicKey || q.Get("security") != "reality" || q.Get("sid") != c.ShortID || strings.Contains(link, c.PrivateKey) {
		t.Fatalf("link query = %v", q)
	}
	if !strings.HasPrefix(ShareLink(o, c, "2001:db8::1"), "vless://"+c.UUID+"@[2001:db8::1]:8443") {
		t.Fatal("IPv6 host must be bracketed")
	}
}

func TestInstallScriptSyntax(t *testing.T) {
	c, _ := NewCredentials()
	o := Options{OpenFirewall: true}
	_ = o.Normalize()
	cfg, _ := RenderConfig(o, c)
	p := filepath.Join(t.TempDir(), "s.sh")
	if err := os.WriteFile(p, []byte(RenderInstallScript(o, cfg)), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("bash", "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v %s", err, out)
	}
}
