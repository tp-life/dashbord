package github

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

func openTestGitHubStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "github.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("github", Migrations()); err != nil {
		t.Fatalf("migrate github: %v", err)
	}
	return wb, NewStore(wb)
}

func TestGitHubModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID:     "github",
		SampleGETRoute:       "/api/github/settings",
		ExpectedCapabilities: []string{"github.inbox_summary.v1", "github.stars_search.v1"},
	})
}

func TestGitHubSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("star_meta", func(t *testing.T) {
		_, stA := openTestGitHubStore(t)
		wbB, stB := openTestGitHubStore(t)
		const repoID int64 = 424242
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewGitHubAdapter(stA),
			DeviceB:       NewGitHubAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				if _, err := stA.SaveGitHubStarMeta(GitHubStarMeta{
					RepoID:   repoID,
					FullName: "org/workbench",
					Tags:     []string{"go", "kernel"},
					Note:     "Core framework",
					Watch:    true,
				}); err != nil {
					t.Fatalf("SaveGitHubStarMeta: %v", err)
				}
				return "star", GitHubStarSyncID(repoID)
			},
			MutateDeviceA: func(t *testing.T) {
				if _, err := stA.SaveGitHubStarMeta(GitHubStarMeta{
					RepoID:   repoID,
					FullName: "org/workbench",
					Tags:     []string{"go", "kernel", "v2"},
					Note:     "Core framework updated A",
					Watch:    true,
				}); err != nil {
					t.Fatalf("SaveGitHubStarMeta A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				if _, err := stB.SaveGitHubStarMeta(GitHubStarMeta{
					RepoID:   repoID,
					FullName: "org/workbench",
					Tags:     []string{"go", "kernel", "sync"},
					Note:     "Core framework updated B",
					Watch:    false,
				}); err != nil {
					t.Fatalf("SaveGitHubStarMeta B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				// Saving empty meta deletes the row and records a tombstone.
				if _, err := stA.SaveGitHubStarMeta(GitHubStarMeta{
					RepoID:   repoID,
					FullName: "org/workbench",
				}); err != nil {
					t.Fatalf("delete star meta: %v", err)
				}
			},
		})
	})
}
