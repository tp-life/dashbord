// 项目端仅用本地消息替身和项目自有数据，核对批量标题、弱引用保留及读取期间的权限变化。
package projects

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestKnowledgeBindingDuringRead 接收 t（临时工作台），无返回值。乱序错配、重用旧标题、逐篇重试或改绑后仍返回旧目录均失败。
func TestKnowledgeBindingDuringRead(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "引用核对"})
	if err != nil {
		t.Fatal(err)
	}
	// 单连接夹具只预置项目自身标识。稍后在回调中写入同库，以覆盖占用连接调用能力导致的自等待。
	wb.DB().SetMaxOpenConns(1)
	if _, err = wb.DB().Exec(`UPDATE projects_items SET note_id='main',knowledge_json='{"a":1,"b":1,"c":1}' WHERE id=?`, p.ID); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 测试启用内置提供方，第二个无参开关表示不限制内部调用，均不产生错误。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	const header = `{"id":"b","title":"旧标题","updated_at":"2026-12-30T10:00:00Z"}`
	response := `{"headers":[` + header + `]}`
	change := ""
	calls := 0
	// provide 接收 ctx（调用期限）、caller（总线身份）和 arg（原始协议）。只在请求进入之后模拟解绑，返回此前的旧回执。
	provide := func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
		calls++
		raw, ok := arg.(json.RawMessage)
		if !ok || caller.ID != "projects" {
			return nil, broker.ErrCapabilityDenied
		}
		switch string(raw) {
		case `{"headers":["a","b","c"]}`:
			if change == "links" {
				if _, err := wb.DB().ExecContext(ctx, `UPDATE projects_items SET knowledge_json='{"a":1,"b":2,"c":1}' WHERE id=?`, p.ID); err != nil {
					return nil, err
				}
			}
			return []byte(response), nil
		case `{"id":"main","tree":true}`:
			if _, err := wb.DB().ExecContext(ctx, `UPDATE projects_items SET note_id='new' WHERE id=?`, p.ID); err != nil {
				return nil, err
			}
			return []byte(`{"status":"available","id":"main","root":{"id":"main","title":"旧标题"}}`), nil
		default:
			return nil, broker.ErrCapabilityDenied
		}
	}
	if err := m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capNotesSubtreeV1, Visibility: "compiled_only", Effect: "read"}, nil, provide); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	m.Mount(r)
	// read 接收 path（路由末段）和 want（状态码），返回响应文本。检查单次调用及禁止复用，避免多次授权混入同一页。
	read := func(path string, want int) string {
		t.Helper()
		before := calls
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/projects-hub/"+p.ID+"/"+path, nil))
		if w.Code != want || calls != before+1 || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(path, w.Code, calls-before)
		}
		return w.Body.String()
	}
	var page struct {
		Items []knowledgeItem `json:"items"`
	}
	if json.Unmarshal([]byte(read("knowledge", 200)), &page) != nil || len(page.Items) != 3 || page.Items[0].Header != nil || page.Items[1].Header == nil || page.Items[1].Header.ID != "b" || page.Items[2].Header != nil {
		t.Fatal("缺项时错配或删除关联")
	}
	for _, bad := range []string{
		`{"status":"available"}`,
		`{"headers":[],"Headers":[` + header + `]}`,
		`{"headers":[` + header + "," + header + `]}`,
		`{"headers":[` + strings.Replace(header, `"b"`, `"wrong"`, 1) + `]}`,
	} {
		response = bad
		body := read("knowledge", 200)
		if strings.Contains(body, "旧标题") || !strings.Contains(body, `"headers_unavailable":true`) || !strings.Contains(body, `"id":"b"`) {
			t.Fatal("无效回执未安全降级")
		}
	}
	change = "links"
	response = `{"headers":[` + header + `]}`
	for _, path := range []string{"knowledge", "note-tree"} {
		if strings.Contains(read(path, 409), "旧标题") {
			t.Fatal("改绑后仍展示原资料")
		}
	}
}

// TestKnowledgeDecisionReceipt 接收 t（*testing.T），无返回值。项目外只发送稳定引用，任务在创建期间变化则不再交付草稿导航。
func TestKnowledgeDecisionReceipt(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	wb.DB().SetMaxOpenConns(1)
	p, err := st.CreateProject(Project{Name: "决策复核"})
	if err != nil {
		t.Fatal(err)
	}
	root := "main"
	if _, err = st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &root}); err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "内部任务标题"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 隔离总线只测试本机协议。模拟提供者串行回写当前项目任务，不允许调用方跨模块持锁或重复提交。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	calls := 0
	// provide 接收请求上下文、内置调用方与原始命令，返回已创建的页面回执。发送任务内容或未按版本化协议选择时失败。
	provide := func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
		calls++
		raw, ok := arg.(json.RawMessage)
		var cmd struct {
			Kind    string   `json:"kind"`
			Project string   `json:"project"`
			IDs     []string `json:"ids"`
		}
		if !ok || caller.ID != "projects" || json.Unmarshal(raw, &cmd) != nil || cmd.Kind != "adr_tasks" || cmd.Project != p.ID ||
			len(cmd.IDs) != 1 || cmd.IDs[0] != task.ID || strings.Contains(string(raw), task.Title) || strings.Contains(string(raw), `"tasks"`) {
			t.Fatal("模板请求越过任务引用范围")
		}
		if _, err := wb.DB().ExecContext(ctx, "UPDATE projects_tasks SET updated_at=? WHERE id=?", task.UpdatedAt.Add(time.Second), task.ID); err != nil {
			return nil, err
		}
		return []byte(`{"id":"created-draft","parent_id":"main"}`), nil
	}
	if err = m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capKnowledgeCreate, Visibility: "compiled_only", Effect: "write"}, nil, provide); err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"kind": "adr", "parent_id": root, "parent_version": p.UpdatedAt, "operation": "a78a873a-0281-4d45-bb67-eb031cff310a", "title": "决策", "tasks": []decisionPick{{ID: task.ID, At: task.UpdatedAt}}}
	for range 2 {
		got := aiPost(t, m, p.ID+"/knowledge/create", request)
		if got.Code != 409 || calls != 1 || strings.Contains(got.Body.String(), "created-draft") || !strings.Contains(got.Body.String(), "关联任务已变化") {
			t.Fatal(got.Code, calls, got.Body.String())
		}
	}
}

// TestKnowledgeBindingDuringCreate 接收 t（临时项目库），无返回值。目标回执前改绑时禁止返回成功或向新目录重发。
func TestKnowledgeBindingDuringCreate(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	wb.DB().SetMaxOpenConns(1)
	p, err := st.CreateProject(Project{Name: "创建期间改绑"})
	if err != nil {
		t.Fatal(err)
	}
	// 在调用前更新本模块的关联。模拟提供者回调期间再次原子改绑，避免以跨所有者事务阻塞对端。
	if _, err = wb.DB().Exec("UPDATE projects_items SET note_id='main' WHERE id=?", p.ID); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	calls := 0
	// provide 接收 ctx（期限）、caller（调用者）和 arg（原始命令），返回旧目录的成功回执或模拟更新错误。
	provide := func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
		calls++
		if _, err := wb.DB().ExecContext(ctx, "UPDATE projects_items SET note_id='new' WHERE id=?", p.ID); err != nil {
			return nil, err
		}
		return []byte(`{"id":"old-page","parent_id":"main"}`), nil
	}
	if err := m.Broker.ProvideWithLocal("notes", module.CapabilitySpec{ID: capKnowledgeCreate, Visibility: "compiled_only", Effect: "write"}, nil, provide); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	m.Mount(r)
	body := strings.NewReader(`{"parent_id":"main","parent_version":"2026-12-30T10:00:00Z","kind":"adr","title":"决策","operation":"a78a873a-0281-4d45-bb67-eb031cff310a"}`)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/projects-hub/"+p.ID+"/knowledge/create", body))
	if w.Code != http.StatusConflict || calls != 1 || strings.Contains(w.Body.String(), "old-page") || !strings.Contains(w.Body.String(), "主笔记已变化") {
		t.Fatal(w.Code, calls, w.Body.String())
	}
}

// TestKnowledgeTreeWindow 接收 t（*testing.T），无返回值。相同主树重新绑定后旧窗口必须在跨模块调用前失效，新窗口可正常创建。
func TestKnowledgeTreeWindow(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "主树重绑"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	// 测试总线只对本地模拟提供者开放。第一个回调按模块标识启用能力，第二个无参回调关闭外部访问限制。
	m.Broker = broker.New(func(string) bool { return true }, func() bool { return false })
	calls := 0
	// provide 接收上下文、调用者与协议输入，返回当前主树投影或创建回执。若转发了本机摘要则立即失败。
	provide := func(_ context.Context, _ broker.Caller, arg any) (any, error) {
		raw, ok := arg.(json.RawMessage)
		if !ok || strings.Contains(string(raw), `"scope"`) {
			t.Fatal("传递了本机窗口信息")
		}
		if strings.Contains(string(raw), `"tree":true`) {
			return []byte(`{"status":"available","id":"main","root":{"id":"main","title":"主树","updated_at":"2026-12-30T10:00:00Z"}}`), nil
		}
		calls++
		return []byte(`{"id":"draft","parent_id":"main"}`), nil
	}
	for _, spec := range []module.CapabilitySpec{
		{ID: capNotesSubtreeV1, Visibility: "compiled_only", Effect: "read"},
		{ID: capKnowledgeCreate, Visibility: "compiled_only", Effect: "write"},
	} {
		if err = m.Broker.ProvideWithLocal("notes", spec, nil, provide); err != nil {
			t.Fatal(err)
		}
	}
	r := chi.NewRouter()
	m.Mount(r)
	// bind 接收主树标识字符串，返回当前窗口摘要。各次提交独立完成，模拟另一个标签页解绑和再次选择。
	bind := func(root string) string {
		t.Helper()
		if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &root}); err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/note-tree", nil))
		var page struct {
			Scope  string `json:"scope"`
			Status string `json:"status"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &page) != nil || page.Scope == "" || root != "" && page.Status != "linked" {
			t.Fatal(w.Body.String())
		}
		return page.Scope
	}
	old := bind("main")
	bind("")
	current := bind("main")
	cmd := map[string]string{"scope": old, "parent_id": "main", "parent_version": "2026-12-30T10:00:00Z", "kind": "overview", "title": "新页面", "operation": "a78a873a-0281-4d45-bb67-eb031cff310a"}
	path := p.ID + "/knowledge/create"
	if w := aiPost(t, m, path, cmd); w.Code != 409 || calls != 0 {
		t.Fatal(w.Code, calls)
	}
	cmd["scope"] = current
	var receipt map[string]string
	if w := aiPost(t, m, path, cmd); w.Code != 200 || calls != 1 || json.Unmarshal(w.Body.Bytes(), &receipt) != nil || receipt["scope"] != current || receipt["operation"] != cmd["operation"] || receipt["id"] != "draft" {
		t.Fatal(w.Code, calls, w.Body.String())
	}
}
