// 宿主只装配项目贡献的偏好集合，不依赖其他业务模块、测试工具或运行实例。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/crypto"
	wbsync "github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
	"dashbord/modules/projects"
)

// listViewDevice 独占本机数据库、加密密钥与偏好通道，设备间仅共享模拟后端。
type listViewDevice struct {
	router   http.Handler
	engine   *syncer.Engine
	projects *projects.Store
}

// listViewRecord 只读取同步验收需要的响应字段。版本号是各设备独立的并发令牌。
type listViewRecord struct {
	ID       string `json:"id"`
	Revision string `json:"revision"`
	View     struct {
		Name string `json:"name"`
	} `json:"view"`
}

// newViewDevice 接收 t（测试上下文）、be（内存后端）、name（设备名）及 withProjects（启用项目通道），返回独立设备。初始化失败终止用例。
// 迁移和配置均在启动同步之前串行完成，使用正式模块声明，避免测试复制业务表。
func newViewDevice(t *testing.T, be wbsync.Backend, name string, withProjects bool) *listViewDevice {
	t.Helper()
	dir := t.TempDir()
	key, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), key)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	wb, err := st.WorkbenchStore()
	if err != nil {
		t.Fatal(err)
	}
	m := projects.NewWithStore(st.ProjectsStore())
	if err = wb.MigrateModule(m.ID(), m.Migrations()); err != nil {
		t.Fatal(err)
	}
	cfg, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DeviceName, cfg.Endpoint, cfg.Bucket = name, "https://mock.r2.example", "project-views"
	cfg.AccessKey, cfg.SecretKey, cfg.Passphrase = "ak", "sk", "test-passphrase-123"
	cfg.Modules = map[string]bool{store.SyncModPreferences: true, store.SyncModProjects: withProjects}
	if _, err = st.SaveSyncSettings(cfg); err != nil {
		t.Fatal(err)
	}
	eng := syncer.New(st, dir)
	eng.BackendOverride = be
	eng.KDFMinIters = 1000
	eng.Register(wbsync.NewPreferencesAdapter(st.RecordSyncChange, m.PrefSpecs()...))
	if withProjects {
		meta := m.SyncMeta()
		eng.RegisterModule(m.SyncAdapter(), &meta, m.SyncRefreshEvents())
	}
	r := chi.NewRouter()
	m.Mount(r)
	return &listViewDevice{router: r, engine: eng, projects: m.Store()}
}

// records 接收 t（测试上下文），返回按稳定标识索引的视图。请求或解析失败直接报告测试错误。
func (d *listViewDevice) records(t *testing.T) map[string]listViewRecord {
	t.Helper()
	w := httptest.NewRecorder()
	d.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/list-views", nil))
	var list struct {
		Items []listViewRecord `json:"items"`
	}
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil {
		t.Fatalf("目录读取失败 %s", w.Body.String())
	}
	out := map[string]listViewRecord{}
	for _, v := range list.Items {
		out[v.ID] = v
	}
	return out
}

// change 接收 t（测试上下文）、action（意图）、id（稳定标识）、name（名称），无返回值。版本从当前设备读取，写入失败终止用例。
func (d *listViewDevice) change(t *testing.T, action, id, name string) {
	t.Helper()
	cmd := map[string]any{"id": id, "action": action}
	if action != "create" {
		cmd["expected"] = d.records(t)[id].Revision
	}
	if action != "delete" {
		cmd["view"] = map[string]any{"name": name, "schema": 1, "layout": "cards", "sort": "activity", "source": "any", "run": "any", "platform": "", "group": "*", "archived": false, "width": 300, "flags": []string{}, "tags": []string{}, "hidden": []string{"task"}}
	}
	body, err := json.Marshal(cmd)
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/projects-hub/list-views", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	d.router.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatalf("视图写入失败 %d %s", w.Code, w.Body.String())
	}
}

// syncViewDevices 接收 t（测试上下文）与 devices（依次联网的设备），无返回值。按固定顺序模拟离线后上线，同步失败立即报告。
func syncViewDevices(t *testing.T, devices ...*listViewDevice) {
	t.Helper()
	for _, d := range devices {
		if _, err := d.engine.RunSync(t.Context(), nil); err != nil {
			t.Fatal(err)
		}
	}
}

// TestProjectListViewPreferences 接收 t（测试上下文），无返回值。同名独立创建、并发覆盖、删除传播、零上传及整机恢复异常均导致失败。
func TestProjectListViewPreferences(t *testing.T) {
	be := wbsync.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", false), newViewDevice(t, be, "B", false)
	x, y := uuid.NewString(), uuid.NewString()
	a.change(t, "create", x, "重点")
	b.change(t, "create", y, "重点")
	syncViewDevices(t, a, b, a, b)
	if len(a.records(t)) != 2 || len(b.records(t)) != 2 {
		t.Fatal("同名视图被合并")
	}
	a.change(t, "replace", x, "本机")
	b.change(t, "replace", x, "异地")
	syncViewDevices(t, a, b, a, b)
	name := a.records(t)[x].View.Name
	if name != b.records(t)[x].View.Name || name != "本机" && name != "异地" {
		t.Fatal("同一视图并发更新未收敛")
	}
	b.change(t, "delete", y, "")
	syncViewDevices(t, b, a, b)
	if len(a.records(t)) != 1 || a.records(t)[x].View.Name != name {
		t.Fatal("删除波及其他视图")
	}
	be.ResetStats()
	syncViewDevices(t, a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("收敛后仍上传 %d 字节", be.UploadedBytes)
	}
	backup, err := a.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", false)
	if _, err = c.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	if got := c.records(t); len(got) != 1 || got[x].View.Name != name {
		t.Fatal("整机备份未还原视图")
	}
}

// setStage 接收 t（测试上下文）、id（项目标识）与 action（阶段变更），无返回值。用所在设备当前版本发起用户操作，失败终止用例。
func (d *listViewDevice) setStage(t *testing.T, id, action string) {
	t.Helper()
	p, err := d.projects.GetProject(id)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(map[string]any{"expected_updated_at": p.UpdatedAt, "action": action})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/projects-hub/"+id+"/stage", bytes.NewReader(raw))
	r.Header.Set("Content-Type", "application/json")
	d.router.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("阶段更新失败 %s", w.Body.String())
	}
}

// TestProjectStageSync 接收 t（测试上下文），无返回值。双向改动未合并、阶段丢失、收敛重发或整机恢复不完整时失败。
func TestProjectStageSync(t *testing.T) {
	be := wbsync.NewMemoryBackend()
	a, b := newViewDevice(t, be, "A", true), newViewDevice(t, be, "B", true)
	p, err := a.projects.CreateProject(projects.Project{Name: "阶段", Kind: projects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	a.setStage(t, p.ID, "development")
	syncViewDevices(t, a, b, a)
	// 两台设备离线分别暂停和编辑说明。阶段与说明独立，不能让其中任何一次写入吞掉另一端的事实。
	b.setStage(t, p.ID, "pause")
	text := "离线说明"
	if _, err = a.projects.UpdateProjectMeta(p.ID, projects.ProjectMeta{Description: &text}); err != nil {
		t.Fatal(err)
	}
	syncViewDevices(t, a, b, a, b)
	for _, d := range []*listViewDevice{a, b} {
		got, err := d.projects.GetProject(p.ID)
		if err != nil || got.Stage != "paused:development" || got.Description != text {
			t.Fatalf("离线编辑未合并 %v", err)
		}
	}
	a.setStage(t, p.ID, "resume")
	syncViewDevices(t, a, b, a)
	be.ResetStats()
	syncViewDevices(t, b, a)
	if be.UploadedBytes != 0 {
		t.Fatalf("阶段收敛后仍上传 %d 字节", be.UploadedBytes)
	}
	backup, err := b.engine.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	c := newViewDevice(t, be, "C", true)
	if _, err = c.engine.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	got, err := c.projects.GetProject(p.ID)
	if err != nil || got.Stage != "development" || got.Description != text {
		t.Fatalf("整机恢复阶段错误 %v", err)
	}
}
