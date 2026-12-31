// 配置历史 HTTP 用例只用部署模块的内存投影，模拟同一标识下历史、草稿和默认值的并发变化。
package deploy

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
)

// configurationSource 为单线程测试提供可替换的内存历史及草稿，计数仅记录进入最终写操作的调用。
type configurationSource struct {
	controlSource
	project    records.Project
	history    records.ReleaseConfiguration
	writes     int
	duringRead func()
}

// GetProject 接收项目标识（string），返回当前默认配置的副本，固定项目夹具不产生查询错误。
func (s *configurationSource) GetProject(string) (*records.Project, error) {
	p := s.project
	return &p, nil
}

// ConfigurationVersions 接收实例标识（string）、分页偏移和数量（int），返回唯一一条可用索引，无错误。
func (s *configurationSource) ConfigurationVersions(string, int, int) ([]records.ConfigurationVersion, error) {
	return []records.ConfigurationVersion{{ID: s.history.ReleaseID, Action: "deploy", Available: true}}, nil
}

// ReadConfiguration 接收实例和版本标识（string），返回当前历史内容，无错误。允许在预览后模拟替换同一回执。
func (s *configurationSource) ReadConfiguration(string, string) (records.ReleaseConfiguration, error) {
	if run := s.duringRead; run != nil {
		s.duringRead = nil
		run()
	}
	return s.history, nil
}

// CopyConfigurationDraft 接收 d（deploymodel.Deployment，当前草稿）和历史快照（records.ReleaseConfiguration）。
// 返回推进时间的模拟写入结果，无错误。不改变夹具中的草稿，以便独立验证一次性确认能否阻止重放。
func (s *configurationSource) CopyConfigurationDraft(d deploymodel.Deployment, _ records.ReleaseConfiguration) (*deploymodel.Deployment, error) {
	s.writes++
	d.UpdatedAt = d.UpdatedAt.Add(time.Second)
	return &d, nil
}

// TestConfigurationCopyReview 接收 t（*testing.T，本机 HTTP 测试上下文），无返回值。
// 公开响应泄密、旧确认在原值恢复后生效、停用后复用或多个窗口重复覆盖时报告失败。
func TestConfigurationCopyReview(t *testing.T) {
	s := &configurationSource{project: records.Project{ID: "project"}}
	s.host = deploymodel.Host{ID: "host", Host: "example.invalid"}
	s.dep = deploymodel.Deployment{ID: "instance", ProjectID: s.project.ID, HostID: s.host.ID, RemoteDir: "/app", UpdatedAt: time.Now().UTC(),
		EnvVars: []deploymodel.EnvVar{{Key: "TOKEN", Value: "private-draft"}}}
	s.history = records.CaptureConfiguration("revision", &s.dep, &s.project)
	s.history.Overrides = []deploymodel.EnvVar{{Key: "TOKEN", Value: "private-old"}}
	server := &Server{Store: s}
	r := chi.NewRouter()
	server.Mount(r)
	const endpoint = "/deployments/instance/config-history"
	// 预览函数无参数，返回本轮确认号。缺少到期时间或回显历史正文时直接终止测试。
	preview := func() string {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, endpoint, nil))
		var view configurationView
		if w.Code != 200 || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "private-") || json.Unmarshal(w.Body.Bytes(), &view) != nil ||
			view.Deployment != s.dep.ID || view.SampledAt.IsZero() || !view.Copyable || view.Confirmation == "" || view.ExpiresAt == nil || !view.ExpiresAt.After(time.Now()) {
			t.Fatalf("配置历史响应缺少有效确认或泄露敏感内容，状态 %d", w.Code)
		}
		return view.Confirmation
	}
	// 提交函数接收 key（string，确认号）和 want（int，预期状态），无返回值。状态不符或回显密钥时失败。
	submit := func(key string, want int) {
		t.Helper()
		body, err := json.Marshal(map[string]any{"draft": s.dep.UpdatedAt, "revision": s.history.ReleaseID, "confirm": true, "confirmation": key})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, endpoint+"/copy", bytes.NewReader(body)))
		if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "private-") {
			t.Fatalf("配置复制应返回 %d，实际 %d 或响应泄密", want, w.Code)
		}
		if want == 200 {
			var result struct {
				Deployment string    `json:"deployment_id"`
				Revision   string    `json:"revision"`
				Draft      time.Time `json:"draft"`
				Updated    time.Time `json:"updated_at"`
			}
			if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Deployment != s.dep.ID || result.Revision != s.history.ReleaseID ||
				!result.Draft.Equal(s.dep.UpdatedAt) || !result.Updated.After(result.Draft) {
				t.Fatal("复制回执未绑定实例、历史及前后草稿版本")
			}
		}
	}
	submit("", 409)
	key := preview()
	s.history.Overrides[0].Value = "private-replaced"
	submit(key, 409)
	s.history.Overrides[0].Value = "private-old"
	submit(key, 409)
	key = preview()
	s.dep.EnvVars[0].Value = "private-new-draft"
	submit(key, 409)
	key = preview()
	s.project.DefaultEnvVars = []deploymodel.EnvVar{{Key: "TOKEN", Value: "private-default"}}
	submit(key, 409)
	key = preview()
	s.host.Host = "replacement.invalid"
	submit(key, 409)
	key = preview()
	server.Stop()
	// 停用期间开始的查询即使等到再次启用才签发，也不能获得跨代许可。
	stopped := server.copies.generation()
	server.Start()
	submit(key, 409)
	now := time.Now()
	if server.copies.issue(controlPermit{id: s.dep.ID, action: s.history.ReleaseID, expires: now.Add(time.Minute)}, stopped, now) != "" {
		t.Fatal("停用期间发起的查询在重新启动后取得了许可")
	}
	key = preview()
	// 无参、无返回值或错误。读取历史时模拟停用并重新启用，已领取的确认也不得写入。
	s.duringRead = func() {
		server.Stop()
		server.Start()
	}
	submit(key, 409)
	if s.writes != 0 {
		t.Fatal("未核实许可时已覆盖草稿")
	}
	first, other := preview(), preview()
	submit(first, 200)
	submit(first, 409)
	submit(other, 409)
	if s.writes != 1 {
		t.Fatal("多个窗口重复确认产生了多次写入")
	}
}
