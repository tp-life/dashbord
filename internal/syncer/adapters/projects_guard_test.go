// 使用旗舰恢复路由和内存对象服务验证真实项目适配器。只操作项目公开接口与测试专用文件目录。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectGuardedRestore 接收 t（*testing.T）创建独立设备，无返回值。安全副本失败后业务或基线发生变化、
// 本机关凭据仍被备份覆盖、存在明文文件或恢复产生远端写入时失败。
func TestProjectGuardedRestore(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	d := newProjectsTestDevice(t, be, "恢复验证", map[string]bool{store.SyncModProjects: true})
	d.eng.UseDatasetBackend(be)
	s := d.st.ProjectsStore()
	d.eng.Register(modprojects.NewWithStore(s).SyncAdapter())
	// setCredentials 按 allowed（布尔）切换本机凭据权限。无返回值，设置写入失败时中止。
	setCredentials := func(allowed bool) {
		t.Helper()
		cfg, err := d.st.GetSyncSettings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.SyncCredentials = allowed
		if _, err = d.st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}
	setCredentials(true)
	p, err := s.CreateProject(modprojects.Project{Name: "历史版本", Kind: modprojects.ProjectKindDeploy, DefaultEnvVars: []modprojects.EnvVar{{Key: "TOKEN", Value: "old-secret"}}})
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := d.eng.RunSync(ctx, []string{store.SyncModProjects}); err != nil || rep.Error != "" {
		t.Fatal(err, rep.Error)
	}
	archive, err := d.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	setCredentials(false)
	p, err = s.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Name = "本机内容"
	p.DefaultEnvVars = []modprojects.EnvVar{{Key: "TOKEN", Value: "local-secret"}}
	if _, err = s.UpdateProject(p.ID, *p); err != nil {
		t.Fatal(err)
	}
	initial, err := d.st.ListSyncStates(store.SyncModProjects)
	if err != nil || len(initial) == 0 {
		t.Fatal("缺少测试基线", err)
	}
	cursors, err := d.st.ListSyncCursors(store.SyncModProjects)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	d.eng.Mount(r)
	input := map[string]any{"key": archive["key"], "modules": []string{store.SyncModProjects}}
	// post 用 path（路由）和 want（预期状态）提交当前输入，返回脱敏响应，任一敏感值泄露或状态异常即失败。
	post := func(path string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body)))
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte("secret")) || bytes.Contains(w.Body.Bytes(), []byte("本机内容")) {
			t.Fatal("恢复响应异常", w.Code, want)
		}
		return w.Body.Bytes()
	}
	// preview 无参数，更新输入中的一次性标识。无返回值，未比较凭据或响应不完整时失败。
	preview := func() {
		t.Helper()
		delete(input, "preview_token")
		var report struct {
			Token   string `json:"preview_token"`
			Modules []struct {
				Detail struct {
					Rows     []struct{ Replace int }
					Incoming int `json:"incoming_credentials"`
					Apply    int `json:"apply_credentials"`
				}
			}
		}
		if err := json.Unmarshal(post("/sync/restore/preview", 200), &report); err != nil || report.Token == "" || len(report.Modules) != 1 {
			t.Fatal("缺少恢复差异", err)
		}
		detail := report.Modules[0].Detail
		if len(detail.Rows) != 1 || detail.Rows[0].Replace != 1 || detail.Incoming != 1 || detail.Apply != 0 {
			t.Fatal("覆盖范围或凭据授权错误", detail)
		}
		input["preview_token"] = report.Token
	}
	const endpoint = "/sync/backups/restore"
	be.ResetStats()
	root := filepath.Join(d.dir, "pre-restore-backups")
	post(endpoint, http.StatusPreconditionRequired)
	preview()
	setCredentials(true)
	post(endpoint, http.StatusConflict)
	setCredentials(false)
	preview()
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("预览或过期确认写入了副本", err)
	}
	// 使用普通文件占用目录，避免测试进程具备高权限时跳过只读目录限制。
	if err = os.WriteFile(root, []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	post(endpoint, http.StatusBadRequest)
	post(endpoint, http.StatusConflict)
	if got, err := s.GetProject(p.ID); err != nil || got.Name != p.Name {
		t.Fatal("保护失败仍改写项目", err)
	}
	if after, err := d.st.ListSyncStates(store.SyncModProjects); err != nil || !reflect.DeepEqual(initial, after) {
		t.Fatal("失败推进基线", err)
	}
	if after, err := d.st.ListSyncCursors(store.SyncModProjects); err != nil || !reflect.DeepEqual(cursors, after) {
		t.Fatal("失败推进游标", err)
	}
	if err = os.Remove(root); err != nil {
		t.Fatal(err)
	}
	preview()
	// 只改同一行的正文，覆盖数量保持不变。再次提交时必须比较真正的保护内容。
	p, err = s.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	p.Description = "确认之后的新编辑"
	if _, err = s.UpdateProject(p.ID, *p); err != nil {
		t.Fatal(err)
	}
	post(endpoint, http.StatusConflict)
	preview()
	post(endpoint, http.StatusOK)
	post(endpoint, http.StatusConflict)
	got, err := s.GetProject(p.ID)
	if err != nil || got.Name != "历史版本" || len(got.DefaultEnvVars) != 1 || got.DefaultEnvVars[0].Value != "local-secret" {
		t.Fatal("历史内容或本机凭据错误", err)
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 1 || filepath.Ext(files[0].Name()) != ".enc" || be.UploadedBytes != 0 {
		t.Fatal("本机副本数量、格式或上传量错误", err)
	}
	// 远端切换为空桶，副本恢复必须独立完成。恢复后保留之前云端的游标，项目变更按原标识进入出站。
	offline := syncer.NewMemoryBackend()
	d.eng.UseDatasetBackend(offline)
	defer d.eng.UseDatasetBackend(be)
	before, err := d.st.ListSyncCursors(store.SyncModProjects)
	if err != nil || len(before) == 0 {
		t.Fatal("缺少远端恢复游标", err)
	}
	list := httptest.NewRecorder()
	r.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/sync/restore/local?list=1", nil))
	var catalog struct {
		Paused  bool
		Entries []struct {
			ID, Module string
			Count      int
		}
	}
	if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &catalog) != nil || catalog.Paused || len(catalog.Entries) != 1 || bytes.Contains(list.Body.Bytes(), []byte("secret")) {
		t.Fatal("本机副本清单错误", list.Code)
	}
	entry := catalog.Entries[0]
	if entry.Module != store.SyncModProjects || entry.Count != 1 || entry.ID == "" {
		t.Fatal("本机副本范围不符")
	}
	input = map[string]any{"module": entry.Module, "key": entry.ID}
	const apply = "/sync/restore/local/apply"
	post(apply, 428)
	var local struct {
		Token string `json:"preview_token"`
	}
	if err = json.Unmarshal(post("/sync/restore/local/preview", 200), &local); err != nil || local.Token == "" {
		t.Fatal("缺少本机恢复确认", err)
	}
	input["preview_token"] = local.Token
	post(apply, 200)
	post(apply, 409)
	got, err = s.GetProject(p.ID)
	if err != nil || got.Name != p.Name || got.Description != p.Description || len(got.DefaultEnvVars) != 1 || got.DefaultEnvVars[0].Value != "local-secret" {
		t.Fatal("本机现场未还原", err)
	}
	if after, err := d.st.ListSyncCursors(store.SyncModProjects); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("本机恢复改写了云端游标", err)
	}
	if out, err := d.st.ListSyncOutbox(store.SyncModProjects); err != nil || len(out) != 1 || out[0].EntityID != p.ID || out[0].Deleted {
		t.Fatal("本机修改没有按原身份登记", err)
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 2 || offline.UploadedBytes != 0 {
		t.Fatal("恢复前未重新保护或写入了空桶", err)
	}

}

// TestProjectSnapshotReview 用 t（*testing.T）验证时间点与整机恢复共用预览。无返回值，来源替换、
// 未确认直接回滚或来源缺失仍能执行时失败。仅破坏本测试的内存对象，在恢复前还原原件。
func TestProjectSnapshotReview(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	d := newProjectsTestDevice(t, be, "时间点", map[string]bool{store.SyncModProjects: true})
	d.eng.UseDatasetBackend(be)
	s := d.st.ProjectsStore()
	d.eng.Register(modprojects.NewWithStore(s).SyncAdapter())
	p, err := s.CreateProject(modprojects.Project{Name: "原项目"})
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := d.eng.RunSync(ctx, []string{store.SyncModProjects}); err != nil || rep.Error != "" {
		t.Fatal(err, rep.Error)
	}
	points, err := d.eng.ListSnapshots(ctx, store.SyncModProjects)
	if err != nil || len(points) == 0 {
		t.Fatal("缺少项目时间点", err)
	}
	key := points[0].Key
	objects, err := be.List(ctx, "datasets/restore/v2/"+key+"/")
	if err != nil || len(objects) != 1 {
		t.Fatal("缺少完整原件", err)
	}
	original, err := be.Get(ctx, objects[0].Key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "仅本机存在"}); err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	d.eng.Mount(r)
	// request 使用 path、token（接口与凭据）和 want（HTTP 状态码），返回响应体。错误时直接中止测试。
	request := func(path, token string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(map[string]string{"key": key, "module": store.SyncModProjects, "preview_token": token})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/sync/"+path, bytes.NewReader(body)))
		if w.Code != want {
			t.Fatal("时间点响应错误", w.Code, want)
		}
		return w.Body.Bytes()
	}
	request("snapshots/restore", "", 428)
	var report struct {
		Token string `json:"preview_token"`
	}
	preview := request("restore/preview", "", 200)
	if json.Unmarshal(preview, &report) != nil || report.Token == "" || !bytes.Contains(preview, []byte(`"keep":1`)) {
		t.Fatal("未列出本机独有项")
	}
	if err = be.Put(ctx, objects[0].Key, []byte("damaged"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	request("snapshots/restore", report.Token, 409)
	request("restore/preview", "", 400)
	if err = be.Put(ctx, objects[0].Key, original, "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	if err = json.Unmarshal(request("restore/preview", "", 200), &report); err != nil {
		t.Fatal(err)
	}
	// 在所有者提交之后拒绝游标插入。仅给宿主测试库装配故障，验证真实路由不会经旧内核继续逐表重置。
	before, err := d.st.ListSyncOutbox(store.SyncModProjects)
	if err != nil || len(before) == 0 {
		t.Fatal("缺少受保护的本机编辑", err)
	}
	// 预览和提交间新增一台设备的日志。仅写入临时对象清单，不应解密、消费或推进这条未核对的日志。
	const late = "sync/projects/logs/late/00000001.enc"
	if err = be.Put(ctx, late, []byte("late"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	request("snapshots/restore", report.Token, 409)
	if after, err := d.st.ListSyncOutbox(store.SyncModProjects); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("日志变更后仍替换了本机队列", err)
	}
	if heads, err := d.st.ListSyncCursors(store.SyncModProjects); err != nil {
		t.Fatal(err)
	} else {
		for _, head := range heads {
			if head.RemoteDeviceID == "late" {
				t.Fatal("迟到日志被标记为已读")
			}
		}
	}
	if err = be.Delete(ctx, late); err != nil {
		t.Fatal(err)
	}
	report.Token = ""
	if err = json.Unmarshal(request("restore/preview", "", 200), &report); err != nil || report.Token == "" {
		t.Fatal("重新核对日志清单失败", err)
	}
	// 独立测试库中只在恢复阶段触发写入故障，无其他并发写入者。
	if _, err := d.st.DB().Exec("CREATE TRIGGER reject_heads BEFORE INSERT ON sync_cursors BEGIN SELECT RAISE(ABORT,'hidden-ledger-error'); END"); err != nil {
		t.Fatal(err)
	}
	failure := request("snapshots/restore", report.Token, 400)
	if bytes.Contains(failure, []byte("hidden-ledger-error")) || !bytes.Contains(failure, []byte("账本已回滚")) {
		t.Fatal("未准确报告账本回滚或泄露了底层错误")
	}
	if after, err := d.st.ListSyncOutbox(store.SyncModProjects); err != nil || !reflect.DeepEqual(after, before) {
		t.Fatal("游标故障时出站发生部分提交", err)
	}
	if _, err := d.st.DB().Exec("DROP TRIGGER reject_heads"); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(request("restore/preview", "", 200), &report); err != nil || report.Token == "" {
		t.Fatal("回滚后无法重新核对", err)
	}
	request("snapshots/restore", report.Token, 200)
	tasks, err := s.ListTasks(modprojects.TaskFilter{ProjectID: p.ID})
	if err != nil || len(tasks) != 1 {
		t.Fatal("时间点恢复误删本机任务", err)
	}
}

// TestProjectSelectiveRestore 接收 t（*testing.T）在独立设备核对三种来源，使用原有项目公开能力制造两个同范围候选。
// 无返回值。选择被替换、响应泄露正文、旧确认复用、父项被覆盖或同步进度被重设时失败。
func TestProjectSelectiveRestore(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	const mod = store.SyncModProjects
	d := newProjectsTestDevice(t, be, "局部恢复", map[string]bool{mod: true})
	d.eng.UseDatasetBackend(be)
	s := d.st.ProjectsStore()
	d.eng.Register(modprojects.NewWithStore(s).SyncAdapter())
	p, err := s.CreateProject(modprojects.Project{Name: "原项目"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "选中任务", Description: "禁止返回的正文"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := s.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "其他任务"})
	if err != nil {
		t.Fatal(err)
	}
	if rep, err := d.eng.RunSync(ctx, []string{mod}); err != nil || rep.Error != "" {
		t.Fatal("生成时间点失败", err)
	}
	points, err := d.eng.ListSnapshots(ctx, mod)
	if err != nil || len(points) == 0 {
		t.Fatal("缺少时间点", err)
	}
	archive, err := d.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	// 模拟已经接收了两条更新。父项的本机改名仍待上传，局部恢复不能清掉它，也不能把另一任务加入出站。
	p.Name = "保留本机父项"
	if _, err := s.UpdateProject(p.ID, *p); err != nil {
		t.Fatal(err)
	}
	for _, item := range []*modprojects.Task{task, other} {
		item.Title += "新版本"
		if _, err := s.SyncUpsertTask(*item); err != nil {
			t.Fatal(err)
		}
	}
	before, err := d.st.ListSyncCursors(mod)
	if err != nil {
		t.Fatal(err)
	}
	r := chi.NewRouter()
	d.eng.Mount(r)
	in := map[string]any{"key": points[0].Key, "module": mod}
	// post 按 path（相对路径）和 want（预期状态码）发送当前输入，返回响应字节。状态或脱敏错误时中止。
	post := func(path string, want int) []byte {
		t.Helper()
		body, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/sync/"+path, bytes.NewReader(body)))
		if w.Code != want || bytes.Contains(w.Body.Bytes(), []byte("禁止返回的正文")) {
			t.Fatal("响应状态或脱敏异常", path, w.Code, want)
		}
		return w.Body.Bytes()
	}
	// lookup 以 q（唯一标题）查找目标并返回选择引用。候选丢失、重复或缺少父项名称时失败。
	lookup := func(q string) string {
		t.Helper()
		in["query"] = q
		var page struct {
			Items []struct{ Ref, Parent string }
		}
		if json.Unmarshal(post("restore/selection/options", 200), &page) != nil || len(page.Items) != 1 || page.Items[0].Parent == "" || page.Items[0].Ref == "" {
			t.Fatal("候选项不符")
		}
		delete(in, "query")
		return page.Items[0].Ref
	}
	// preview 以 ref（选择引用）取得仅一条记录的确认。无确认或意外扩大范围时中止，不执行恢复。
	preview := func(ref string) {
		t.Helper()
		in["choice"] = ref
		var review struct {
			Token   string `json:"preview_token"`
			Modules []struct{ Records int }
		}
		if json.Unmarshal(post("restore/selection/preview", 200), &review) != nil || len(review.Modules) != 1 || review.Modules[0].Records != 1 || review.Token == "" {
			t.Fatal("确认范围有误")
		}
		in["preview_token"] = review.Token
	}
	const apply = "restore/selection/apply"
	first, second := lookup("选中任务"), lookup("其他任务")
	preview(first)
	post("snapshots/restore", 400)
	in["choice"] = second
	post(apply, 409)
	in["choice"] = first
	post(apply, 409)
	in = map[string]any{"key": archive["key"], "modules": []string{mod, store.SyncModPreferences}}
	post("restore/selection/options", 400)
	in["modules"] = []string{mod}
	preview(lookup("选中任务"))
	post(apply, 200)
	post(apply, 409)
	if got, err := s.GetTask(task.ID); err != nil || got.Title != "选中任务" {
		t.Fatal("所选任务未还原", err)
	}
	if got, err := s.GetTask(other.ID); err != nil || got.Title != other.Title {
		t.Fatal("其他任务被覆盖", err)
	}
	if got, err := s.GetProject(p.ID); err != nil || got.Name != p.Name {
		t.Fatal("父项目被覆盖", err)
	}
	if after, err := d.st.ListSyncCursors(mod); err != nil || !reflect.DeepEqual(before, after) {
		t.Fatal("局部恢复改写了游标", err)
	}
	out, err := d.st.ListSyncOutbox(mod)
	if err != nil || len(out) != 2 || out[0].EntityID != p.ID || out[1].EntityID != task.ID || out[1].Deleted {
		t.Fatal("父项未保留或局部出站身份错误", err)
	}
	// 切换为空后端，确认本机保护副本可以独立撤回这次任务修改。
	d.eng.UseDatasetBackend(syncer.NewMemoryBackend())
	list := httptest.NewRecorder()
	r.ServeHTTP(list, httptest.NewRequest(http.MethodGet, "/sync/restore/local?list=1", nil))
	var catalog struct{ Entries []struct{ ID string } }
	if list.Code != 200 || json.Unmarshal(list.Body.Bytes(), &catalog) != nil || len(catalog.Entries) != 1 {
		t.Fatal("成功提交应只生成一份保护副本")
	}
	in = map[string]any{"module": mod, "local": true, "key": catalog.Entries[0].ID}
	preview(lookup(task.Title))
	post(apply, 200)
	if got, err := s.GetTask(task.ID); err != nil || got.Title != task.Title {
		t.Fatal("本机副本未能还原所选任务", err)
	}
}
