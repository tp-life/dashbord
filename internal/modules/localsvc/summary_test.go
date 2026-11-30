package localsvc

import (
	"context"
	"path/filepath"
	"runtime"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
)

func newSummaryModule(t *testing.T, f *fakeRunner) (*Module, *store.Store) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "d.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	m, err := newModule(st, filepath.Join(dir, "local"), f)
	if err != nil {
		t.Fatal(err)
	}
	return m, st
}

func TestStatusOfRefUnmanagedSystemd(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd provider is linux-only")
	}
	f := newFakeRunner()
	f.paths["systemctl"] = true
	f.on("systemctl show proxyd.service -p "+systemdShowProps+" --timestamp=unix --no-pager",
		"Id=proxyd.service\nLoadState=loaded\nActiveState=active\nSubState=running\nMainPID=42\n")
	f.on("systemctl show ghost.service -p "+systemdShowProps+" --timestamp=unix --no-pager",
		"Id=ghost.service\nLoadState=not-found\nActiveState=inactive\nSubState=dead\nMainPID=0\n")
	m, _ := newSummaryModule(t, f)

	rs := m.StatusOfRef(context.Background(), "systemd", "system", "proxyd.service")
	if rs.State != StateRunning || rs.Managed {
		t.Fatalf("proxyd: got %+v, want running and unmanaged", rs)
	}
	rs = m.StatusOfRef(context.Background(), "systemd", "", "ghost.service")
	if rs.State != StateNotFound {
		t.Fatalf("ghost: got %+v, want not-found", rs)
	}
	// Probing must stay read-only: no sudo, only `systemctl show`.
	for _, c := range f.calls {
		if c.Sudo || c.Name != "systemctl" || len(c.Args) == 0 || c.Args[0] != "show" {
			t.Fatalf("unexpected command %+v", c)
		}
	}
}

func TestStatusOfRefManagedUsesSnapshot(t *testing.T) {
	f := newFakeRunner()
	m, st := newSummaryModule(t, f)
	svc, err := st.CreateLocalService(store.LocalService{Name: "proxyd", Kind: "systemd", Ref: "proxyd.service", Scope: "system"})
	if err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.snaps[svc.ID] = &Snapshot{LocalService: *svc, Status: Status{State: StateFailed, Error: "boom"}}
	m.mu.Unlock()

	rs := m.StatusOfRef(context.Background(), "systemd", "", "proxyd.service")
	if rs.State != StateFailed || !rs.Managed || rs.ServiceID != svc.ID || rs.Message != "boom" {
		t.Fatalf("got %+v", rs)
	}
	if len(f.calls) != 0 {
		t.Fatalf("managed lookup should not run commands, ran %v", f.calls)
	}
}

func TestStatusOfRefUnknownKind(t *testing.T) {
	m, _ := newSummaryModule(t, newFakeRunner())
	if rs := m.StatusOfRef(context.Background(), "nope", "", "x"); rs.State != StateUnknown {
		t.Fatalf("got %+v", rs)
	}
}
