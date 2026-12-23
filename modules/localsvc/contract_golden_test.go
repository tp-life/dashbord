package localsvc

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/moduletest"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/localsvc/contract"
)

// The wire shape of every typed localsvc capability is locked (a .v1 capability only gains optional fields).
func TestContractGoldenJSON(t *testing.T) {
	golden := func(name string, v any) {
		t.Helper()
		moduletest.GoldenJSON(t, filepath.Join("testdata", "contract", name+".json"), v)
	}
	ref := contract.ServiceRef{Kind: contract.KindSystemd, Scope: "user", Ref: "dashbord-frpc.service"}
	status := contract.RefStatus{State: contract.StateRunning, Managed: true, ServiceID: "s1", Message: "active"}
	golden(contract.RefStatusV1.ID+".req", ref)
	golden(contract.RefStatusV1.ID+".res", status)
	golden(contract.ControlRefV1.ID+".req", contract.ControlReq{ServiceRef: ref, Action: "restart"})
	golden(contract.ControlRefV1.ID+".res", status)
	golden(contract.RegisterV1.ID+".req", contract.Registration{
		ServiceRef: ref, Name: "frpc", GroupName: "frp", ConfigPaths: []string{"/home/u/.config/frpc.toml"},
		Notes: "由组网管理", LogPath: "/tmp/frpc.log",
	})
	golden(contract.RegisterV1.ID+".res", contract.RegisterRes{ID: "s1", Existed: true})
	golden(contract.UnregisterV1.ID+".req", ref)
	golden(contract.UnregisterV1.ID+".res", contract.UnregisterRes{Removed: 1})
}

// Registration is idempotent per kind / scope / ref and unregistering removes the listed unit.
func TestRegisterUnregisterRef(t *testing.T) {
	m := newTestModule(t)
	reg := contract.Registration{ServiceRef: contract.ServiceRef{Kind: contract.KindSystemd, Scope: "user", Ref: "x.service"}, Name: "x", GroupName: "frp", LogPath: "/tmp/x.log"}
	first, err := m.registerRef(reg)
	if err != nil || first.Existed || first.ID == "" {
		t.Fatalf("first register = %+v, %v", first, err)
	}
	again, err := m.registerRef(reg)
	if err != nil || !again.Existed || again.ID != first.ID {
		t.Fatalf("second register = %+v, %v", again, err)
	}
	svc, err := m.st.GetLocalService(first.ID)
	if err != nil || svc.GroupName != "frp" || svc.Spec.LogPath != "/tmp/x.log" {
		t.Fatalf("listed service = %+v, %v", svc, err)
	}
	if _, err := m.registerRef(contract.Registration{Name: "bad"}); err == nil {
		t.Fatal("registration without kind / ref accepted")
	}
	res, err := m.unregisterRef(reg.ServiceRef)
	if err != nil || res.Removed != 1 {
		t.Fatalf("unregister = %+v, %v", res, err)
	}
	if res, _ := m.unregisterRef(reg.ServiceRef); res.Removed != 0 {
		t.Fatalf("second unregister removed %d", res.Removed)
	}
}

func newTestModule(t *testing.T) *Module {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "d.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("local", Migrations()); err != nil {
		t.Fatal(err)
	}
	m, err := New(wb, filepath.Join(dir, "local"))
	if err != nil {
		t.Fatal(err)
	}
	return m
}
