// 项目路径验收使用隔离数据库与本机临时目录。通过探测回调控制写入次序，不依赖计时或外部部署服务。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestLocalBindingDuringDetection 接收 t（*testing.T，临时工作台），无返回值。
// 模拟旧窗口正在探测路径时另一窗口先提交。占用覆盖、计划变化或本机目录进入出站均失败。
func TestLocalBindingDuringDetection(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	owner, err := st.CreateProject(Project{Name: "先提交", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "旧窗口", Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: other.ID, Title: "原任务"})
	if err != nil {
		t.Fatal(err)
	}
	other, err = st.GetProject(other.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	checked, err := st.checkLocalPath(other.ID, dir)
	if err != nil {
		t.Fatal(err)
	}
	mod := NewWithStore(st)
	// 接收 path（string，正在探测的路径），在旧窗口写入前完成另一次真实绑定，返回示例探测结果或错误。
	mod.DetectPath = func(path string) (LocalDetectInfo, error) {
		if _, err := st.BindProjectLocal(owner.ID, path, "", ""); err != nil {
			t.Fatal(err)
		}
		return LocalDetectInfo{BuildCommand: "unused"}, nil
	}
	router := chi.NewRouter()
	mod.Mount(router)
	raw, err := json.Marshal(map[string]any{"local_dir": dir, "expected_updated_at": other.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	res := httptest.NewRecorder()
	router.ServeHTTP(res, httptest.NewRequest(http.MethodPost, "/projects-hub/"+other.ID+"/bind-local", bytes.NewReader(raw)))
	if res.Code != http.StatusConflict || !bytes.Contains(res.Body.Bytes(), []byte("先提交")) {
		t.Fatalf("未告知占用项目，状态 %d", res.Code)
	}
	// 预检后、事务开启前多出的候选路径可能是别名。用旧集合复核必须失败，先关闭事务再进行后续单连接读取。
	tx, err := st.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	err = verifyLocalPaths(tx, other.ID, checked)
	if rollbackErr := tx.Rollback(); rollbackErr != nil || !errors.Is(err, repository.ErrBindingChanged) {
		t.Fatal("旧路径集合仍可写入", err, rollbackErr)
	}
	current, err := st.GetProject(other.ID)
	if err != nil || current.LocalDir != "" || !current.UpdatedAt.Equal(other.UpdatedAt) || current.BuildCommand != other.BuildCommand {
		t.Fatal("冲突后改变了原项目", err)
	}
	saved, err := st.GetTask(task.ID)
	if err != nil || saved.ProjectID != other.ID || !saved.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatal("原任务丢失或被修改", err)
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 0 {
		t.Fatal("仅本机路径变化产生了出站记录", err)
	}
	record, err := NewProjectsAdapter(st).ExportEntity(t.Context(), "project", owner.ID, syncer.ExportOpts{})
	if err != nil || record == nil || bytes.Contains(record.Payload, []byte(dir)) {
		t.Fatal("本机路径进入了同步载荷", err)
	}
}

// TestLocalBindingAlias 接收 t（*testing.T，临时工作台），无返回值。无法创建符号链接时跳过。
// 绑定同一路径的别名不能抢占其他项目，原项目自身重新选择应当允许。
func TestLocalBindingAlias(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skip(err)
	}
	p, err := st.CreateProject(Project{Name: "原项目", Kind: ProjectKindCode, LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.checkLocalPath(p.ID, alias); err != nil {
		t.Fatal(err)
	}
	var owner *localPathOwner
	if _, err := st.checkLocalPath("other", alias); !errors.As(err, &owner) || owner.name != p.Name {
		t.Fatal("未识别同一路径的别名", err)
	}
}

// TestLocalImportPreview 接收 t（*testing.T，临时工作台），无返回值。
// 无提供者时核对目录和单文件建议，拒绝混用递归扫描，确保所有预览均不创建项目或登记出站。
func TestLocalImportPreview(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	mod := NewWithStore(st)
	router := chi.NewRouter()
	mod.Mount(router)
	dir := t.TempDir()
	file := filepath.Join(dir, "sample")
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// 接收 path、root（string，预览和扫描输入）与 status（int，预期响应），返回建议对象，异常响应立即失败。
	read := func(path, root string, status int) LocalDetectInfo {
		t.Helper()
		raw, err := json.Marshal(map[string]string{"mode": "preview", "path": path, "root": root})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/scan", bytes.NewReader(raw)))
		if w.Code != status {
			t.Fatalf("预览状态 %d，预期 %d", w.Code, status)
		}
		var info LocalDetectInfo
		if status == http.StatusOK {
			if err := json.Unmarshal(w.Body.Bytes(), &info); err != nil {
				t.Fatal(err)
			}
		}
		return info
	}
	read(dir, dir, http.StatusBadRequest)
	read(filepath.Join(dir, "missing"), "", http.StatusBadRequest)
	if info := read(dir, "", http.StatusOK); info.ServiceType != "script" || len(info.ArtifactMappings) != 1 {
		t.Fatal("目录默认建议错误")
	}
	if info := read(file, "", http.StatusOK); info.Name != "sample" || info.ServiceType != "binary" || info.DefaultExecStart != "./sample" {
		t.Fatal("单文件默认建议错误")
	}
	// 接收 path（string，目标路径），模拟可选能力返回配置，验证项目使用自己的探测端口，无错误。
	mod.DetectPath = func(path string) (LocalDetectInfo, error) {
		return LocalDetectInfo{Name: filepath.Base(path), Framework: "示例", ServiceType: "frontend"}, nil
	}
	if info := read(dir, "", http.StatusOK); info.Framework != "示例" || info.ServiceType != "frontend" {
		t.Fatal("已提供的探测结果被忽略")
	}
	if projects, err := st.ListProjects(); err != nil || len(projects) != 0 {
		t.Fatal("预览意外创建了项目", err)
	}
	if changes, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(changes) != 0 {
		t.Fatal("预览意外写入出站", err)
	}
}
