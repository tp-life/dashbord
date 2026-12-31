// 实例控制直连测试及 controlReviews 生命周期测试。
package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
)

type controlSource struct {
	permissionSource
	operations int
}

func (s *controlSource) BeginDeploymentOperation() (func(), error) {
	s.operations++
	return func() {}, nil
}

func (s *controlSource) GetDeployment(id string) (*deploymodel.Deployment, error) {
	if id != s.dep.ID {
		return nil, errors.New("not found")
	}
	return s.permissionSource.GetDeployment(id)
}

func TestDirectInstanceControlGuards(t *testing.T) {
	source := &controlSource{permissionSource: permissionSource{
		dep:  deploymodel.Deployment{ID: "i", ProjectID: "p", HostID: "h", ProcessMode: "systemd", ServiceName: "dashbord-demo"},
		host: deploymodel.Host{ID: "h", Host: "demo.invalid"},
	}}
	server := &Server{Store: source}
	router := chi.NewRouter()
	server.Mount(router)

	post := func(id, raw string, want int) {
		t.Helper()
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/deployments/"+id+"/control", bytes.NewBufferString(raw)))
		if rec.Code != want {
			t.Fatalf("POST /deployments/%s/control body=%s: got %d, want %d (%s)", id, raw, rec.Code, want, rec.Body.String())
		}
	}

	post("i", "{bad", http.StatusBadRequest)
	post("i", `{"action":"reload"}`, http.StatusBadRequest)
	post("missing", `{"action":"stop"}`, http.StatusNotFound)
	if source.operations != 0 {
		t.Fatalf("rejected requests should not enter deployment operation, got %d", source.operations)
	}

	// Local guard blocks __local__ deployments when restricted.
	source.dep.HostID = model.LocalHostID
	server.LocalGuard = func() error { return errors.New("local disabled") }
	post("i", `{"action":"restart"}`, http.StatusForbidden)
	if source.operations != 0 {
		t.Fatalf("local guard should block before deployment operation, got %d", source.operations)
	}

	// Sanity check valid JSON encoding works against route.
	raw, _ := json.Marshal(map[string]string{"action": "invalid"})
	post("i", string(raw), http.StatusBadRequest)
}

// TestInstanceControlReviewLifetime 保留配置历史复制确认所依赖的 controlReviews 生命周期核验。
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
