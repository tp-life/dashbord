package devtools

import (
	"path/filepath"
	"testing"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"
	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	"github.com/tp-life/dashbord/pkg/workbench/moduletest"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/synctest"
)

func openTestDevtoolsStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "devtools.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("devtools", Migrations()); err != nil {
		t.Fatalf("migrate devtools: %v", err)
	}
	return wb, NewStore(wb)
}

func TestDevtoolsModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "devtools",
		SampleGETRoute:       "/api/devtools/http/workspace",
		ExpectedCapabilities: []string{"devtools.collections.v1"},
	})
}

func TestDevtoolsSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("collection_with_auth_secret", func(t *testing.T) {
		_, stA := openTestDevtoolsStore(t)
		wbB, stB := openTestDevtoolsStore(t)
		var colID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewDevtoolsAdapter(stA),
			DeviceB:       NewDevtoolsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				c, err := stA.SaveDevtoolsCollection(DevtoolsCollection{
					Name: "Core API",
					Auth: DevtoolsAuth{Type: "bearer", Secret: "top-secret-token"},
				})
				if err != nil {
					t.Fatalf("SaveDevtoolsCollection: %v", err)
				}
				colID = c.ID
				return "collection", c.ID
			},
			MutateDeviceA: func(t *testing.T) {
				c, _ := stA.GetDevtoolsCollection(colID, true)
				c.Name = "Core API v2"
				if _, err := stA.SaveDevtoolsCollection(*c); err != nil {
					t.Fatalf("SaveDevtoolsCollection A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				c, _ := stB.GetDevtoolsCollection(colID, true)
				c.Name = "Core API B"
				if _, err := stB.SaveDevtoolsCollection(*c); err != nil {
					t.Fatalf("SaveDevtoolsCollection B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteDevtoolsCollection(colID); err != nil {
					t.Fatalf("DeleteDevtoolsCollection: %v", err)
				}
			},
		})
	})

	t.Run("http_request_and_ws_request", func(t *testing.T) {
		_, stA := openTestDevtoolsStore(t)
		wbB, stB := openTestDevtoolsStore(t)
		col, err := stA.SaveDevtoolsCollection(DevtoolsCollection{Name: "API"})
		if err != nil {
			t.Fatalf("col: %v", err)
		}
		_ = stB.SyncUpsertDevtoolsCollection(*col, false)
		wbB.ClearOutbox("devtools")

		var reqID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewDevtoolsAdapter(stA),
			DeviceB:       NewDevtoolsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				r, err := stA.SaveDevtoolsRequest(DevtoolsRequest{
					CollectionID: col.ID,
					Name:         "Health Check",
					Method:       "GET",
					URL:          "https://api.example.com/health",
					Auth:         DevtoolsAuth{Type: "bearer", Secret: "req-secret"},
				})
				if err != nil {
					t.Fatalf("SaveDevtoolsRequest: %v", err)
				}
				reqID = r.ID
				return "request", r.ID
			},
			MutateDeviceA: func(t *testing.T) {
				r, _ := stA.GetDevtoolsRequest(reqID, true)
				r.URL = "https://api.example.com/healthz"
				if _, err := stA.SaveDevtoolsRequest(*r); err != nil {
					t.Fatalf("SaveDevtoolsRequest A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				r, _ := stB.GetDevtoolsRequest(reqID, true)
				r.Headers = []DevtoolsKV{{Key: "X-From", Value: "B", Enabled: true}}
				if _, err := stB.SaveDevtoolsRequest(*r); err != nil {
					t.Fatalf("SaveDevtoolsRequest B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteDevtoolsRequest(reqID); err != nil {
					t.Fatalf("DeleteDevtoolsRequest: %v", err)
				}
			},
		})
	})

	t.Run("env_and_secret_var", func(t *testing.T) {
		_, stA := openTestDevtoolsStore(t)
		wbB, stB := openTestDevtoolsStore(t)
		var varID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewDevtoolsAdapter(stA),
			DeviceB:       NewDevtoolsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				v, err := stA.SaveDevtoolsVar(DevtoolsVar{
					Scope: "global", Key: "API_KEY", Value: "secret-val", Secret: true, Enabled: true,
				})
				if err != nil {
					t.Fatalf("SaveDevtoolsVar: %v", err)
				}
				varID = v.ID
				return "var", v.ID
			},
			MutateDeviceA: func(t *testing.T) {
				v, _ := stA.GetDevtoolsVar(varID, true)
				v.Enabled = false
				if _, err := stA.SaveDevtoolsVar(*v); err != nil {
					t.Fatalf("SaveDevtoolsVar A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				v, _ := stB.GetDevtoolsVar(varID, true)
				v.Key = "API_KEY_B"
				if _, err := stB.SaveDevtoolsVar(*v); err != nil {
					t.Fatalf("SaveDevtoolsVar B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteDevtoolsVar(varID); err != nil {
					t.Fatalf("DeleteDevtoolsVar: %v", err)
				}
			},
		})
	})
}
