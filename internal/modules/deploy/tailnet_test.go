package deploy

import (
	"strings"
	"testing"
)

func TestTailnetJoinNormalize(t *testing.T) {
	ok := tailnetJoinRequest{LoginServer: " https://hs.example.com/ ", AuthKey: "0123456789abcdef0123", Hostname: "web-1"}
	if err := ok.normalize(); err != nil || ok.LoginServer != "https://hs.example.com" {
		t.Fatalf("normalize: %v %q", err, ok.LoginServer)
	}
	for _, in := range []tailnetJoinRequest{
		{LoginServer: "hs.example.com", AuthKey: "0123456789abcdef0123"},
		{LoginServer: "https://hs.example.com/$(id)", AuthKey: "0123456789abcdef0123"},
		{AuthKey: "short"},
		{AuthKey: "0123456789abcdef0123", Hostname: "bad name"},
		{GenerateKey: true},
	} {
		if err := in.normalize(); err == nil {
			t.Errorf("expected error for %+v", in)
		}
	}
}

func TestTailnetJoinScriptKeepsKeyOffCommandLine(t *testing.T) {
	in := tailnetJoinRequest{LoginServer: "https://hs.example.com", AuthKey: "0123456789abcdef0123", Hostname: "web-1", AcceptRoutes: true}
	sc := renderTailnetJoinScript(in, in.AuthKey)
	if strings.Contains(sc, in.AuthKey) {
		t.Fatal("raw key must not appear in the script")
	}
	for _, want := range []string{`--auth-key="file:$KF"`, "--login-server='https://hs.example.com'", "--hostname='web-1'", "--accept-routes", tsIPsLinePrefx} {
		if !strings.Contains(sc, want) {
			t.Errorf("script missing %q", want)
		}
	}
}
