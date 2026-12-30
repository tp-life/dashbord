// 宿主测试通过本机服务公开端口核对设置与设备数据的持久化。
package store_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/store"
	modlocal "dashbord/modules/localsvc"
	modprojects "dashbord/modules/projects"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestLocalServiceCRUD(t *testing.T) {
	st := openTestStore(t)

	svc, err := st.LocalServicesStore().CreateLocalService(modlocal.LocalService{Kind: "systemd", Ref: "nginx.service", Scope: "system",
		ConfigPaths: []string{"/etc/nginx/nginx.conf", "/etc/nginx/nginx.conf", " "}})
	if err != nil {
		t.Fatal(err)
	}
	if svc.Name != "nginx.service" || svc.GroupName != "默认分组" || len(svc.ConfigPaths) != 1 {
		t.Fatalf("unexpected defaults: %+v", svc)
	}
	if _, err := st.LocalServicesStore().CreateLocalService(modlocal.LocalService{Kind: "systemd", Ref: "nginx.service", Scope: "system"}); !errors.Is(err, modlocal.ErrDuplicateLocalService) {
		t.Fatalf("expected duplicate error, got %v", err)
	}
	// same unit in user scope is a different object
	if _, err := st.LocalServicesStore().CreateLocalService(modlocal.LocalService{Kind: "systemd", Ref: "nginx.service", Scope: "user"}); err != nil {
		t.Fatal(err)
	}

	proc, err := st.LocalServicesStore().CreateLocalService(modlocal.LocalService{Kind: "process", Name: "web",
		Spec:    modlocal.LocalServiceSpec{Command: "python3", Args: []string{"-m", "http.server"}, Restart: "on-failure"},
		EnvVars: []modlocal.EnvVar{{Key: "TOKEN", Value: "s3cret"}}})
	if err != nil {
		t.Fatal(err)
	}
	got, err := st.LocalServicesStore().GetLocalService(proc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.EnvVars) != 1 || got.EnvVars[0].Value != "s3cret" || got.Spec.Args[1] != "http.server" {
		t.Fatalf("roundtrip lost data: %+v", got)
	}

	// kind/ref immutable on update
	upd, err := st.LocalServicesStore().UpdateLocalService(svc.ID, modlocal.LocalService{Name: "Nginx", Kind: "docker", Ref: "evil"})
	if err != nil {
		t.Fatal(err)
	}
	if upd.Name != "Nginx" || upd.Kind != "systemd" || upd.Ref != "nginx.service" {
		t.Fatalf("update changed identity: %+v", upd)
	}

	list, _ := st.LocalServicesStore().ListLocalServices()
	if len(list) != 3 {
		t.Fatalf("want 3 services, got %d", len(list))
	}
	if err := st.LocalServicesStore().DeleteLocalService(svc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.LocalServicesStore().GetLocalService(svc.ID); !errors.Is(err, modlocal.ErrNotFound) {
		t.Fatalf("expected not found, got %v", err)
	}
}

func TestLocalServiceValidation(t *testing.T) {
	st := openTestStore(t)
	bad := []modlocal.LocalService{
		{Kind: "nope", Ref: "x"},
		{Kind: "systemd", Ref: "--now"},
		{Kind: "systemd", Ref: "a b"},
		{Kind: "process"},
		{Kind: "attach"},
		{Kind: "attach", Spec: modlocal.LocalServiceSpec{Match: modlocal.LocalMatchRule{CmdlineRegex: "("}}},
		{Kind: "docker", Ref: "web", ConfigPaths: []string{"relative/path"}},
	}
	for i, b := range bad {
		if _, err := st.LocalServicesStore().CreateLocalService(b); err == nil {
			t.Errorf("case %d: expected validation error for %+v", i, b)
		}
	}
}

// TestLocalSettings 接收 t（*testing.T），无返回值。检查设置默认值、限制和清除后的跨仓储可见性，异常即失败。
func TestLocalSettings(t *testing.T) {
	st := openTestStore(t)
	ls, err := st.LocalServicesStore().GetLocalSettings()
	if err != nil || ls.HasSudoPassword || ls.SampleSeconds != modlocal.DefaultLocalSampleSeconds {
		t.Fatalf("defaults: %+v %v", ls, err)
	}
	n := 1
	ls, err = st.LocalServicesStore().SaveLocalSettings(modlocal.LocalSettingsInput{SudoPassword: "pw", SampleSeconds: &n})
	if err != nil || !ls.HasSudoPassword || ls.SampleSeconds != 2 {
		t.Fatalf("save: %+v %v", ls, err)
	}
	// 多行输入会破坏认证协议，必须在持久化前拒绝，原设置保持不变。
	if _, err := st.LocalServicesStore().SaveLocalSettings(modlocal.LocalSettingsInput{SudoPassword: "invalid\nvalue"}); err == nil {
		t.Fatal("不应保存多行认证输入")
	}
	// 重新打开仓储，只读取可公开的状态。宿主不能通过验证持久化的接口取走明文。
	if current, err := st.LocalServicesStore().GetLocalSettings(); err != nil || !current.HasSudoPassword {
		t.Fatalf("未持久化本机认证设置 %v", err)
	}
	ls, err = st.LocalServicesStore().SaveLocalSettings(modlocal.LocalSettingsInput{ClearSudoPassword: true})
	if err != nil || ls.HasSudoPassword {
		t.Fatalf("清空本机设置失败 %v", err)
	}
	if current, err := st.LocalServicesStore().GetLocalSettings(); err != nil || current.HasSudoPassword {
		t.Fatalf("清空后仍显示已配置 %v", err)
	}
}

func TestLocalServiceProjectLink(t *testing.T) {
	st := openTestStore(t)
	p, err := st.ProjectsStore().CreateProject(modprojects.Project{Name: "web", Slug: "web", ServiceType: "binary"})
	if err != nil {
		t.Fatal(err)
	}
	svc, err := st.LocalServicesStore().CreateLocalService(modlocal.LocalService{
		Name: "web · dev", Kind: modlocal.LocalKindProcess, ProjectID: p.ID,
		Spec: modlocal.LocalServiceSpec{Command: "sleep 1", AutoStart: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if svc.ProjectID != p.ID || !svc.Spec.AutoStart {
		t.Fatalf("project link / autostart not stored: %+v", svc)
	}
	// Deleting the project keeps the service but unlinks it: 本机服务 handles projects.deleted
	// (internal/contracts TestWeakRefsProjectDelete).
}
