package store_test

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"dashbord/internal/store"
	modlocal "github.com/tp-life/dashbord/modules/localsvc"
	modprojects "github.com/tp-life/dashbord/modules/projects"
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
		EnvVars: []modprojects.EnvVar{{Key: "TOKEN", Value: "s3cret"}}})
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
	if st.LocalServicesStore().LocalSudoPassword() != "pw" {
		t.Fatal("sudo password not persisted")
	}
	ls, _ = st.LocalServicesStore().SaveLocalSettings(modlocal.LocalSettingsInput{ClearSudoPassword: true})
	if ls.HasSudoPassword || st.LocalServicesStore().LocalSudoPassword() != "" {
		t.Fatal("clear failed")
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
	// Deleting the project keeps the service but unlinks it.
	if err := st.ProjectsStore().DeleteProject(p.ID); err != nil {
		t.Fatal(err)
	}
	got, err := st.LocalServicesStore().GetLocalService(svc.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.ProjectID != "" {
		t.Fatalf("project_id = %q after deleting the project, want empty", got.ProjectID)
	}
}
