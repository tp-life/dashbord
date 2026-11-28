package caddy_test

import (
	"strings"
	"testing"

	"dashbord/internal/caddy"
	"dashbord/internal/store"
)

func TestRenderSnippetSPAAndProxy(t *testing.T) {
	d := &store.Deployment{
		ProjectSlug: "web-admin",
		RemoteDir:   "/opt/dashbord/apps/web-admin",
		CaddyConfig: store.CaddyConfig{
			Mode:        "port",
			ListenAddr:  ":8090",
			ServeStatic: true,
			SPAFallback: true,
			Upstreams: []store.CaddyUpstream{
				{Path: "/api/*", Target: "127.0.0.1:8080", StripPrefix: true},
			},
		},
	}
	got := caddy.RenderSnippet(d)
	for _, want := range []string{
		"http://:8090 {",
		"handle_path /api/* {",
		"reverse_proxy 127.0.0.1:8080",
		"root * /opt/dashbord/apps/web-admin/current",
		"try_files {path} /index.html",
		"file_server",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected rendered snippet to contain %q, got:\n%s", want, got)
		}
	}
}

func TestRenderSnippetRichOptionsAndCustomHTTPSPort(t *testing.T) {
	d := &store.Deployment{
		ProjectSlug: "coinoption",
		CaddyConfig: store.CaddyConfig{
			Mode:            "domain_custom_https",
			ListenAddr:      "coin.tping.life:8443",
			MaxBodySize:     "50MB",
			EnableCORS:      true,
			EnableAccessLog: true,
			BasicAuthUser:   "admin",
			BasicAuthPass:   "$2a$14$dummyhashvalue1234567890",
			CustomHeaders:   []store.CaddyHeader{{Key: "X-Frame-Options", Value: "SAMEORIGIN"}},
			Upstreams:       []store.CaddyUpstream{{Path: "/", Target: "127.0.0.1:8080", WebSocket: true}},
			ExtraDirectives: "respond /ping 200",
		},
	}
	got := caddy.RenderSnippet(d)
	for _, want := range []string{
		"https://coin.tping.life:8443 {",
		"max_size 50MB",
		"/var/log/caddy/coinoption.access.log",
		"basic_auth /* {",
		"Access-Control-Allow-Origin *",
		"X-Frame-Options SAMEORIGIN",
		"flush_interval -1",
		"respond /ping 200",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("expected rendered snippet to contain %q, got:\n%s", want, got)
		}
	}
}

func TestRenderSnippetDomainHTTP(t *testing.T) {
	d := &store.Deployment{
		ProjectSlug: "coinoption",
		CaddyConfig: store.CaddyConfig{
			Mode:       "domain_http",
			ListenAddr: "coin.tping.life",
			Upstreams:  []store.CaddyUpstream{{Path: "/", Target: "127.0.0.1:8080"}},
		},
	}
	got := caddy.RenderSnippet(d)
	if !strings.Contains(got, "http://coin.tping.life {") {
		t.Fatalf("expected http://coin.tping.life, got:\n%s", got)
	}
}
