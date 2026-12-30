// 项目工具与资源必须通过同一个授权边界。测试只向临时宿主发送带独立令牌的 JSON-RPC 请求。
package contracts_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"

	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"

	"dashbord/internal/mcp"
	"dashbord/internal/refs"
	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
	"dashbord/modules/notes"
	"dashbord/modules/projects"
)

// TestProjectMCPDisclosure 以 t（*testing.T）组装临时宿主，通过 HTTP 检查只读、写入、无项目权限和模块停用。
// 无返回值，授权数据缺失、本机信息外泄或越权写入时失败。
func TestProjectMCPDisclosure(t *testing.T) {
	dir := t.TempDir()
	st := openHostStore(t)
	ps := st.ProjectsStore()
	p, err := ps.CreateProject(projects.Project{Name: "public-demo", LocalDir: "/Users/private/only-local", Description: "TOKEN=fixture-private"})
	if err != nil {
		t.Fatal(err)
	}
	ns := st.NotesStore()
	parent, err := ns.CreateNote(notes.Note{Title: "parent"})
	if err != nil {
		t.Fatal(err)
	}
	note, err := ns.CreateNote(notes.Note{ParentID: parent.ID, Title: "note-visible", Content: "do-not-send-body"})
	if err != nil {
		t.Fatal(err)
	}
	tags := []string{"v4"}
	if _, err = ps.UpdateProjectMeta(p.ID, projects.ProjectMeta{Tags: &tags, NoteID: &note.ID}); err != nil {
		t.Fatal(err)
	}
	b := broker.New(nil, nil, nil)
	notes.NewWithStore(ns, dir).RegisterCapabilities(b)
	search.New(search.DefaultProviders(nil, nil, b)...).RegisterCapabilities(b)
	graph := refs.New(st, nil)
	graph.RegisterCapabilities(b)
	projects.NewWithStore(ps).RegisterCapabilities(b)
	if err := graph.Index().RebuildModule(t.Context(), "projects"); err != nil {
		t.Fatal(err)
	}
	reg := toolregistry.New(st, b, nil)
	toolregistry.RegisterFlagshipTools(reg, st, b)
	r := chi.NewRouter()
	mcp.New(st, reg, st.Tokens(), nil, false, "test").Mount(r)
	if err := st.SaveMCPLocalSettings(store.MCPLocalSettings{Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// call 接收作用域、方法（string）与参数（any），返回 HTTP 响应正文。创建令牌或编码失败时终止。
	call := func(scope, method string, params any) string {
		_, token, err := st.Tokens().Create("fixture", []string{scope})
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "/mcp", strings.NewReader(string(raw)))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s %d %s", scope, w.Code, w.Body.String())
		}
		return w.Body.String()
	}
	get := map[string]any{"name": "projects_get", "arguments": map[string]string{"id": p.ID}}
	resource := map[string]string{"uri": "dashbord://projects/" + p.ID}
	for _, scope := range []string{"mcp:projects:read", "mcp:write", "mcp:notes:read"} {
		for _, response := range []string{call(scope, "tools/call", get), call(scope, "resources/read", resource)} {
			if strings.Contains(response, "public-demo") != (scope != "mcp:notes:read") || strings.Contains(response, "local_dir") || strings.Contains(response, "only-local") || strings.Contains(response, "fixture-private") {
				t.Errorf("作用域 %s 不符合预期，返回本机路径 %t，返回假凭据 %t，返回公开名称 %t", scope, strings.Contains(response, "only-local"), strings.Contains(response, "fixture-private"), strings.Contains(response, "public-demo"))
			}
		}
	}
	// 无权写入时查询存储确认没有副作用。允许写入后只在所有者保存原始任务，所有外发响应继续过滤。
	create := map[string]any{"name": "projects_create_task", "arguments": map[string]string{"title": "task-visible", "description": "API_KEY=fixture-private", "project_id": p.ID}}
	call("mcp:projects:read", "tools/call", create)
	if tasks, err := ps.ListTasks(projects.TaskFilter{ProjectID: p.ID}); err != nil || len(tasks) != 0 {
		t.Fatal("只读令牌创建了任务", err)
	}
	made := call("mcp:projects:write", "tools/call", create)
	tasks, err := ps.ListTasks(projects.TaskFilter{ProjectID: p.ID})
	if err != nil || len(tasks) != 1 || !strings.Contains(tasks[0].Description, "fixture-private") {
		t.Fatalf("授权创建失败 %s %v", made, err)
	}
	list := map[string]any{"name": "projects_list_tasks", "arguments": map[string]string{"project_id": p.ID}}
	update := map[string]any{"name": "projects_update_task", "arguments": map[string]string{"id": tasks[0].ID, "title": "task-visible-updated"}}
	for _, response := range []string{made, call("mcp:read", "tools/call", list), call("mcp:projects:write", "tools/call", update)} {
		if !strings.Contains(response, "task-visible") || strings.Contains(response, "fixture-private") {
			t.Fatal("任务响应未按范围返回", response)
		}
	}
	// query 接收授权与搜索语句（string），返回工具响应，不解析或持久化用户输入。
	query := func(scope, term string) string {
		return call(scope, "tools/call", map[string]any{"name": "workbench_search", "arguments": map[string]string{"query": term}})
	}
	term := "@proj #v4 public-demo"
	if w := query("mcp:read", term); !strings.Contains(w, p.ID) || strings.Contains(w, "fixture-private") {
		t.Fatal("项目标签检索失败", w)
	}
	if w := query("mcp:read", "@proj task-visible"); !strings.Contains(w, tasks[0].ID) {
		t.Fatal("任务检索失败", w)
	}
	if strings.Contains(query("mcp:workbench:read", term), p.ID) || strings.Contains(query("mcp:read", "@proj fixture-private"), p.ID) {
		t.Fatal("聚合查询暴露了未授权项目或已过滤的内容")
	}
	related := map[string]any{"name": "workbench_related", "arguments": map[string]string{"module": "projects", "type": "project", "id": p.ID}}
	if w := call("mcp:read", "tools/call", related); !strings.Contains(w, "note-visible") || strings.Contains(w, "do-not-send-body") {
		t.Fatal("关联标题不可用或泄漏正文", w)
	}
	if w := call("mcp:workbench:read", "tools/call", related); strings.Contains(w, "note-visible") {
		t.Fatal("无权读取项目关联")
	}
	// 不重建索引，模拟预览后父笔记撤销助手权限，关联查询必须以当前继承保护为准。
	exclude := true
	if _, err := ns.UpdateNote(parent.ID, notes.NotePatch{AIExclude: &exclude}); err != nil {
		t.Fatal(err)
	}
	if w := call("mcp:read", "tools/call", related); strings.Contains(w, "note-visible") || strings.Contains(w, note.ID) {
		t.Fatal("关联泄漏已排除的笔记", w)
	}
	entries, err := st.ListMCPAudit(100)
	if err != nil || len(entries) == 0 {
		t.Fatal("没有审计记录", err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.ArgsSummary, "fixture-private") {
			t.Fatal("审计包含敏感参数")
		}
	}
	if err := st.SaveMCPPrefs(store.MCPPrefs{DisabledModules: []string{"projects"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(query("mcp:read", term), p.ID) || strings.Contains(call("mcp:read", "resources/read", resource), "public-demo") {
		t.Fatal("模块停用后仍可访问项目")
	}
}
