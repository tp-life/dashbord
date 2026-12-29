// 设备回执只通过宿主同步和项目公开接口验证。测试直接操作内存对象后端，模拟旧端及丢失、损坏的回执。
package adapters_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectPeerEvidence 使用 t（*testing.T）管理两台开启同步的设备，无返回值。
// 验证回执加密、设备追赶、稳定轮次零上传和异常降级。任一旧设备缺失时不得将已知集合缩小。
func TestProjectPeerEvidence(t *testing.T) {
	ctx := t.Context()
	be := syncer.NewMemoryBackend()
	// 仅模拟本地公开协议。乙设备可保留不同步的实例，其他设备不能从业务快照推断乙可安全清理。
	var bound, indexOffline atomic.Bool
	// device 以 name（设备名）建立共用同一仓储实例的路由与同步适配器，返回设备与路由。配置错误终止测试。
	device := func(name string) (*testDevice, http.Handler) {
		d := newProjectsTestDevice(t, be, name, map[string]bool{store.SyncModProjects: true})
		cfg, err := d.st.GetSyncSettings()
		if err != nil {
			t.Fatal(err)
		}
		// 本用例按指定轮次交换回执并断言零上传。竞态检测下单轮可能超过内核五秒防抖窗口，
		// 只关闭临时设备的定时触发，保留出站登记、时钟和真实同步，避免后台轮次打乱证据顺序。
		d.st.SetSyncOutboxHook(nil)
		cfg.Enabled = true
		if _, err = d.st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
		d.eng.UseDatasetBackend(be)
		st := d.st.ProjectsStore()
		hooks := d.st.ProjectsStoreHooks()
		readIndex := hooks.OpenConflictsV1
		// 接收 ctx（查询上下文）和 summaries（是否读取摘要），返回原宿主结果或仅在乙设备模拟的索引故障。
		hooks.OpenConflictsV1 = func(ctx context.Context, summaries bool) ([]store.SyncConflict, error) {
			if name == "核对设备" && indexOffline.Load() {
				return nil, context.Canceled
			}
			return readIndex(ctx, summaries)
		}
		st.SetHooks(hooks)
		m := modprojects.NewWithStore(st)
		// 能力开关接收模块名，测试宿主全部启用，不产生错误。
		m.Broker = broker.New(func(string) bool { return true }, nil)
		// 模拟只读端口接收请求上下文、调用身份及消息，返回本机摘要或取消错误。仅乙设备报告关联。
		err = m.Broker.ProvideWithLocal("deploy", module.CapabilitySpec{ID: "deploy.project_impact.v1", Effect: "read", Visibility: "compiled_only"}, nil, func(ctx context.Context, _ broker.Caller, _ any) (any, error) {
			count := 0
			if name == "核对设备" && bound.Load() {
				count = 1
			}
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return json.Marshal(map[string]int{"version": 1, "instances": count, "running": 0, "unknown": 0, "jobs": 0})
		})
		if err != nil {
			t.Fatal(err)
		}
		d.eng.Register(m.SyncAdapter())
		r := chi.NewRouter()
		m.Mount(r)
		return d, r
	}
	a, router := device("发布设备")
	b, peerRouter := device("核对设备")
	// run 按序执行传入设备的项目同步，无返回值。内核错误与模块错误均失败。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if rep, err := d.eng.RunSync(ctx, []string{store.SyncModProjects}); err != nil || rep.Error != "" {
				t.Fatal(err, rep.Error)
			}
		}
	}
	// request 用 method、path（方法和相对路径）操作甲设备，返回响应体；任一接口未成功即中止测试。
	request := func(method, path string) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/"+path, nil))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	s := a.st.ProjectsStore()
	p, err := s.CreateProject(modprojects.Project{Name: "回执不得包含原文"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "内容不公开"})
	if err != nil {
		t.Fatal(err)
	}
	run(a, b)
	q := url.Values{"project_id": {p.ID}, "expected_updated_at": {task.UpdatedAt.Format(time.RFC3339Nano)}}
	request(http.MethodPost, "tasks/"+task.ID+"/recycle?"+q.Encode())
	var bin struct {
		Items []struct{ Lifecycle struct{ Batch string } }
	}
	if err = json.Unmarshal(request(http.MethodGet, p.ID+"/recycle"), &bin); err != nil || len(bin.Items) != 1 {
		t.Fatal("回收项缺失", err)
	}
	query := url.Values{"kind": {"task"}, "id": {task.ID}, "batch": {bin.Items[0].Lifecycle.Batch}}
	// check 无参数，返回项目清理阻塞原因。接口不识别或缺失结果时失败。
	check := func() []string {
		t.Helper()
		var report struct{ Blockers []string }
		if err := json.Unmarshal(request(http.MethodGet, p.ID+"/recycle/cleanup?"+query.Encode()), &report); err != nil || report.Blockers == nil {
			t.Fatal("无法读取预检", err)
		}
		return report.Blockers
	}
	run(a)
	if reasons := check(); !slices.Contains(reasons, "lag") || !slices.Contains(reasons, "diverged") {
		t.Fatal("未识别离线设备", reasons)
	}
	run(b, a)
	if reasons := check(); len(reasons) > 0 {
		t.Fatal("双端回执未收敛", reasons)
	}
	// 乙端内容不变但新增未解决冲突，必须撤下该项目的旧回执。甲端不能继续使用此前的清理许可。
	conflict := store.SyncConflict{ID: "peer-unresolved", Module: store.SyncModProjects, EntityType: "task", EntityID: task.ID, Kind: "edit_conflict"}
	if err = b.st.AddSyncConflict(conflict); err != nil {
		t.Fatal(err)
	}
	run(b, a)
	if reasons := check(); !slices.Contains(reasons, "diverged") {
		t.Fatal("乙端存在冲突仍批准清理", reasons)
	}
	if err = b.st.ResolveSyncConflict(conflict.ID); err != nil {
		t.Fatal(err)
	}
	run(b, a)
	if reasons := check(); len(reasons) > 0 {
		t.Fatal("冲突处理后未重新发布回执", reasons)
	}
	// 生成失败后仍可连接对象后端时，应撤回旧回执；设备恢复后必须能覆盖空声明。
	indexOffline.Store(true)
	run(b, a)
	if reasons := check(); !slices.Contains(reasons, "unknown_devices") {
		t.Fatal("索引不可读却沿用旧清理许可", reasons)
	}
	indexOffline.Store(false)
	run(b, a)
	if reasons := check(); len(reasons) > 0 {
		t.Fatal("索引恢复后无法替换空声明", reasons)
	}
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("回执重复上传", be.UploadedBytes)
	}
	peers, err := be.List(ctx, "datasets/peers/v1/projects/")
	if err != nil || len(peers) != 2 {
		t.Fatal("设备数错误", len(peers), err)
	}
	// 选取甲设备的回执。乙只拉取过数据，可能没有独立的日志，不能依赖后端列举顺序。
	cfg, err := a.st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	key := "datasets/peers/v1/projects/" + cfg.DeviceID + ".enc"
	body, err := be.Get(ctx, key)
	if err != nil || bytes.Contains(body, []byte(p.ID)) || bytes.Contains(body, []byte(p.Name)) || json.Valid(body) {
		t.Fatal("回执不是密文", err)
	}
	// 仅有旧前缀日志的写入者必须计入检查。临时对象只供列举，后续同步不消费它。
	legacy := "sync/projects/logs/legacy/00000001.enc"
	if err = be.Put(ctx, legacy, []byte("legacy"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	if reasons := check(); !slices.Contains(reasons, "upgrade") {
		t.Fatal("遗漏旧前缀设备", reasons)
	}
	if err = be.Delete(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	if err = be.Delete(ctx, key); err != nil {
		t.Fatal(err)
	}
	if reasons := check(); !slices.Contains(reasons, "upgrade") {
		t.Fatal("漏掉旧设备", reasons)
	}
	if err = be.Put(ctx, key, []byte("invalid"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	if reasons := check(); !slices.Contains(reasons, "unknown_devices") {
		t.Fatal("错误接受损坏回执", reasons)
	}

	// 恢复有效回执，再用同一轮预检检查确认摘要、重复提交和云端旧备份的重入保护。
	if err = be.Put(ctx, key, body, "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	archive, err := a.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	var preview struct{ Confirmation string }
	path := p.ID + "/recycle/cleanup"
	if err = json.Unmarshal(request(http.MethodGet, path+"?"+query.Encode()), &preview); err != nil || preview.Confirmation == "" {
		t.Fatal("缺少清理确认", err)
	}
	// submit 接收确认摘要与预期状态，向甲设备发起一次清理，无返回值。重复请求不能再删除或重复登记。
	submit := func(token string, status int) {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"kind": "task", "id": task.ID, "batch": query.Get("batch"), "confirmation": token})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+path, bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	submit("过期", 409)
	submit(preview.Confirmation, 200)
	submit(preview.Confirmation, 409)
	run(a, b)
	objects, err := be.List(ctx, "datasets/baselines/v1/projects/")
	if err != nil || len(objects) != 1 {
		t.Fatal("缺少独立清理基线", err)
	}
	sealed, err := be.Get(ctx, objects[0].Key)
	if err != nil || json.Valid(sealed) || bytes.Contains(sealed, []byte(task.ID)) {
		t.Fatal("基线未加密", err)
	}
	// 丙没有同步记录。旧整机备份仍在，但预览必须拒绝签发令牌，而且预览本身不能写入本机。
	c, _ := device("重入设备")
	restore := chi.NewRouter()
	c.eng.Mount(restore)
	raw, err := json.Marshal(map[string]any{"key": archive["key"], "modules": []string{store.SyncModProjects}})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	restore.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/sync/restore/preview", bytes.NewReader(raw)))
	var report struct {
		Token string `json:"preview_token"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Token != "" || !bytes.Contains(w.Body.Bytes(), []byte("删除基线")) {
		t.Fatal("旧备份绕过清理保护", w.Code, w.Body.String())
	}
	reader := modprojects.NewProjectsAdapter(c.st.ProjectsStore())
	if v, err := reader.ExportEntity(ctx, "task_deletion", task.ID, syncer.ExportOpts{}); err != nil || v != nil {
		t.Fatal("预览改写了设备", err)
	}
	run(c, a, b)
	for _, d := range []*testDevice{a, b, c} {
		ad := modprojects.NewProjectsAdapter(d.st.ProjectsStore())
		if v, err := ad.ExportEntity(ctx, "task", task.ID, syncer.ExportOpts{}); err != nil || v != nil {
			t.Fatal("任务重新出现", err)
		}
		if v, err := ad.ExportEntity(ctx, "task_deletion", task.ID, syncer.ExportOpts{}); err != nil || v == nil {
			t.Fatal("未保留基线", err)
		}
	}
	be.ResetStats()
	run(a, b, c)
	if be.UploadedBytes != 0 {
		t.Fatal("清理收敛后仍在上传", be.UploadedBytes)
	}

	// 复用已收敛的设备和单项基线。再回收整批项目，确认另一设备的本机部署会阻止删除。
	stone, err := s.CreateMilestone(modprojects.Milestone{ProjectID: p.ID, Title: "整批回收"})
	if err != nil {
		t.Fatal(err)
	}
	child, err := s.CreateTask(modprojects.Task{ProjectID: p.ID, Title: "保持归属", MilestoneID: stone.ID})
	if err != nil {
		t.Fatal(err)
	}
	run(a, b, c)
	var batch struct{ Token, Batch string }
	if err = json.Unmarshal(request(http.MethodGet, p.ID+"/recycle/preview"), &batch); err != nil || batch.Token == "" {
		t.Fatal("缺少项目预览", err)
	}
	// post 接收 endpoint（相对路径）和 fields（请求字段），无返回值。只操作甲设备，写入错误终止测试。
	post := func(endpoint string, fields map[string]string) {
		t.Helper()
		raw, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+endpoint, bytes.NewReader(raw)))
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	post(p.ID+"/recycle/project", map[string]string{"action": "recycle", "token": batch.Token})
	if err = json.Unmarshal(request(http.MethodGet, p.ID+"/recycle/preview"), &batch); err != nil || batch.Batch == "" {
		t.Fatal("缺少项目回收批次", err)
	}
	query = url.Values{"kind": {"project"}, "id": {p.ID}, "batch": {batch.Batch}}
	bound.Store(true)
	run(a, b, c, a)
	if reasons := check(); !slices.Contains(reasons, "peer_deployment") {
		t.Fatal("未阻止其他设备仍有关联的清理", reasons)
	}
	bound.Store(false)
	run(b, c, a)
	var whole struct {
		Confirmation                string
		Affected, Tasks, Milestones int
		Blockers                    []string
	}
	if err = json.Unmarshal(request(http.MethodGet, path+"?"+query.Encode()), &whole); err != nil || whole.Confirmation == "" || whole.Tasks != 1 || whole.Milestones != 1 || whole.Affected != 3 {
		t.Fatal("项目范围不符", whole.Blockers, err)
	}
	post(path, map[string]string{"kind": "project", "id": p.ID, "batch": batch.Batch, "confirmation": whole.Confirmation})
	pending, err := a.st.ListSyncOutbox(store.SyncModProjects)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"project": p.ID, "milestone": stone.ID, "task": child.ID}
	for _, row := range pending {
		if !row.Deleted || want[row.EntityType] != row.EntityID {
			t.Fatal("墓碑类型或标识错误", row.EntityType)
		}
		delete(want, row.EntityType)
	}
	if len(want) > 0 {
		t.Fatal("整批清理遗漏墓碑", want)
	}
	run(a, b, c)
	fresh, _ := device("清理后新接入")
	run(fresh, a, b, c)
	for _, d := range []*testDevice{a, b, c, fresh} {
		ad := modprojects.NewProjectsAdapter(d.st.ProjectsStore())
		for kind, id := range map[string]string{"project": p.ID, "milestone": stone.ID, "task": child.ID, "project_deletion": p.ID, "task_deletion": task.ID} {
			rec, err := ad.ExportEntity(ctx, kind, id, syncer.ExportOpts{})
			if err != nil || (rec != nil) != (kind == "project_deletion" || kind == "task_deletion") {
				t.Fatal("整批清理后身份错误", kind, err)
			}
		}
	}
	be.ResetStats()
	run(a, b, c, fresh)
	if be.UploadedBytes != 0 {
		t.Fatal("整批清理收敛后仍有上传", be.UploadedBytes)
	}
	// 沿用已登记的设备集合。回调无参数和返回值，依次推进四台设备的真实同步，任一同步错误由 run 终止测试。
	exerciseGroupCleanup(t, router, peerRouter, func() { run(a, b, c, fresh, a) })
	be.ResetStats()
	run(a, b, c, fresh)
	if be.UploadedBytes != 0 {
		t.Fatal("组清理后重复上传", be.UploadedBytes)
	}

}

// exerciseGroupCleanup 接收 t（*testing.T）、left 和 right（两台设备的公开路由）、syncAll（同步所有已知设备）。
// 无返回值。仅通过 HTTP 约定检查成员保留、组凭证与设备收敛，任何请求失败均终止测试。
func exerciseGroupCleanup(t *testing.T, left, right http.Handler, syncAll func()) {
	t.Helper()
	// call 接收端点 h、相对路径 path、可选请求体 body 和响应目标 out，失败终止，无返回值。
	call := func(h http.Handler, path string, body any, out any) {
		t.Helper()
		method := http.MethodGet
		if body != nil {
			method = http.MethodPost
		}
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, bytes.NewReader(data)))
		if w.Code < 200 || w.Code >= 300 || (out != nil && json.Unmarshal(w.Body.Bytes(), out) != nil) {
			t.Fatal(path, w.Code, w.Body.String())
		}
	}
	const groups = "/projects-hub/groups"
	var project, group struct{ ID string }
	call(left, "/projects", map[string]string{"name": "清理组后保留项目"}, &project)
	call(left, groups, map[string]string{"action": "create", "name": "设备协作"}, &group)
	// 只读当前设备的目录，不将本机编辑时间当作跨端版本。每轮使用全新的响应，避免复用已解绑字段。
	type catalog struct {
		Groups []struct {
			ID      string
			Updated string                 `json:"updated_at"`
			Life    struct{ Batch string } `json:"lifecycle"`
		}
		Members []struct {
			ID      string `json:"project_id"`
			Group   string `json:"group_id"`
			Updated string `json:"updated_at"`
		}
	}
	var initial catalog
	call(left, groups, nil, &initial)
	if len(initial.Groups) != 1 || len(initial.Members) != 1 || initial.Members[0].ID != project.ID {
		t.Fatal("项目目录不完整")
	}
	call(left, groups, map[string]string{"action": "assign", "project_id": project.ID, "id": group.ID, "expected": initial.Members[0].Updated, "target_version": initial.Groups[0].Updated}, nil)
	call(left, groups, map[string]string{"action": "dissolve", "id": group.ID, "expected": initial.Groups[0].Updated}, nil)
	syncAll()
	var remote catalog
	call(right, groups, nil, &remote)
	if len(remote.Groups) != 1 || len(remote.Members) != 1 || remote.Members[0].Group != group.ID {
		t.Fatal("解散组未保留成员")
	}
	batch := remote.Groups[0].Life.Batch
	path := groups + "/" + group.ID + "/cleanup"
	q := url.Values{"id": {group.ID}, "kind": {"group"}, "batch": {batch}}
	var report struct {
		Confirmation string
		Detach       int
		Blockers     []string
	}
	call(left, path+"?"+q.Encode(), nil, &report)
	if report.Confirmation == "" || report.Detach != 1 {
		t.Fatal("组回执未收敛", report.Blockers)
	}
	call(left, path, map[string]string{"kind": "group", "id": group.ID, "batch": batch, "confirmation": report.Confirmation}, nil)
	syncAll()
	for _, h := range []http.Handler{left, right} {
		var end catalog
		call(h, groups, nil, &end)
		if len(end.Groups) != 0 || len(end.Members) != 1 || end.Members[0].ID != project.ID || end.Members[0].Group != "" {
			t.Fatal("清理组后项目丢失或原关联残留")
		}
	}
}
