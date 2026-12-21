package localsvc

import (
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

func newSummaryModule(t *testing.T, f *fakeRunner) (*Module, *Store) {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "d.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	if err := wb.MigrateModule("local", Migrations()); err != nil {
		t.Fatal(err)
	}
	st := NewStore(wb)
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
	svc, err := st.CreateLocalService(LocalService{Name: "proxyd", Kind: "systemd", Ref: "proxyd.service", Scope: "system"})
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

func TestPublishStateChange(t *testing.T) {
	m, _ := newSummaryModule(t, newFakeRunner())
	bus := events.New()
	var got []events.Event
	bus.Tap(func(ev events.Event) { got = append(got, ev) })
	m.Events = bus
	svc := &LocalService{ID: "s1", Name: "nginx"}

	m.publishStateChange(svc, StateStarting, Status{State: StateRunning}) // same class: no event
	m.publishStateChange(svc, StateRunning, Status{State: StateFailed, Error: "exit 1"})
	m.publishStateChange(svc, StateFailed, Status{State: StateRunning})
	if len(got) != 2 {
		t.Fatalf("events = %+v", got)
	}
	if got[0].Severity != events.SeverityError || got[0].Summary != "nginx 运行失败" || got[0].Detail != "exit 1" || got[0].Link.Ref != "s1" {
		t.Fatalf("failed event = %+v", got[0])
	}
	if got[1].Severity != events.SeverityOK || got[1].Summary != "nginx 已启动" {
		t.Fatalf("running event = %+v", got[1])
	}
}

func TestControlRef(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("systemd provider is linux-only")
	}
	f := newFakeRunner()
	f.paths["systemctl"] = true
	f.on("systemctl --no-ask-password stop proxyd.service", "")
	f.on("systemctl show proxyd.service -p "+systemdShowProps+" --timestamp=unix --no-pager",
		"Id=proxyd.service\nLoadState=loaded\nActiveState=inactive\nSubState=dead\nMainPID=0\n")
	m, _ := newSummaryModule(t, f)

	rs, err := m.ControlRef(context.Background(), "systemd", "system", "proxyd.service", "stop")
	if err != nil || rs.State != StateStopped || rs.Managed {
		t.Fatalf("stop: %+v %v", rs, err)
	}
	var stop Cmd
	for _, c := range f.calls {
		if len(c.Args) > 1 && c.Args[1] == "stop" {
			stop = c
		}
	}
	if !stop.Sudo {
		t.Fatalf("system unit control must use sudo: %+v", stop)
	}

	if _, err := m.ControlRef(context.Background(), "systemd", "system", "proxyd.service", "disable"); err == nil {
		t.Fatal("disable must be rejected")
	}
	if _, err := m.ControlRef(context.Background(), "process", "", "x", "start"); err == nil || !strings.Contains(err.Error(), "本机服务列表") {
		t.Fatalf("unmanaged process: %v", err)
	}
}
