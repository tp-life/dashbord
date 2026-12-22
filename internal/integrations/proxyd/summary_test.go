package proxyd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/connector"
	"github.com/tp-life/workbench/module"
)

func TestSummary(t *testing.T) {
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/overview" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"mode":"rule","system_proxy":true,"tun":{"enabled":true,"active":false},
			"nodes":[{"alive":true},{"alive":false}],
			"subscriptions":[{"name":"a","enabled":true,"state":"error"},{"name":"b","enabled":false,"state":"error"}],
			"version_check":{"state":"available","latest":"v2"}}`))
	}))
	defer up.Close()
	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": up.URL}, Secrets: map[string]string{"password": "s"}})

	s, err := p.Summary(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if s.State != module.ToneWarn || s.Headline != "规则模式 · 系统代理 · 可更新到 v2" {
		t.Fatalf("state=%s headline=%q", s.State, s.Headline)
	}
	if len(s.Alerts) != 2 || s.Alerts[0].ID != "proxyd.sub.a" || s.Alerts[1].ID != "proxyd.tun" {
		t.Fatalf("alerts = %+v", s.Alerts)
	}
	if s.Metrics[1].Value != "1/2" || s.Metrics[2].Value != "未生效" {
		t.Fatalf("metrics = %+v", s.Metrics)
	}
}

func TestStopRisk(t *testing.T) {
	body := ""
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if body == "" {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer up.Close()
	p := New()
	p.Configure(connector.Config{Enabled: true, Settings: map[string]string{"url": up.URL}})

	cases := []struct{ body, want string }{
		{`{"system_proxy":false,"tun":{"enabled":false,"active":false}}`, ""},
		{`{"system_proxy":true,"tun":{"enabled":false,"active":false}}`, "proxyd 开启了 系统代理，停止后本机网络可能中断"},
		{`{"system_proxy":true,"tun":{"enabled":true,"active":true}}`, "proxyd 开启了 TUN / 系统代理，停止后本机网络可能中断"},
		{"", ""}, // proxyd unreachable: no warning rather than a guess
	}
	for _, c := range cases {
		body = c.body
		if got := p.StopRisk(context.Background()); got != c.want {
			t.Fatalf("body %s: got %q want %q", c.body, got, c.want)
		}
	}
}
