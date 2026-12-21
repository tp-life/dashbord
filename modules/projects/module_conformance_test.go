package projects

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

func openTestProjectsStore(t *testing.T) (*wbstore.Store, *Store) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "projects.db"), cip)
	if err != nil {
		t.Fatalf("open wb store: %v", err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule("projects", Migrations()); err != nil {
		t.Fatalf("migrate projects: %v", err)
	}
	return wb, NewStore(wb)
}

func TestProjectsModuleFrameworkConformance(t *testing.T) {
	moduletest.VerifyModule(t, moduletest.Spec{
		Factory: func(t *testing.T, wb *wbstore.Store, bus *events.Bus, brk *broker.Broker) module.Module {
			m := New(wb)
			m.Events = bus
			m.RegisterCapabilities(brk)
			return m
		},
		ExpectedModuleID: "projects",
		SampleGETRoute:   "/api/projects-hub",
		ExpectedCapabilities: []string{
			"projects.list.v1",
			"projects.get.v1",
			"projects.list_tasks.v1",
			"projects.create_task.v1",
		},
	})
}

func TestProjectsSyncAdapterComplianceAllEntities(t *testing.T) {
	t.Run("project_with_scripts_and_secrets", func(t *testing.T) {
		_, stA := openTestProjectsStore(t)
		wbB, stB := openTestProjectsStore(t)
		var projID string
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewProjectsAdapter(stA),
			DeviceB:       NewProjectsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				p, err := stA.CreateProject(Project{
					Name:           "Workbench Core",
					Slug:           "workbench-core",
					Kind:           ProjectKindCode,
					Description:    "Modular kernel",
					DefaultEnvVars: []EnvVar{{Key: "API_TOKEN", Value: "secret-123"}},
				})
				if err != nil {
					t.Fatalf("CreateProject: %v", err)
				}
				projID = p.ID
				return "project", p.ID
			},
			MutateDeviceA: func(t *testing.T) {
				desc := "Modular kernel v2"
				if _, err := stA.UpdateProjectMeta(projID, ProjectMeta{Description: &desc}); err != nil {
					t.Fatalf("UpdateProjectMeta A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				desc := "Modular kernel B"
				if _, err := stB.UpdateProjectMeta(projID, ProjectMeta{Description: &desc}); err != nil {
					t.Fatalf("UpdateProjectMeta B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteProject(projID); err != nil {
					t.Fatalf("DeleteProject: %v", err)
				}
			},
		})
	})

	t.Run("milestone_and_task", func(t *testing.T) {
		_, stA := openTestProjectsStore(t)
		wbB, stB := openTestProjectsStore(t)
		p, err := stA.CreateProject(Project{Name: "Alpha", Slug: "alpha", Kind: ProjectKindCode})
		if err != nil {
			t.Fatalf("create proj: %v", err)
		}
		if _, err := stB.SyncUpsertProject(ProjectSyncRow{ID: p.ID, Name: p.Name, Slug: p.Slug, Kind: p.Kind, CreatedAt: p.CreatedAt}, false); err != nil {
			t.Fatalf("seed proj B: %v", err)
		}
		wbB.ClearOutbox("projects")

		var taskID string
		due := time.Date(2026, 7, 1, 0, 0, 0, 0, time.UTC)
		synctest.VerifySyncAdapter(t, synctest.SyncHarness{
			DeviceA:       NewProjectsAdapter(stA),
			DeviceB:       NewProjectsAdapter(stB),
			DeviceBOutbox: wbB,
			SeedDeviceA: func(t *testing.T) (string, string) {
				tk, err := stA.CreateTask(Task{
					ProjectID: p.ID,
					Title:     "实现独立模块同步",
					Status:    TaskTodo,
					Priority:  1,
					DueAt:     &due,
					AllDay:    true,
				})
				if err != nil {
					t.Fatalf("CreateTask: %v", err)
				}
				taskID = tk.ID
				return "task", tk.ID
			},
			MutateDeviceA: func(t *testing.T) {
				tk, _ := stA.GetTask(taskID)
				tk.Status = TaskDoing
				if _, err := stA.UpdateTask(taskID, *tk); err != nil {
					t.Fatalf("UpdateTask A: %v", err)
				}
			},
			MutateDeviceB: func(t *testing.T) {
				tk, _ := stB.GetTask(taskID)
				tk.Title = "实现独立模块同步（B）"
				if _, err := stB.UpdateTask(taskID, *tk); err != nil {
					t.Fatalf("UpdateTask B: %v", err)
				}
			},
			DeleteDeviceA: func(t *testing.T) {
				if err := stA.DeleteTask(taskID); err != nil {
					t.Fatalf("DeleteTask: %v", err)
				}
			},
		})
	})
}
