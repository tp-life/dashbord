package tailscale

import (
	"testing"

	hostmodel "github.com/tp-life/dashbord/modules/hostkit/model"
)

func TestLinkHosts(t *testing.T) {
	hosts := []hostmodel.Host{
		{ID: "h1", Name: "by-ip", Host: "100.64.0.1"},
		{ID: "h2", Name: "by-dns", Host: "Web2.tail.ts.net."},
		{ID: "h3", Name: "by-short", Host: "db"},
		{ID: "h4", Name: "by-probe", Host: "203.0.113.9", TailscaleIPs: []string{"100.64.0.4", "fd7a::4"}},
	}
	self := &Peer{IPs: []string{"100.64.0.1"}}
	peers := []Peer{
		{IPs: []string{"100.64.0.2"}, DNSName: "web2.tail.ts.net."},
		{IPs: []string{"100.64.0.3"}, DNSName: "db.tail.ts.net."},
		{IPs: []string{"100.64.0.4"}, DNSName: "edge.tail.ts.net."},
		{IPs: []string{"100.64.0.5"}, DNSName: "other.tail.ts.net."},
	}
	linkHosts(hosts, self, peers)
	if self.DeployHostID != "h1" {
		t.Fatalf("self linked to %q", self.DeployHostID)
	}
	want := []string{"h2", "h3", "h4", ""}
	for i, w := range want {
		if peers[i].DeployHostID != w {
			t.Errorf("peer %d linked to %q, want %q", i, peers[i].DeployHostID, w)
		}
	}
}

func TestParsePreauthKey(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{`{"id":"1","key":"0123456789abcdef0123456789abcdef","reusable":false}`, "0123456789abcdef0123456789abcdef"},
		{"2025-01-01T00:00:00Z WRN noise\n{\"key\":\"hskey-auth-AbCdEf0123456789\"}", "hskey-auth-AbCdEf0123456789"},
		{"some log\n0123456789abcdef0123456789abcdef\n", "0123456789abcdef0123456789abcdef"},
	} {
		got, err := parsePreauthKey([]byte(tc.in))
		if err != nil || got != tc.want {
			t.Errorf("parsePreauthKey(%q) = %q, %v", tc.in, got, err)
		}
	}
	if _, err := parsePreauthKey([]byte("Error: user not found")); err == nil {
		t.Error("expected error for non-key output")
	}
}
