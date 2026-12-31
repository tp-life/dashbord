// 本文件只通过项目公开路由和同步适配器验证版本计划，不读取模块私有表或访问真实远端。
package adapters_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"

	"dashbord/internal/store"
	modprojects "dashbord/modules/projects"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectsReleasePlansRoundTrip 使用 t（*testing.T）验证同输入收敛、不同说明共存、备份还原与墓碑。
// 无返回值。任何路径泄露、合入触发 Git 写操作、缺项或同步回环均视为失败。
func TestProjectsReleasePlansRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "Mac-A", mods)
	b := newProjectsTestDevice(t, be, "Linux-B", mods)
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	// git 在 dir（string，临时目录）执行 args（...string），返回去除换行的输出，命令异常时失败。
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Git 测试失败 %s %v", out, err)
		}
		return strings.TrimSpace(string(out))
	}
	// 配置临时仓库 dir（string）的测试身份，无返回值，写入失败由 git 终止测试。
	// 发布接口另起 Git 进程创建附注标签，无法继承单次命令的 -c 参数。克隆也不会复制源仓库的本地配置。
	setIdentity := func(dir string) {
		t.Helper()
		git(dir, "config", "--local", "user.name", "fixture")
		git(dir, "config", "--local", "user.email", "fixture@example.invalid")
	}
	da, db := t.TempDir(), t.TempDir()
	git(da, "init", "-b", "main")
	setIdentity(da)
	git(da, "commit", "--allow-empty", "-m", "初始")
	git(db, "clone", da, ".")
	setIdentity(db)
	git(db, "remote", "remove", "origin")
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "版本计划", LocalDir: da})
	if err != nil {
		t.Fatal(err)
	}
	// syncAll 顺序同步 devices（...*testDevice），无返回值，任意同步错误均终止。
	syncAll := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if _, err := d.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	syncAll(a, b)
	if _, err := b.st.ProjectsStore().BindProjectLocal(p.ID, db, "", ""); err != nil {
		t.Fatal(err)
	}
	// submit 在 d（*testDevice）上模拟用户确认 version 和 notes（string），无返回值，预览或提交失败即终止。
	submit := func(d *testDevice, version, notes string) {
		t.Helper()
		router := chi.NewRouter()
		modprojects.NewWithStore(d.st.ProjectsStore()).Mount(router)
		path := "/projects-hub/" + p.ID + "/release"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		var preview modprojects.ReleasePlan
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil {
			t.Fatal(w.Body.String())
		}
		body, err := json.Marshal(map[string]any{"version": version, "notes": notes, "sha": preview.HeadSHA, "head_sha": preview.HeadSHA, "target": preview.Target, "source_key": preview.Source})
		if err != nil {
			t.Fatal(err)
		}
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path+"/v2", bytes.NewReader(body)))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
			t.Fatal(w.Body.String())
		}
	}
	// check 通过 d（*testDevice）的公开适配器核对 want（int）条记录，返回全量快照，身份、内容或隐私不一致时失败。
	check := func(d *testDevice, want int) []syncer.ChangeRecord {
		t.Helper()
		ad := modprojects.NewProjectsAdapter(d.st.ProjectsStore())
		all, err := ad.ExportAll(t.Context(), syncer.ExportOpts{})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, rec := range all {
			if rec.EntityType != "release_plan" {
				continue
			}
			one, err := ad.ExportEntity(t.Context(), rec.EntityType, rec.EntityID, syncer.ExportOpts{})
			if err != nil || one == nil || one.Hash != rec.Hash || !bytes.Equal(one.Payload, rec.Payload) {
				t.Fatal("单条导出不一致", err)
			}
			for _, private := range []string{da, db, "source_key", "needs_outbox", "local_tag", "platform"} {
				if strings.Contains(string(rec.Payload), private) {
					t.Fatal("设备状态进入快照", private)
				}
			}
			n++
		}
		if n != want {
			t.Fatalf("计划数 %d，预期 %d", n, want)
		}
		return all
	}
	submit(a, "v1.0.0", "相同计划")
	submit(b, "v1.0.0", "相同计划")
	submit(a, "v1.1.0", "甲的说明")
	submit(b, "v1.1.0", "乙的说明")
	submit(a, "v1.2.0", "仅在甲执行")
	syncAll(a, b, a, b)
	records := check(a, 4)
	check(b, 4)
	if git(db, "tag", "--list", "v1.2.0") != "" {
		t.Fatal("同步触发本机执行")
	}
	be.ResetStats()
	syncAll(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("发生上传回环", be.UploadedBytes)
	}
	c := newProjectsTestDevice(t, be, "C", mods)
	if _, err := modprojects.NewProjectsAdapter(c.st.ProjectsStore()).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	check(c, 4)
	backup, err := a.eng.CreateDeviceBackup(t.Context(), true)
	if err != nil {
		t.Fatal(err)
	}
	d := newProjectsTestDevice(t, be, "D", mods)
	if _, err := d.eng.RestoreDeviceBackup(t.Context(), backup["key"].(string), []string{store.SyncModProjects}); err != nil {
		t.Fatal(err)
	}
	check(d, 4)
	if err := b.st.ProjectsStore().DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	syncAll(b, a)
	check(a, 0)
	check(b, 0)
	if git(da, "tag", "--list", "v1.2.0") == "" {
		t.Fatal("删除计划错误移除了本机标签")
	}
}
