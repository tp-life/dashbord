// 自定义命令兼容性回归。只使用模块临时库和本地路由，不启动真实命令。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestLegacyScriptIdentity 接收 t（*testing.T，独立项目库），无返回值。
// 历史载荷因读取改变、改名丢失身份、恢复后变量错误或无效标识未被拦截时失败。
func TestLegacyScriptIdentity(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "旧项目"})
	if err != nil {
		t.Fatal(err)
	}
	row, err := st.GetProjectForSync(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	row.Scripts = []ProjectScript{{Name: "构建", Command: "make", Env: []EnvVar{{Key: "MODE", Value: "local"}}}}
	if _, err = st.SyncUpsertProject(*row, true); err != nil {
		t.Fatal(err)
	}
	adapter := NewProjectsAdapter(st)
	// export 无参数，返回单条不含凭据的项目记录。缺项或导出错误终止测试。
	export := func() *syncer.ChangeRecord {
		t.Helper()
		rec, err := adapter.ExportEntity(t.Context(), "project", p.ID, syncer.ExportOpts{})
		if err != nil || rec == nil {
			t.Fatal("导出旧项目失败", err)
		}
		return rec
	}
	// read 无参数，返回唯一一项命令。读取失败或命令数量变化时终止测试。
	read := func() ProjectScript {
		t.Helper()
		list, err := st.GetProjectScripts(p.ID)
		if err != nil || len(list) != 1 {
			t.Fatal("旧命令读取失败", err)
		}
		return list[0]
	}
	old := export()
	item := read()
	if item.ID == "" || read().ID != item.ID || legacyScriptID("其他项目", item.Name) == item.ID || export().Hash != old.Hash || bytes.Contains(old.Payload, []byte(item.ID)) {
		t.Fatal("读取旧命令必须有稳定的项目内身份且不改同步正文")
	}
	item.Name = "发布构建"
	if _, err = st.SetProjectScripts(p.ID, []ProjectScript{item}); err != nil {
		t.Fatal(err)
	}
	if read().ID != item.ID || !bytes.Contains(export().Payload, []byte(item.ID)) {
		t.Fatal("改名未沿用旧身份")
	}
	// 同一稳定身份恢复旧名称后仍须保留本机变量，旧摘要继续可用于历史清理凭据。
	if _, err = adapter.RestoreSnapshot(t.Context(), []syncer.ChangeRecord{*old}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	got := read()
	if got.ID != item.ID || got.Name != "构建" || len(got.Env) != 1 || got.Env[0].Value != "local" || export().Hash != old.Hash {
		t.Fatal("恢复旧快照改变了脚本身份、凭据或摘要")
	}
	other := got
	other.Name = "重复身份"
	row.Scripts = []ProjectScript{got, other}
	if _, err = st.SyncUpsertProject(*row, true); err == nil || export().Hash != old.Hash {
		t.Fatal("重复身份应在写入前拒绝")
	}
}

// TestScriptVersionGuards 接收 t（*testing.T，临时项目与本机路由），无返回值。
// 同名替换继承旧标识、旧页面覆盖新命令、过期点击获准启动或非编辑视图泄露变量时失败。
func TestScriptVersionGuards(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "命令版本", Kind: ProjectKindCode, LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	items, err := st.SetProjectScripts(p.ID, []ProjectScript{{Name: "构建", Command: "true", Env: []EnvVar{{Key: "MODE", Value: "local-secret"}}}})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	r := chi.NewRouter()
	m.mountScripts(r)
	// call 按 method（请求方法）、suffix（脚本子路由）、body（可选正文）及 status（预期状态）访问临时路由。
	// 返回响应字节。编码或状态错误时终止，避免将含有凭据的正文写入日志。
	call := func(method, suffix string, body any, status int) []byte {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/projects-hub/"+p.ID+"/scripts"+suffix, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s 状态 %d，预期 %d", method, suffix, w.Code, status)
		}
		return w.Body.Bytes()
	}
	var preview struct {
		Version string   `json:"custom_version"`
		Scripts []Script `json:"scripts"`
	}
	if err = json.Unmarshal(call(http.MethodGet, "?view=overview", nil, 200), &preview); err != nil || preview.Version == "" || len(preview.Scripts) != 1 {
		t.Fatal("缺少版本或命令", err)
	}
	for _, view := range []string{"overview", "suggestions"} {
		if bytes.Contains(call(http.MethodGet, "?view="+view, nil, 200), []byte("local-secret")) {
			t.Fatal("非编辑视图不应返回凭据")
		}
	}
	// 同一个身份改名后用旧版本请求执行。即使标识仍存在也必须拒绝启动。
	items[0].Name = "新名称"
	body := map[string]any{"custom_version": preview.Version, "scripts": items}
	call(http.MethodPut, "/custom", body, 200)
	call(http.MethodPut, "/custom", body, 409)
	call(http.MethodPost, "/run", map[string]string{"script_id": preview.Scripts[0].ID, "custom_version": preview.Version}, 409)
	call(http.MethodPut, "/custom", map[string]any{"scripts": items}, 428)
	if err = json.Unmarshal(call(http.MethodGet, "", nil, 200), &preview); err != nil {
		t.Fatal(err)
	}
	body["custom_version"] = preview.Version
	body["scripts"] = []ProjectScript{{Name: items[0].Name, Command: "true"}}
	call(http.MethodPut, "/custom", body, 200)
	got, err := st.GetProjectScripts(p.ID)
	if err != nil || len(got) != 1 || got[0].ID == items[0].ID || len(got[0].Env) != 0 {
		t.Fatal("同名新增不得继承已删除身份", err)
	}
}

// TestLegacyInlineCredential 接收 t（*testing.T，临时项目和加密库），无返回值。
// 检查历史命令只对编辑器可见、两种凭据权限均不能导出、修复后可以恢复同步。所有样本均为合成值。
func TestLegacyInlineCredential(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "历史命令", Kind: ProjectKindCode, LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	const fixture = "fixture-inline-value"
	items := []ProjectScript{{Name: "测试", Command: "build --token " + fixture}}
	if _, err = st.SetProjectScripts(p.ID, items); err == nil || strings.Contains(err.Error(), fixture) {
		t.Fatal("应拒绝保存明文且不回显内容")
	}
	// 模拟旧程序落盘的正文。独占临时库，一条原子更新即可，不经新版入口，也不制造额外出站变更。
	raw, err := st.marshalEncryptedJSON(items)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.db.Exec("UPDATE projects_items SET scripts_json=? WHERE id=?", raw, p.ID); err != nil {
		t.Fatal(err)
	}
	runnable, editable, version, err := NewWithStore(st).scriptsOf(p, p.LocalDir)
	if err != nil || len(runnable) != 0 || len(editable) != 1 || version == "" {
		t.Fatal("旧命令应允许修复且不可执行", err)
	}
	adapter := NewProjectsAdapter(st)
	for _, allow := range []bool{false, true} {
		opts := syncer.ExportOpts{IncludeCredentials: allow}
		if _, err = adapter.ExportEntity(t.Context(), "project", p.ID, opts); err == nil || strings.Contains(err.Error(), fixture) {
			t.Fatal("单条导出不应泄露明文")
		}
		if _, err = adapter.ExportAll(t.Context(), opts); err == nil || strings.Contains(err.Error(), fixture) {
			t.Fatal("全量导出不应泄露明文")
		}
	}
	editable[0].Command = "build --token \"$BUILD_TOKEN\""
	editable[0].Env = []EnvVar{{Key: "BUILD_TOKEN", Value: fixture}}
	if _, err = st.saveProjectScripts(p.ID, editable, version); err != nil {
		t.Fatal(err)
	}
	rec, err := adapter.ExportEntity(t.Context(), "project", p.ID, syncer.ExportOpts{})
	if err != nil || rec == nil || bytes.Contains(rec.Payload, []byte(fixture)) {
		t.Fatal("修复后应允许无凭据导出", err)
	}
}

// TestUnboundScriptEditor 接收 t（*testing.T，独立临时库和路由），无返回值。
// 未绑定目录允许读取和编辑便携命令，不得探测宿主文件或开启运行。编辑失败、返回自动目标或运行获准时终止。
func TestUnboundScriptEditor(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "未绑定"})
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	NewWithStore(st).mountScripts(r)
	// request 接收 method（请求方法）、suffix（子路由）和 payload（可选正文），返回临时响应，编码失败直接终止。
	request := func(method, suffix string, payload any) *httptest.ResponseRecorder {
		t.Helper()
		buf, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, "/projects-hub/"+p.ID+"/scripts"+suffix, bytes.NewReader(buf))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	var view struct {
		Version string          `json:"custom_version"`
		Scripts []Script        `json:"scripts"`
		Targets []RunSuggestion `json:"run_targets"`
	}
	w := request(http.MethodGet, "?view=editor", nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &view) != nil || view.Version == "" || len(view.Scripts)+len(view.Targets) != 0 {
		t.Fatal("无目录时应提供纯编辑视图")
	}
	w = request(http.MethodPut, "/custom", map[string]any{"custom_version": view.Version, "scripts": []ProjectScript{{Name: "构建", Command: "make"}}})
	if w.Code != 200 {
		t.Fatal("未绑定项目不能保存命令", w.Code)
	}
	if request(http.MethodGet, "?view=suggestions", nil).Code != 400 || request(http.MethodPost, "/run", map[string]string{"script_id": "make:build"}).Code != 400 {
		t.Fatal("未绑定项目不能探测宿主文件或运行命令")
	}
}
