// 交接模板回归使用两个隔离的项目存储与本机临时仓库。只通过项目自身的同步、快照和公开路由验证边界。
package projects

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/disclosure"
	"github.com/go-chi/chi/v5"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestBriefTemplateSync 接收 t（*testing.T），无返回值。旧库升级后出现伪造模板、离线修改丢失、重复出站或历史覆盖恢复结果时失败。
func TestBriefTemplateSync(t *testing.T) {
	ctx := t.Context()
	migrations := (&Module{}).Migrations()
	old, left := openProjectsAt(t, migrations[:36])
	project, err := left.CreateProject(Project{Name: "模板同步"})
	if err != nil {
		t.Fatal(err)
	}
	if err = old.MigrateModule(SyncModProjects, migrations); err != nil {
		t.Fatal(err)
	}
	wb, right := openTestProjectsStore(t)
	a, b := NewProjectsAdapter(left), NewProjectsAdapter(right)
	// export 接收适配器，返回此项目唯一的规范记录，缺失或编码异常时终止。
	export := func(adapter *ProjectsAdapter) syncer.ChangeRecord {
		t.Helper()
		rec, e := adapter.ExportEntity(ctx, "project", project.ID, syncer.ExportOpts{})
		if e != nil || rec == nil {
			t.Fatal(e)
		}
		return *rec
	}
	if strings.Contains(string(export(a).Payload), "brief_templates") {
		t.Fatal("升级不应改变空项目载荷")
	}
	original := disclosure.BriefTemplate{Kind: "fix", Name: "回归", Text: "先复现再确认"}
	x, y := original, original
	x.Text = "核对边界输入"
	y.Text = "核对重试条件"
	// save 接收仓储、原标识和新模板，按界面相同的条件写入。返回空，版本不符或回执缺失即失败。
	save := func(s *Store, id string, next disclosure.BriefTemplate) {
		t.Helper()
		_, at, e := s.briefTemplates(ctx, project.ID)
		if e != nil {
			t.Fatal(e)
		}
		window := confirmationForOwner("local", s.restoreEpoch.Load())
		cmd := briefTemplateCommand{Scope: templateScope(project.ID, window), Action: "save", Expected: at, ID: id, Template: &next}
		if ok, e := s.changeBriefTemplate(ctx, project.ID, cmd, window); !ok || e != nil {
			t.Fatal(ok, e)
		}
	}
	save(left, "", original)
	initial := export(a)
	initial.HLC = "1800000000000-00001-left"
	if _, err = b.ApplyRemote(ctx, initial, nil, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil {
		t.Fatal(err)
	}
	if n, e := wb.PendingOutboxCount(SyncModProjects); e != nil || n != 0 {
		t.Fatal("接收模板产生回环", n, e)
	}
	save(left, original.ID(), x)
	save(right, original.ID(), y)
	remote := export(b)
	remote.BaseHLC, remote.HLC = initial.HLC, "1800000001000-00001-right"
	base := &wbstore.SyncState{BaseHash: initial.Hash, BaseHLC: initial.HLC, FieldHLCs: initial.FieldHLCs, LocalDirty: true}
	if _, err = a.ApplyRemote(ctx, remote, base, syncer.ApplyOpts{LocalDeviceID: "left"}); err != nil {
		t.Fatal(err)
	}
	merged := export(a)
	merged.BaseHLC, merged.HLC = initial.HLC, "1800000002000-00001-left"
	if _, err = b.ApplyRemote(ctx, merged, base, syncer.ApplyOpts{LocalDeviceID: "right"}); err != nil {
		t.Fatal(err)
	}
	items, _, err := right.briefTemplates(ctx, project.ID)
	if err != nil || items[x.ID()].Template == nil || items[y.ID()].Template == nil || items[original.ID()].Version != 2 ||
		items[original.ID()].Template != nil || merged.Hash != export(b).Hash {
		t.Fatal("两端同名副本没有收敛", err)
	}
	stable := &wbstore.SyncState{BaseHash: merged.Hash, BaseHLC: merged.HLC, FieldHLCs: merged.FieldHLCs}
	if result, e := b.ApplyRemote(ctx, merged, stable, syncer.ApplyOpts{LocalDeviceID: "right"}); e != nil || result.NeedsPush {
		t.Fatal(result, e)
	}
	if _, err = b.RestoreSnapshot(ctx, []syncer.ChangeRecord{initial}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	restored, _, err := right.briefTemplates(ctx, project.ID)
	replay := restored.Merge(items)
	if err != nil || replay[original.ID()].Version != 3 || replay[original.ID()].Template == nil || replay[x.ID()].Version != 2 || replay[y.ID()].Version != 2 {
		t.Fatal("离线旧版本覆盖快照", err)
	}
}

// TestBriefTemplateHandoff 接收 t（*testing.T），无返回值。校验失效、跨模板消费预览或只读范围丢失时终止。
// 用例不启动外部代理，简报和一次性确认只存在于请求中。
func TestBriefTemplateHandoff(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "模板交接", LocalDir: newFixtureRepo(t)})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(s)
	path := p.ID + "/handoff-templates"
	template := disclosure.BriefTemplate{Kind: "review", Name: "安全复核", Text: "逐项核对输入"}
	bad := template
	bad.Text = "TOKEN=fixture-private"
	local := templateScope(p.ID, m.confirmationFor(&http.Request{}))
	cmd := briefTemplateCommand{Action: "save", Scope: local, Expected: p.UpdatedAt, Template: &bad}
	if got := aiPost(t, m, path, cmd); got.Code != 400 || strings.Contains(got.Body.String(), "fixture-private") {
		t.Fatal("敏感输入被保存或回显")
	}
	cmd.Template = &template
	cmd.Scope = templateScope(p.ID, confirmationForOwner("first", s.restoreEpoch.Load()))
	// 模拟请求体解析期间宿主切换用户。无参状态由单个请求顺序读取，不依靠并发时序。
	first := true
	// 接收当前 HTTP 请求，首次返回原身份，后续返回新身份，无错误。
	m.DraftOwner = func(*http.Request) string {
		if first {
			first = false
			return "first"
		}
		return "second"
	}
	if got := aiPost(t, m, path, cmd); got.Code != 409 {
		t.Fatal("身份切换后仍写入模板", got.Code)
	}
	m.DraftOwner = nil
	// 即使请求从头至尾由同一新用户发出，也不得保存旧用户从模板列表带来的手稿。
	if got := aiPost(t, m, path, cmd); got.Code != 409 {
		t.Fatal("新账号沿用了旧窗口模板", got.Code)
	}
	cmd.Scope = local
	if got := aiPost(t, m, path, cmd); got.Code != 200 {
		t.Fatal(got.Body)
	}
	stale := briefTemplateCommand{Scope: local, Action: "remove", ID: template.ID(), Expected: p.UpdatedAt}
	if got := aiPost(t, m, path, stale); got.Code != 409 {
		t.Fatal("过期移除请求被接受")
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "按模板交接"})
	if err != nil {
		t.Fatal(err)
	}
	p, err = s.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := readTaskWorkspace(t.Context(), p, task)
	if err != nil || len(ws.Trees) != 1 {
		t.Fatal("工作树不可用", err)
	}
	route := p.ID + "/tasks/" + task.ID + "/handoff/"
	in := handoffInput{Tree: ws.Trees[0], ProjectVersion: p.UpdatedAt, Version: task.UpdatedAt, TemplateID: template.ID(), Template: "feature"}
	if got := aiPost(t, m, route+"draft", in); got.Code != 409 {
		t.Fatal("允许改变只读模板范围")
	}
	in.Template = template.Kind
	var doc map[string]string
	if got := aiPost(t, m, route+"draft", in); got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &doc) != nil ||
		!strings.Contains(doc["body"], template.Text) || !strings.Contains(doc["body"], "禁止改动文件") {
		t.Fatal("简报缺少约束或补充文字", got.Body)
	}
	// 人工修改可编辑区域不能删除导出时附加的只读等级。审计仅展示等级，不记录简报和模板正文。
	in.Body = "仅保留本次问题"
	if got := aiPost(t, m, route+"preview", in); got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &doc) != nil || doc["confirmation"] == "" {
		t.Fatal(got.Body)
	}
	history := s.aiRuns.history(p.ID, "local", task.ID)
	if doc["level"] != "L1" || !strings.Contains(doc["body"], "L1 ·") || len(history) == 0 || history[0].Level != "L1" || history[0].Action != "handoff-preview" {
		t.Fatal("只读等级未写入简报或本机回执")
	}
	in.Confirmation = doc["confirmation"]
	// 接收方拿到的正文须和确认时逐字一致。目录与编辑者标识仅供本机检查，不进入 Markdown。
	download := aiPost(t, m, route+"export", in)
	var delivered map[string]string
	if download.Code != 200 || json.Unmarshal(download.Body.Bytes(), &delivered) != nil ||
		delivered["body"] != doc["body"] || delivered["level"] != "L1" || !strings.Contains(delivered["body"], in.Body) ||
		strings.Contains(delivered["body"], in.Tree.Path) || strings.Contains(delivered["body"], cmd.Scope) {
		t.Fatal("编辑后的模板导出与授权范围不符")
	}
	in.Confirmation = ""
	if got := aiPost(t, m, route+"preview", in); got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &doc) != nil || doc["confirmation"] == "" {
		t.Fatal("无法重新预览交接模板")
	}
	in.Confirmation = doc["confirmation"]
	in.TemplateID = ""
	if got := aiPost(t, m, route+"export", in); got.Code != 409 {
		t.Fatal("允许跨模板使用下载确认")
	}
	stale.Expected = p.UpdatedAt
	if got := aiPost(t, m, path, stale); got.Code != 200 {
		t.Fatal(got.Body)
	}
	items, _, err := s.briefTemplates(t.Context(), p.ID)
	if err != nil || items[template.ID()].Version != 2 || items[template.ID()].Template != nil {
		t.Fatal("删除后仍有正文", err)
	}
}

// TestBriefTemplateWindow 接收 t（*testing.T），无返回值。通过同一个模块路由模拟两个宿主身份和真实快照恢复。
// 只取公开列表签发的范围。项目标识与版本保持相同或改用最新值，避免把普通版本冲突误判成身份隔离。
func TestBriefTemplateWindow(t *testing.T) {
	ctx := t.Context()
	_, store := openTestProjectsStore(t)
	project, err := store.CreateProject(Project{Name: "交接窗口"})
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store)
	owner := "first"
	// 请求串行执行。接收已鉴权请求，返回当前模拟用户标识，无错误，不从业务字段信任前端报送的身份。
	module.DraftOwner = func(*http.Request) string { return owner }
	path := project.ID + "/handoff-templates"
	router := chi.NewRouter()
	module.Mount(router)
	// read 无参数，返回当前编辑范围、项目时间与可见模板数。读取失败或协议缺项时终止。
	read := func() (string, time.Time, int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+path, nil))
		var result struct {
			Scope string              `json:"scope"`
			At    time.Time           `json:"updated_at"`
			Items []briefTemplateItem `json:"items"`
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Scope == "" || result.At.IsZero() {
			t.Fatal("读取模板范围失败", w.Code)
		}
		return result.Scope, result.At, len(result.Items)
	}
	first, at, _ := read()
	owner = "second"
	second, current, _ := read()
	if first == second || !current.Equal(at) {
		t.Fatal("同一项目的两个编辑身份没有独立范围")
	}
	template := disclosure.BriefTemplate{Kind: "feature", Name: "编辑校验", Text: "核对操作结果"}
	cmd := briefTemplateCommand{Action: "save", Expected: current, Template: &template}
	for _, invalid := range []string{"", first} {
		cmd.Scope = invalid
		if got := aiPost(t, module, path, cmd); got.Code != 409 {
			t.Fatal("接受缺失范围或其他用户的手稿", got.Code)
		}
	}
	cmd.Scope = second
	if got := aiPost(t, module, path, cmd); got.Code != 200 {
		t.Fatal("重新读取后不能保存模板", got.Code)
	}
	before, _, count := read()
	if before != second || count != 1 {
		t.Fatal("普通刷新改变了编辑身份或保存结果")
	}
	// 已完成请求解析但尚未取得写入资格。使用同一项目实际导出的快照，恢复后尝试移除已保存的模板。
	old := module.confirmationFor(&http.Request{})
	adapter := NewProjectsAdapter(store)
	rec, err := adapter.ExportEntity(ctx, "project", project.ID, syncer.ExportOpts{})
	if err != nil || rec == nil {
		t.Fatal("导出项目失败", err)
	}
	if _, err = adapter.RestoreSnapshot(ctx, []syncer.ChangeRecord{*rec}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	after, latest, count := read()
	if before == after || count != 1 {
		t.Fatal("恢复没有更新范围或丢失了项目模板")
	}
	remove := briefTemplateCommand{Scope: before, Action: "remove", Expected: latest, ID: template.ID()}
	if ok, err := store.changeBriefTemplate(ctx, project.ID, remove, old); ok || err == nil {
		t.Fatal("恢复前已解析的请求仍可写入")
	}
	if got := aiPost(t, module, path, remove); got.Code != 409 {
		t.Fatal("凭恢复前的范围移除了模板", got.Code)
	}
	remove.Scope = after
	if got := aiPost(t, module, path, remove); got.Code != 200 {
		t.Fatal("恢复后重新核对仍不能移除模板", got.Code)
	}
	if _, _, count = read(); count != 0 {
		t.Fatal("模板移除未生效")
	}
}
