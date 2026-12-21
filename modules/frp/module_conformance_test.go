package frp

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduletest"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/synctest"
)

func openTestFrpStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "frp.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("frp", Migrations()); err != nil {
		t.Fatalf("migrate frp: %v", err)
	}
	return wb, NewStore(wb)
}

func TestFrpModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, _ *broker.Broker) module.Module {
			m := New(wb, &fakeRunner{}, &fakeLocal{}, nil, t.TempDir())
			m.Bus = bus
			return m
		},
		ExpectedModuleID: "frp",
		SampleGETRoute:   "/api/frp/overview",
	})
}

func TestFrpSyncAdapterCompliance(t *testing.T) {
	_, stA := openTestFrpStore(t)
	wbB, stB := openTestFrpStore(t)
	var hostID = "host-1"
	get := func(t *testing.T, st *Store) *FrpServer {
		t.Helper()
		srv, err := st.GetFrpServerByHost(hostID)
		if err != nil {
			t.Fatalf("GetFrpServerByHost: %v", err)
		}
		return srv
	}
	synctest.VerifySyncAdapter(t, synctest.SyncHarness{
		DeviceA:       NewFrpAdapter(stA),
		DeviceB:       NewFrpAdapter(stB),
		DeviceBOutbox: wbB,
		SeedDeviceA: func(t *testing.T) (string, string) {
			srv := &FrpServer{HostID: hostID, Addr: "1.2.3.4", BindPort: 7000, DashboardPort: 7500, DashboardUser: "admin", Managed: true, Token: "tok-1"}
			if err := stA.UpsertFrpServer(srv); err != nil {
				t.Fatalf("UpsertFrpServer: %v", err)
			}
			return "frp_server", FrpServerSyncEntityID(srv)
		},
		MutateDeviceA: func(t *testing.T) {
			srv := get(t, stA)
			srv.SubdomainHost = "a.example.com"
			if err := stA.UpsertFrpServer(srv); err != nil {
				t.Fatalf("Upsert A: %v", err)
			}
		},
		MutateDeviceB: func(t *testing.T) {
			srv := get(t, stB)
			srv.AllowPorts = "6000-7000"
			if err := stB.UpsertFrpServer(srv); err != nil {
				t.Fatalf("Upsert B: %v", err)
			}
		},
		DeleteDeviceA: func(t *testing.T) {
			if err := stA.DeleteFrpServer(get(t, stA).ID); err != nil {
				t.Fatalf("DeleteFrpServer A: %v", err)
			}
		},
	})
}

// The flagship database has a single connection; host names must be resolved after a list
// query's rows are closed, or the nested lookup waits forever.
func TestHostNamesWithSingleConnection(t *testing.T) {
	wb, st := openTestFrpStore(t)
	wb.DB().SetMaxOpenConns(1)
	if _, err := wb.DB().Exec(`CREATE TABLE hosts (id TEXT PRIMARY KEY, name TEXT NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := wb.DB().Exec(`INSERT INTO hosts (id, name) VALUES ('h1', 'edge'), ('h2', 'core')`); err != nil {
		t.Fatal(err)
	}
	st.HostName = func(id string) string {
		var name string
		_ = wb.DB().QueryRow(`SELECT name FROM hosts WHERE id = ?`, id).Scan(&name)
		return name
	}
	for _, h := range []string{"h1", "h2"} {
		srv := &FrpServer{HostID: h, Addr: h + ".example.com", BindPort: 7000}
		if err := st.UpsertFrpServer(srv); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertFrpClient(&FrpClient{ServerID: srv.ID, HostID: h, Name: "c-" + h}); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		servers, err := st.ListFrpServers()
		if err != nil || len(servers) != 2 || servers[0].HostName != "edge" || servers[1].HostName != "core" {
			t.Errorf("servers: %v %+v", err, servers)
		}
		clients, err := st.ListFrpClientsByHost("h2")
		if err != nil || len(clients) != 1 || clients[0].HostName != "core" {
			t.Errorf("clients: %v %+v", err, clients)
		}
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("listing frp records deadlocked on the single connection")
	}
}
