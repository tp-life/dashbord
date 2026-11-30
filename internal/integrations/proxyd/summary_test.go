package proxyd

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"dashbord/internal/connector"
	"dashbord/internal/module"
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
