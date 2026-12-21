package caddy_test

import (
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/caddy"
	"github.com/tp-life/dashbord/modules/hostkit/model"
)

func TestRenderSnippetSPAAndProxy(t *testing.T) {
	d := &model.Deployment{
		ProjectSlug: "web-admin",
		RemoteDir:   "/opt/dashbord/apps/web-admin",
		CaddyConfig: model.CaddyConfig{
			Mode:        "port",
			ListenAddr:  ":8090",
			ServeStatic: true,
			SPAFallback: true,
			Upstreams: []model.CaddyUpstream{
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
	d := &model.Deployment{
		ProjectSlug: "coinoption",
		CaddyConfig: model.CaddyConfig{
			Mode:            "domain_custom_https",
			ListenAddr:      "coin.tping.life:8443",
			MaxBodySize:     "50MB",
			EnableCORS:      true,
			EnableAccessLog: true,
			BasicAuthUser:   "admin",
			BasicAuthPass:   "$2a$14$dummyhashvalue1234567890",
			CustomHeaders:   []model.CaddyHeader{{Key: "X-Frame-Options", Value: "SAMEORIGIN"}},
			Upstreams:       []model.CaddyUpstream{{Path: "/", Target: "127.0.0.1:8080", WebSocket: true}},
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
	// Regression check: never override upstream Host to {upstream_hostport} or inject X-Real-IP.
	for _, forbidden := range []string{"upstream_hostport", "header_up Host", "X-Real-IP"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("expected rendered snippet NOT to contain %q, got:\n%s", forbidden, got)
		}
	}
}

func TestRenderSnippetStaticDefaultsAndSubpath(t *testing.T) {
	// 1. Static process_mode with empty CaddyConfig still generates full static hosting block
	zeroStatic := &model.Deployment{
		ProjectSlug: "portal",
		ProcessMode: "static",
		RemoteDir:   "/opt/dashbord/apps/portal",
	}
	gotZero := caddy.RenderSnippet(zeroStatic)
	for _, want := range []string{
		"http://:8080 {",
		"root * /opt/dashbord/apps/portal/current",
		"try_files {path} /index.html",
		"file_server",
	} {
		if !strings.Contains(gotZero, want) {
			t.Fatalf("expected zero-config static snippet to contain %q, got:\n%s", want, gotZero)
		}
	}

	// 2. Custom StaticRoot + URL StaticPrefix mount
	subpathStatic := &model.Deployment{
		ProjectSlug: "admin-web",
		ProcessMode: "static",
		RemoteDir:   "/opt/dashbord/apps/admin-web",
		CaddyConfig: model.CaddyConfig{
			Mode:         "domain",
			ListenAddr:   "portal.example.com",
			ServeStatic:  true,
			StaticRoot:   "/var/www/admin-web",
			StaticSub:    "dist",
			StaticPrefix: "/admin/",
			SPAFallback:  true,
		},
	}
	gotSub := caddy.RenderSnippet(subpathStatic)
	for _, want := range []string{
		"portal.example.com {",
		"redir /admin /admin/ 308",
		"handle_path /admin/* {",
		"root * /var/www/admin-web/dist",
		"try_files {path} /index.html",
		"file_server",
	} {
		if !strings.Contains(gotSub, want) {
			t.Fatalf("expected subpath static snippet to contain %q, got:\n%s", want, gotSub)
		}
	}
}

func TestRenderSnippetDomainHTTP(t *testing.T) {
	d := &model.Deployment{
		ProjectSlug: "coinoption",
		CaddyConfig: model.CaddyConfig{
			Mode:       "domain_http",
			ListenAddr: "coin.tping.life",
			Upstreams:  []model.CaddyUpstream{{Path: "/", Target: "127.0.0.1:8080"}},
		},
	}
	got := caddy.RenderSnippet(d)
	if !strings.Contains(got, "http://coin.tping.life {") {
		t.Fatalf("expected http://coin.tping.life, got:\n%s", got)
	}
}

func TestDiagnoseReloadError(t *testing.T) {
	// Exact failure shape from a busy 127.0.0.1:2019 admin endpoint alongside ss showing *:443.
	// Must report the 2019 admin port conflict and NOT misdiagnose it as a 443 conflict.
	diag2019 := `=== Caddy 最近错误日志 ===
Dec 10 12:47:41 VM-0-14-ubuntu caddy[2262787]: Error: loading initial config: loading new config: starting caddy administration endpoint: listen tcp 127.0.0.1:2019: bind: address already in use
=== 80 / 443 端口当前占用 ===
LISTEN   0 4096 *:80  *:* users:(("caddy",pid=3217142,fd=21))
LISTEN   0 4096 *:443 *:* users:(("caddy",pid=3217142,fd=20))`
	hint := caddy.DiagnoseReloadError("Job for caddy.service failed", diag2019)
	if !strings.Contains(hint, "127.0.0.1:2019") {
		t.Fatalf("expected 2019 hint, got %q", hint)
	}
	if strings.Contains(hint, "443 端口已被其他进程占用") {
		t.Fatalf("must not misdiagnose 2019 error as 443 conflict: %q", hint)
	}

	diag443 := `=== Caddy 最近错误日志 ===
Error: loading new config: http app module: start: listening on :443: listen tcp :443: bind: address already in use
=== 80 / 443 / 2019 端口当前占用 ===
LISTEN 0 4096 *:443 *:* users:(("nginx",pid=123,fd=6))`
	if got := caddy.DiagnoseReloadError("", diag443); !strings.Contains(got, "443 端口已被其他进程占用") {
		t.Fatalf("expected 443 hint, got %q", got)
	}

	diag80 := `=== Caddy 最近错误日志 ===
Error: listening on :80: listen tcp :80: bind: address already in use
=== 80 / 443 / 2019 端口当前占用 ===
LISTEN 0 4096 *:80 *:* users:(("nginx",pid=123,fd=5))`
	if got := caddy.DiagnoseReloadError("", diag80); !strings.Contains(got, "80 端口已被其他进程占用") {
		t.Fatalf("expected 80 hint, got %q", got)
	}

	if got := caddy.DiagnoseReloadError("Error: sending configuration to instance: Post \"http://localhost:2019/load\": dial tcp 127.0.0.1:2019: connect: connection refused", ""); !strings.Contains(got, "admin off") {
		t.Fatalf("expected admin-off/connection-refused hint, got %q", got)
	}
}
