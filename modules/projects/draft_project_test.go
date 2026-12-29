// 项目资料重试使用真实路由和独立临时项目库。不注册笔记模块，模拟远端引用尚未在本机可见的情况。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/modules/projects/domain/profile"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectDraftReplay 接收 t（隔离测试上下文），无返回值。越权修改、敏感信息进入回执、覆盖新版、
// 重复登记、误清悬空引用或把本机操作号写入便携载荷时终止。全部写入串行执行，不借用真实用户或外部服务。
func TestProjectDraftReplay(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "原资料", LocalDir: "/local-only/path", BuildCommand: "private-build"})
	if err != nil {
		t.Fatal(err)
	}
	// 复现另一台设备已经绑定笔记和账号、本机尚无目标的状态。项目表只保存弱引用。
	note, account := "original-note", "original-account"
	p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &note, GitAccountID: &account})
	if err != nil {
		t.Fatal(err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 接收模拟请求，固定返回测试库用户标识，不依赖浏览器的用户字段。
	m.DraftOwner = func(*http.Request) string { return "local-owner" }
	scope, err := st.localDraftScope(t.Context(), "local-owner")
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	m.Mount(router)
	name := "新资料"
	req := projectDraftRequest{Scope: scope.ID, Project: p.ID, Operation: uuid.NewString(), Expected: &p.UpdatedAt, Patch: profile.Patch{
		Name: &name, NoteID: &note, GitAccountID: &account,
	}}
	// submit 接收请求体与预期状态，返回成功版本或零时间。协议错误、诊断泄漏或回执错位立即失败。
	submit := func(body any, status int) time.Time {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/drafts/v1/projects", bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatal("资料状态异常", w.Code, status)
		}
		for _, secret := range []string{scope.Key, "/local-only/path", "private-build", "模拟账本故障"} {
			if bytes.Contains(w.Body.Bytes(), []byte(secret)) {
				t.Fatal("资料回执暴露非资料内容")
			}
		}
		var reply struct {
			Project string    `json:"project_id"`
			Updated time.Time `json:"updated_at"`
		}
		if status == 200 && (json.Unmarshal(w.Body.Bytes(), &reply) != nil || reply.Project != p.ID || reply.Updated.IsZero()) {
			t.Fatal("缺少项目版本")
		}
		return reply.Updated
	}
	submit(map[string]any{"scope": scope.ID, "project_id": p.ID, "operation_id": req.Operation, "expected_updated_at": p.UpdatedAt,
		"patch": map[string]string{"local_dir": "/outside", "name": "越权修改"}}, 400)
	// 注入同步登记错误，正文应先提交，后续相同请求只恢复账本，不再修改业务版本。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("模拟账本故障") })
	submit(req, 503)
	wb.SetSyncHook(nil)
	if err = st.requireRemovalReceipts(); err == nil {
		t.Fatal("未登记的项目仍能进入同步")
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.Name != name || got.NoteID != note || got.GitAccountID != account {
		t.Fatal("未保持原引用", err)
	}
	if !submit(req, 200).Equal(got.UpdatedAt) || !submit(req, 200).Equal(got.UpdatedAt) {
		t.Fatal("补领回执重写了项目")
	}
	if err = st.requireRemovalReceipts(); err != nil {
		t.Fatal(err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].EntityID != p.ID || rows[0].Deleted {
		t.Fatal("项目登记标识或数量错误", err)
	}
	records, err := NewProjectsAdapter(st).ExportAll(t.Context(), syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range records {
		if bytes.Contains(r.Payload, []byte(req.Operation)) || bytes.Contains(r.Payload, []byte(scope.ID)) {
			t.Fatal("本机请求进入便携数据")
		}
	}
	name = "过期编辑"
	submit(req, 409)
	next := "new-note"
	req.Expected, req.Operation, req.Patch = &got.UpdatedAt, uuid.NewString(), profile.Patch{NoteID: &next}
	submit(req, 503)
	// 移除原引用不需要调用不可用的提供者，也不应去删除目标笔记。
	next = ""
	submit(req, 200)
	after, err := st.GetProject(p.ID)
	if err != nil || after.NoteID != "" || after.GitAccountID != account || after.Name != got.Name {
		t.Fatal("解除关联影响了其他资料", err)
	}
}
