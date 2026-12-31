// 人工控制用例只使用部署模块自己的投影和本机模拟名册。所有 HTTP 请求都应在连接目标前终止。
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
)

// controlSource 通过登记次数区分纯预览、首次确认和被拒绝的旧确认，禁止依赖宿主数据库。
type controlSource struct {
	permissionSource
	operations int
}

// BeginDeploymentOperation 无参数，返回空释放函数和空错误。测试按顺序发送请求，不需要跨连接事务或锁。
func (s *controlSource) BeginDeploymentOperation() (func(), error) {
	s.operations++
	// 无参释放函数不访问存储，无返回值或错误。
	return func() {}, nil
}

// TestInstanceControlScope 接收 t（测试上下文），无返回值。预览连接机器、泄露配置、复用旧票据或接受目标漂移时失败。
func TestInstanceControlScope(t *testing.T) {
	at := time.Date(2026, 12, 30, 11, 0, 0, 0, time.UTC)
	source := &controlSource{permissionSource: permissionSource{
		dep: deploymodel.Deployment{ID: "i", ProjectID: "p", HostID: "h", UpdatedAt: at, ProcessMode: "systemd", ServiceName: "dashbord-demo",
			EnvironmentName: "测试", EnvironmentRisk: "production", CurrentRelease: "v1", RuntimeStatus: "running", ExecStart: "private-command"},
		host: deploymodel.Host{ID: "h", Host: "demo.invalid", Password: "private-password"},
	}}
	server := &Server{Store: source}
	router := chi.NewRouter()
	server.Mount(router)
	// post 接收 suffix（测试子路径）、body（控制消息）及 want（期望响应码），返回本地响应，错误或泄密时终止当前用例。
	post := func(suffix string, body any, want int) *httptest.ResponseRecorder {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/deployments/i/control"+suffix, bytes.NewReader(raw)))
		if recorder.Code != want || recorder.Header().Get("Cache-Control") != "no-store" || strings.Contains(recorder.Body.String(), "private-") {
			t.Fatalf("控制响应未隔离，路径 %s，状态 %d", suffix, recorder.Code)
		}
		return recorder
	}
	post("", map[string]string{"action": "stop"}, 409)
	post("/preview", map[string]any{"action": "stop", "updated_at": at.Add(-time.Second)}, 409)
	post("/preview", map[string]any{"action": "reload", "updated_at": at}, 409)
	// preview 无参数，返回本机一次性确认号。风险必须取固定级别，不能根据名称推断。
	preview := func() string {
		t.Helper()
		response := post("/preview", map[string]any{"action": "stop", "updated_at": at}, 200)
		var view struct{ Confirmation, Risk, Release string }
		if json.Unmarshal(response.Body.Bytes(), &view) != nil || view.Confirmation == "" || view.Risk != "production" || view.Release != "v1" {
			t.Fatal("缺少环境、版本或确认号")
		}
		return view.Confirmation
	}
	key := preview()
	post("/confirm", map[string]string{"action": "restart", "confirmation": key}, 409)
	post("/confirm", map[string]string{"action": "stop", "confirmation": key}, 409)
	// 同一条确认带有两种动作时，在登记执行前拒绝，并撤销可识别的许可。
	key = preview()
	post("/confirm", map[string]string{"action": "stop", "ACTION": "restart", "confirmation": key}, 400)
	post("/confirm", map[string]string{"action": "stop", "confirmation": key}, 409)
	key = preview()
	server.Stop()
	server.Start()
	post("/confirm", map[string]string{"action": "stop", "confirmation": key}, 409)
	if source.operations != 0 {
		t.Fatal("未确认的预览或动作已经登记执行")
	}
	for _, field := range []string{"host", "environment", "status", "version", "command"} {
		original := source.permissionSource
		request := map[string]string{"action": "stop", "confirmation": preview()}
		// 保持更新时间相同，单独替换一个用户看到的事实或执行字段。
		switch field {
		case "host":
			source.host.Host = "different.invalid"
		case "environment":
			source.dep.EnvironmentName = "生产"
		case "status":
			source.dep.RuntimeStatus = "stopped"
		case "version":
			source.dep.CurrentRelease = "v2"
		case "command":
			source.dep.ExecStart = "different-command"
		}
		post("/confirm", request, 409)
		source.permissionSource = original
		before := source.operations
		post("/confirm", request, 409)
		if source.operations != before {
			t.Fatal("恢复配置后旧确认被重新领取", field)
		}
	}
}

// TestInstanceControlReviewLifetime 接收 t（测试上下文），无返回值。过期、跨窗口复用或操作期间的慢预览未被拒绝时失败。
func TestInstanceControlReviewLifetime(t *testing.T) {
	var book controlReviews
	now := time.Unix(100, 0)
	permit := controlPermit{id: "one", action: "start", expires: now.Add(time.Minute)}
	epoch := book.generation()
	expired := book.issue(permit, epoch, now)
	if _, release := book.take(expired, "one", "start", permit.expires); release != nil {
		t.Fatal("过期边界仍能领取")
	}
	first := book.issue(permit, epoch, now)
	other := book.issue(permit, epoch, now)
	_, done := book.take(first, "one", "start", now)
	if done == nil {
		t.Fatal("有效确认无法领取")
	}
	during := book.generation()
	if key := book.issue(permit, during, now); key != "" {
		t.Fatal("执行期间仍签发新许可")
	}
	done()
	if _, release := book.take(other, "one", "start", now); release != nil {
		t.Fatal("同实例另一窗口未失效")
	}
	if book.issue(permit, epoch, now) != "" || book.issue(permit, during, now) != "" {
		t.Fatal("迟到的预览覆盖新结果")
	}
	if book.issue(permit, book.generation(), now) == "" {
		t.Fatal("操作结束后不能重新预览")
	}
}

// TestControlRevocationDuringOperation 接收 t（*testing.T，测试上下文），无返回值。
// 不连接真实机器，按领取、停用、重启和释放的顺序检查旧操作不可继续，且同一实例不会被提前接管。
func TestControlRevocationDuringOperation(t *testing.T) {
	server := &Server{}
	server.Start()
	book := &server.controls
	now := time.Now()
	permit := controlPermit{id: "one", action: "restart", expires: now.Add(time.Minute)}
	key := book.issue(permit, book.generation(), now)
	_, finish := book.take(key, permit.id, permit.action, now)
	if finish == nil || !book.current(permit.id, key, permit.expires) {
		t.Fatal("无法领取本次操作")
	}
	other := permit
	other.id = "two"
	second := book.issue(other, book.generation(), now)
	_, release := book.take(second, other.id, other.action, now)
	if release == nil {
		t.Fatal("独立实例无法领取操作")
	}
	release()
	if !book.current(permit.id, key, permit.expires) {
		t.Fatal("无关实例操作使当前许可失效")
	}
	server.Stop()
	server.Start()
	if book.current(permit.id, key, permit.expires) || book.issue(permit, book.generation(), now) != "" {
		t.Fatal("撤权后原许可仍可使用或实例占用被提前释放")
	}
	finish()
	if book.issue(permit, book.generation(), now) == "" {
		t.Fatal("原操作结束后无法重新申请")
	}
}
