// 离线工作区、重复新建及受保护页面的回归测试。使用独立笔记库，不依赖宿主的短期幂等记录。
package notes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestOfflineWorkspaceAndDurableReplay 验证单工作区鉴权、稳定编号与重复提交。参数 t 为测试上下文；无返回值，偏差使测试失败。
func TestOfflineWorkspaceAndDurableReplay(t *testing.T) {
	m, st := openPhase0TestModule(t)
	m.offlineWorkspace = "workspace-a"
	r := chi.NewRouter()
	m.Mount(r)

	// workspace 是客户端原工作区，body 是 JSON 请求。返回 HTTP 记录器，由测试核验错误码。
	post := func(workspace, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/notes/offline/create", strings.NewReader(body))
		req.Header.Set("X-Notes-Workspace", workspace)
		req.Header.Set("X-Notes-Offline", "1")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	const payload = `{"op_id":"605aa2db-f55b-42e5-90d4-dcb8720319c1","title":"一次创建","content":"离线正文","tags":["设备"]}`
	if got := post("workspace-b", payload); got.Code != http.StatusForbidden {
		t.Fatalf("跨工作区请求未被中止：%d %s", got.Code, got.Body)
	}
	if got := post("workspace-a", "{}"); got.Code != http.StatusBadRequest {
		t.Fatalf("无编号请求未被中止：%d %s", got.Code, got.Body)
	}
	first := post("workspace-a", payload)
	second := post("workspace-a", strings.Replace(payload, "离线正文", "不能覆盖", 1))
	if first.Code != 200 || second.Code != 200 || first.Body.String() != second.Body.String() {
		t.Fatalf("重放未返回同一回执：%s / %s", first.Body, second.Body)
	}
	var res struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(first.Body.Bytes(), &res); err != nil || res.ID == "" {
		t.Fatalf("缺少页面回执：%v %s", err, first.Body)
	}
	rows, err := st.ListNotes("")
	if err != nil || len(rows) != 1 {
		t.Fatalf("页面数错误：%d %v", len(rows), err)
	}
	n, err := st.GetNote(res.ID)
	if err != nil || n.Content != "离线正文" || len(n.Tags) != 1 || n.Tags[0] != "设备" {
		t.Fatalf("重复提交改写页面：%v %v", n, err)
	}
	if err := m.LockNoteForTest(res.ID, "private-test"); err != nil {
		t.Fatal(err)
	}
	if got := post("workspace-a", payload); got.Code != http.StatusConflict || strings.Contains(got.Body.String(), "离线正文") {
		t.Fatalf("重复请求不应返回已加锁内容：%d %s", got.Code, got.Body)
	}
}
