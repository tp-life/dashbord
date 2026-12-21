package codelab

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

func openTestCodelabStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "codelab.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("codelab", Migrations()); err != nil {
		t.Fatalf("migrate codelab: %v", err)
	}
	return wb, NewStore(wb)
}

func TestCodelabModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb, bus, nil, nil, t.TempDir())
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "codelab",
		SampleGETRoute:       "/api/codelab/repos",
		ExpectedCapabilities: []string{"codelab.repos.v1", "codelab.add_repo.v1"},
	})
}

func TestCodelabSyncAdapterCompliance(t *testing.T) {
	t.Run("repo", func(t *testing.T) {
		_, stA := openTestCodelabStore(t)
		wbB, stB := openTestCodelabStore(t)
		var repoID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewCodelabAdapter(stA),
			DeviceB:       NewCodelabAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				r, err := stA.SaveCodelabRepo(CodelabRepo{
					RemoteURL:   "https://github.com/go-chi/chi.git",
					DisplayName: "chi",
					Ref:         "v5.2.1",
				})
				if err != nil {
					t.Fatalf("SaveCodelabRepo: %v", err)
				}
				repoID = r.ID
				return "repo", r.ID
			},
			MutateDeviceA: func(t *testing.T) {
				r, _ := stA.GetCodelabRepo(repoID)
				r.DisplayName = "chi-router A"
				if _, err := stA.SaveCodelabRepo(*r); err != nil {
					t.Fatalf("SaveCodelabRepo A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				r, _ := stB.GetCodelabRepo(repoID)
				r.DisplayName = "chi-router B"
				if _, err := stB.SaveCodelabRepo(*r); err != nil {
					t.Fatalf("SaveCodelabRepo B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteCodelabRepo(repoID); err != nil {
					t.Fatalf("DeleteCodelabRepo: %v", err)
				}
			},
		})
	})

	t.Run("mark", func(t *testing.T) {
		_, stA := openTestCodelabStore(t)
		wbB, stB := openTestCodelabStore(t)
		var markID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewCodelabAdapter(stA),
			DeviceB:       NewCodelabAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				m, err := stA.SaveCodelabMark(CodelabMark{
					RepoID:  "repo-1",
					File:    "mux.go",
					Line:    42,
					Kind:    "note",
					Content: "路由树匹配入口",
				})
				if err != nil {
					t.Fatalf("SaveCodelabMark: %v", err)
				}
				markID = m.ID
				return "mark", m.ID
			},
			MutateDeviceA: func(t *testing.T) {
				m, _ := stA.GetCodelabMark(markID)
				m.Content = "路由树核心入口 A"
				if _, err := stA.SaveCodelabMark(*m); err != nil {
					t.Fatalf("SaveCodelabMark A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				m, _ := stB.GetCodelabMark(markID)
				m.Content = "路由树核心入口 B"
				if _, err := stB.SaveCodelabMark(*m); err != nil {
					t.Fatalf("SaveCodelabMark B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteCodelabMark(markID); err != nil {
					t.Fatalf("DeleteCodelabMark: %v", err)
				}
			},
		})
	})
}
