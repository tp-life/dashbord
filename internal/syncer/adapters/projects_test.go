package adapters_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"
	deploystore "dashbord/modules/deploy/store"
	hostmodel "dashbord/modules/hostkit/model"
	modprojects "dashbord/modules/projects"
	modschedule "dashbord/modules/schedule"
)

func newProjectsTestDevice(t *testing.T, be syncer.Backend, name string, mods map[string]bool) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, mods)
	// Registered like the App does: with the catalog entry and refresh events projects declares.
	pm := modprojects.NewWithStore(d.st.ProjectsStore())
	meta := pm.SyncMeta()
	d.eng.RegisterModule(newProjectsAdapter(d.st), &meta, pm.SyncRefreshEvents())
	d.eng.Register(adapters.NewPreferencesAdapter(d.st))
	return d
}

func TestProjectsFullSyncLocalDirIsolationCredentialsAndBackup(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true, store.SyncModPreferences: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Linux-B", mods)
	ctx := context.Background()

	busB := events.New()
	var projectsEvents int
	busB.Tap(func(ev events.Event) {
		if ev.Type == events.TypeProjectsChanged {
			projectsEvents++
		}
	})
	devB.eng.Events = busB

	// 1. A creates a Git account with PAT, a project with local_dir & default_env_vars, scripts, milestone, and tasks.
	acc, err := devA.st.CreateGitAccount(store.GitAccountInput{
		Name:            "主 GitHub",
		Provider:        store.GitProviderGitHub,
		Username:        "alice",
		Token:           "ghp_secret_A",
		DefaultProtocol: "https",
		ViaProxy:        true,
	})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{
		Name:           "Dashbord",
		Slug:           "dashbord",
		Kind:           modprojects.ProjectKindDeploy,
		ServiceType:    "binary",
		Description:    "多端同步面板",
		LocalDir:       "/Users/alice/code/dashbord",
		BuildCommand:   "make build",
		GitAccountID:   acc.ID,
		DefaultEnvVars: []modprojects.EnvVar{{Key: "API_SECRET", Value: "env-secret-A"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	repoRemote := "https://github.com/alice/dashbord.git"
	ghRepo := "alice/dashbord"
	tags := []string{"go", "react"}
	if _, err := devA.st.ProjectsStore().UpdateProjectMeta(proj.ID, modprojects.ProjectMeta{
		RepoRemote: &repoRemote,
		GithubRepo: &ghRepo,
		Tags:       &tags,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.ProjectsStore().SetProjectScripts(proj.ID, []modprojects.ProjectScript{
		{Name: "测试", Command: "go test ./..."},
	}); err != nil {
		t.Fatal(err)
	}
	// Populate ephemeral git cache on A -> must NEVER sync.
	_ = devA.st.ProjectsStore().SetProjectGit(proj.ID, &modprojects.GitSnapshot{IsRepo: true, Branch: "main", HeadSHA: "abc1234", CheckedAt: time.Now().UTC()})

	due := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	ms, err := devA.st.ProjectsStore().CreateMilestone(modprojects.Milestone{
		ProjectID:     proj.ID,
		Title:         "v2.0 发布",
		DueAt:         &due,
		RemindMinutes: 60,
	})
	if err != nil {
		t.Fatal(err)
	}
	tk1, err := devA.st.ProjectsStore().CreateTask(modprojects.Task{
		ProjectID:   proj.ID,
		MilestoneID: ms.ID,
		Title:       "支持项目同步",
		Priority:    3,
		DueAt:       &due,
		AllDay:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	tk2, err := devA.st.ProjectsStore().CreateTask(modprojects.Task{
		ProjectID: proj.ID,
		Title:     "补齐回归测试",
		Status:    modprojects.TaskDoing,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Commit auto-closes tk2 -> must mark tk2 dirty and sync status=done!
	if _, err := devA.st.ProjectsStore().LinkTaskCommit(tk2.ID, modprojects.TaskCommit{
		SHA: "deadbeef", Subject: "fix #2", Author: "alice", At: time.Now().UTC(), Closes: true,
	}); err != nil {
		t.Fatal(err)
	}

	// Sync with SyncCredentials=false first.
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if projectsEvents == 0 {
		t.Fatal("expected projects.changed SSE event on B")
	}

	// Verify B received structure WITHOUT secrets, WITHOUT local_dir, and WITHOUT git_cache_json.
	accB, err := devB.st.GetGitAccount(acc.ID)
	if err != nil || accB.Name != "主 GitHub" || accB.Token != "" {
		t.Fatalf("git account sync with credentials=false failed: err=%v acc=%+v", err, accB)
	}
	projB, err := devB.st.ProjectsStore().GetProject(proj.ID)
	if err != nil || projB.Name != "Dashbord" || projB.LocalDir != "" || projB.Git != nil || len(projB.DefaultEnvVars) != 0 || projB.GithubRepo != "alice/dashbord" {
		t.Fatalf("project sync with credentials=false failed: err=%v proj=%+v", err, projB)
	}
	scriptsB, err := devB.st.ProjectsStore().GetProjectScripts(proj.ID)
	if err != nil || len(scriptsB) != 1 || scriptsB[0].Name != "测试" {
		t.Fatalf("project scripts did not sync: err=%v scripts=%+v", err, scriptsB)
	}
	msB, err := devB.st.ProjectsStore().GetMilestone(ms.ID)
	if err != nil || msB.Title != "v2.0 发布" {
		t.Fatalf("milestone did not sync: err=%v ms=%+v", err, msB)
	}
	tk1B, err := devB.st.ProjectsStore().GetTask(tk1.ID)
	if err != nil || tk1B.MilestoneID != ms.ID || tk1B.Number != 1 {
		t.Fatalf("task 1 did not sync: err=%v tk=%+v", err, tk1B)
	}
	tk2B, err := devB.st.ProjectsStore().GetTask(tk2.ID)
	if err != nil || tk2B.Status != modprojects.TaskDone || tk2B.ClosedByCommit != "deadbeef" {
		t.Fatalf("commit-closed task 2 did not sync done status: err=%v tk=%+v", err, tk2B)
	}

	// 2. B binds its own local_dir -> must NOT push anything to R2 and must survive later remote updates!
	if _, err := devB.st.ProjectsStore().BindProjectLocal(proj.ID, "/home/bob/work/dashbord", "", ""); err != nil {
		t.Fatal(err)
	}
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("pure local_dir binding must upload 0 bytes, got %d", be.UploadedBytes)
	}

	newDesc := "更新后的跨端项目描述"
	if _, err := devA.st.ProjectsStore().UpdateProjectMeta(proj.ID, modprojects.ProjectMeta{Description: &newDesc}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	projB, _ = devB.st.ProjectsStore().GetProject(proj.ID)
	if projB.Description != newDesc || projB.LocalDir != "/home/bob/work/dashbord" {
		t.Fatalf("remote project update overwrote B's local_dir or missed description: %+v", projB)
	}

	// 3. Enable SyncCredentials=true on both devices -> PAT and default_env_vars sync cleanly.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	accB, _ = devB.st.GetGitAccount(acc.ID)
	projB, _ = devB.st.ProjectsStore().GetProject(proj.ID)
	if accB.Token != "ghp_secret_A" {
		t.Fatalf("expected git account PAT to sync with credentials=true, got %q", accB.Token)
	}
	if len(projB.DefaultEnvVars) != 1 || projB.DefaultEnvVars[0].Value != "env-secret-A" {
		t.Fatalf("expected project default_env_vars to sync with credentials=true, got %+v", projB.DefaultEnvVars)
	}

	// Zero-ping-pong verification.
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after projects convergence, got %d", be.UploadedBytes)
	}

	// 4. Full device backup & selective restore onto brand-new Device C.
	bkRes, err := devA.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	devC := newProjectsTestDevice(t, be, "Mac-C", mods)
	cfgC, _ := devC.st.GetSyncSettings()
	cfgC.SyncCredentials = true
	_, _ = devC.st.SaveSyncSettings(cfgC)
	if _, err := devC.eng.RestoreDeviceBackup(ctx, bkRes["key"].(string), []string{store.SyncModProjects, store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	projC, err := devC.st.ProjectsStore().GetProject(proj.ID)
	if err != nil || projC.LocalDir != "" || len(projC.DefaultEnvVars) != 1 {
		t.Fatalf("restored project mismatch: err=%v proj=%+v", err, projC)
	}
	if tkC, err := devC.st.ProjectsStore().GetTask(tk1.ID); err != nil || tkC.MilestoneID != ms.ID {
		t.Fatalf("restored task mismatch: err=%v tk=%+v", err, tkC)
	}
	if accC, err := devC.st.GetGitAccount(acc.ID); err != nil || accC.Token != "ghp_secret_A" {
		t.Fatalf("restored git account mismatch: err=%v acc=%+v", err, accC)
	}
}

func TestProjectsTodoPromoteCrossModuleSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true, store.SyncModProjects: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	proj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "App", Slug: "app", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	td, err := devA.st.ScheduleStore().CreateScheduleTodo(modschedule.ScheduleTodo{
		Title:     "优化登录流程",
		ProjectID: proj.ID,
		Priority:  modschedule.TodoPriorityHigh,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Promote personal todo -> project task on A (mirrors handlePromoteTodo).
	task, err := devA.st.ProjectsStore().CreateTask(modprojects.Task{
		ProjectID: proj.ID,
		Title:     td.Title,
		Priority:  td.Priority,
		Status:    modprojects.TaskTodo,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := devA.st.ScheduleStore().DeleteScheduleTodo(td.ID); err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// On B, the personal todo is gone AND the promoted project task arrived cleanly!
	if _, err := devB.st.ScheduleStore().GetScheduleTodo(td.ID); !errors.Is(err, modschedule.ErrNotFound) {
		t.Fatalf("expected promoted todo deleted on B, got err=%v", err)
	}
	gotTask, err := devB.st.ProjectsStore().GetTask(task.ID)
	if err != nil || gotTask.Title != "优化登录流程" || gotTask.ProjectID != proj.ID {
		t.Fatalf("promoted project task missing on B: err=%v task=%+v", err, gotTask)
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after todo-promote convergence, got %d", be.UploadedBytes)
	}
}

func TestProjectsOfflineTaskNumberCollisionAndSlugDisambiguation(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	proj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Shared", Slug: "shared", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: proj.ID, Title: "初始任务"}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Offline: BOTH devices create a new task in proj -> BOTH get local number #2!
	tA, err := devA.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: proj.ID, Title: "A离线任务"})
	if err != nil {
		t.Fatal(err)
	}
	tB, err := devB.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: proj.ID, Title: "B离线任务"})
	if err != nil {
		t.Fatal(err)
	}
	if tA.Number != 2 || tB.Number != 2 {
		t.Fatalf("expected colliding local task numbers #2/#2, got %d/%d", tA.Number, tB.Number)
	}

	// Offline: BOTH devices also create distinct projects with the same slug "dup-app".
	pA, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Dup A", Slug: "dup-app", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	pB, err := devB.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Dup B", Slug: "dup-app", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}

	// Sync A -> B -> A -> B so any renumbering/slug disambiguation propagates everywhere.
	for _, d := range []*testDevice{devA, devB, devA, devB} {
		if _, err := d.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
	}

	tasksA, _ := devA.st.ProjectsStore().ListTasks(modprojects.TaskFilter{ProjectID: proj.ID})
	tasksB, _ := devB.st.ProjectsStore().ListTasks(modprojects.TaskFilter{ProjectID: proj.ID})
	if len(tasksA) != 3 || len(tasksB) != 3 {
		t.Fatalf("expected 3 tasks on both devices, got A=%d B=%d", len(tasksA), len(tasksB))
	}
	gotAA, _ := devA.st.ProjectsStore().GetTask(tA.ID)
	gotAB, _ := devB.st.ProjectsStore().GetTask(tA.ID)
	gotBA, _ := devA.st.ProjectsStore().GetTask(tB.ID)
	gotBB, _ := devB.st.ProjectsStore().GetTask(tB.ID)
	if gotAA.Number != gotAB.Number || gotBA.Number != gotBB.Number || gotAA.Number == gotBA.Number {
		t.Fatalf("task numbers failed to converge uniquely: A=(%d,%d) B=(%d,%d)", gotAA.Number, gotBA.Number, gotAB.Number, gotBB.Number)
	}

	if _, err := devB.st.ProjectsStore().GetProject(pA.ID); err != nil {
		t.Fatalf("pA missing on B after slug collision: %v", err)
	}
	if _, err := devA.st.ProjectsStore().GetProject(pB.ID); err != nil {
		t.Fatalf("pB missing on A after slug collision: %v", err)
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after collision convergence, got %d", be.UploadedBytes)
	}
}

func TestProjectsOfflineNewerEditAndDeletePropagation(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	proj, _ := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "PlanApp", Slug: "plan-app", Kind: modprojects.ProjectKindCode})
	ms, _ := devA.st.ProjectsStore().CreateMilestone(modprojects.Milestone{ProjectID: proj.ID, Title: "M1"})
	tk, _ := devA.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: proj.ID, MilestoneID: ms.ID, Title: "原始任务"})

	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)

	// A edits earlier and pushes; B edits offline later -> B must win.
	tkA, _ := devA.st.ProjectsStore().GetTask(tk.ID)
	tkA.Title = "旧任务-A"
	_, _ = devA.st.ProjectsStore().UpdateTask(tk.ID, *tkA)
	_, _ = devA.eng.RunSync(ctx, nil)

	time.Sleep(25 * time.Millisecond)
	tkB, _ := devB.st.ProjectsStore().GetTask(tk.ID)
	tkB.Title = "新任务-B"
	_, _ = devB.st.ProjectsStore().UpdateTask(tk.ID, *tkB)

	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)

	finalA, _ := devA.st.ProjectsStore().GetTask(tk.ID)
	finalB, _ := devB.st.ProjectsStore().GetTask(tk.ID)
	if finalA.Title != "新任务-B" || finalB.Title != "新任务-B" {
		t.Fatalf("expected convergence to 新任务-B, got A=%q B=%q", finalA.Title, finalB.Title)
	}

	// Delete milestone on B -> milestone deleted and task.milestone_id cleared on A!
	if err := devB.st.ProjectsStore().DeleteMilestone(ms.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if _, err := devA.st.ProjectsStore().GetMilestone(ms.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatalf("expected milestone deleted on A, got err=%v", err)
	}
	if tkAfterMs, _ := devA.st.ProjectsStore().GetTask(tk.ID); tkAfterMs.MilestoneID != "" {
		t.Fatalf("expected task milestone_id cleared on A, got %q", tkAfterMs.MilestoneID)
	}

	// Delete project on B -> project and tasks deleted on A!
	if err := devB.st.ProjectsStore().DeleteProject(proj.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if _, err := devA.st.ProjectsStore().GetProject(proj.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatalf("expected project deleted on A, got err=%v", err)
	}
	if _, err := devA.st.ProjectsStore().GetTask(tk.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatalf("expected project task deleted on A, got err=%v", err)
	}

	be.ResetStats()
	_, _ = devB.eng.RunSync(ctx, nil)
	_, _ = devA.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after project deletion convergence, got %d", be.UploadedBytes)
	}
}

func TestProjectsLocalNonGitDeploySyncAndSnapshotRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Linux-B", mods)
	ctx := context.Background()

	// Device A creates a non-Git single-binary deploy project and a non-Git compiled Node dist project.
	// Portable ArtifactMappings use "." (no machine-local absolute paths), while LocalDir stays device-local.
	binProj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{
		Name:             "Edge Binary",
		Slug:             "edge-binary",
		ServiceType:      "binary",
		LocalDir:         "/Users/alice/bin/edge-server",
		BuildCommand:     "",
		ArtifactMappings: []modprojects.ArtifactMapping{{Source: ".", Target: "edge-server", Executable: true}},
		IgnorePatterns:   []string{},
		DefaultRemoteDir: "/opt/dashbord/apps/edge-binary",
		DefaultExecStart: "./edge-server --port 9000",
		Kind:             modprojects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}
	distProj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{
		Name:             "Billing Dist",
		Slug:             "billing-dist",
		ServiceType:      "script",
		LocalDir:         "/Users/alice/work/billing/dist",
		BuildCommand:     "",
		ArtifactMappings: []modprojects.ArtifactMapping{{Source: ".", Target: ".", Executable: false}},
		IgnorePatterns:   []string{".DS_Store"},
		DefaultRemoteDir: "/opt/dashbord/apps/billing-dist",
		DefaultExecStart: "node main.js",
		Kind:             modprojects.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// Device B receives both deploy configs cleanly, with machine-local LocalDir empty (never leaked from A).
	gotBinB, err := devB.st.ProjectsStore().GetProject(binProj.ID)
	if err != nil {
		t.Fatalf("binProj missing on B: %v", err)
	}
	if gotBinB.LocalDir != "" {
		t.Fatalf("machine-local LocalDir must not sync to B, got %q", gotBinB.LocalDir)
	}
	if gotBinB.ServiceType != "binary" || gotBinB.DefaultExecStart != "./edge-server --port 9000" || gotBinB.BuildCommand != "" {
		t.Fatalf("binary deploy config mismatch on B: %+v", gotBinB)
	}
	if len(gotBinB.ArtifactMappings) != 1 || gotBinB.ArtifactMappings[0].Source != "." || gotBinB.ArtifactMappings[0].Target != "edge-server" || !gotBinB.ArtifactMappings[0].Executable {
		t.Fatalf("portable artifact mappings mismatch on B: %+v", gotBinB.ArtifactMappings)
	}
	if len(gotBinB.IgnorePatterns) != 0 {
		t.Fatalf("explicit empty ignore_patterns should round-trip as empty, got %+v", gotBinB.IgnorePatterns)
	}

	gotDistB, err := devB.st.ProjectsStore().GetProject(distProj.ID)
	if err != nil {
		t.Fatalf("distProj missing on B: %v", err)
	}
	if gotDistB.LocalDir != "" || gotDistB.DefaultExecStart != "node main.js" || gotDistB.RepoRemote != "" {
		t.Fatalf("dist deploy config mismatch on B: %+v", gotDistB)
	}

	// Device B binds its own Linux local path; re-syncing must NOT overwrite A's LocalDir and must upload 0 bytes.
	if _, err := devB.st.ProjectsStore().BindProjectLocal(binProj.ID, "/home/bob/releases/edge-server", "", ""); err != nil {
		t.Fatal(err)
	}
	be.ResetStats()
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes uploaded after local-only bind & convergence, got %d", be.UploadedBytes)
	}
	gotBinA, _ := devA.st.ProjectsStore().GetProject(binProj.ID)
	if gotBinA.LocalDir != "/Users/alice/bin/edge-server" {
		t.Fatalf("A's LocalDir should remain intact, got %q", gotBinA.LocalDir)
	}

	// Snapshot round-trip via RestoreSnapshot on a fresh device C.
	devC := newProjectsTestDevice(t, be, "Device-C", mods)
	adapterA := newProjectsAdapter(devA.st)
	records, err := adapterA.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: false})
	if err != nil {
		t.Fatal(err)
	}
	adapterC := newProjectsAdapter(devC.st)
	if _, err := adapterC.RestoreSnapshot(ctx, records, syncer.ApplyOpts{IncludeCredentials: false}); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	gotBinC, err := devC.st.ProjectsStore().GetProject(binProj.ID)
	if err != nil || gotBinC.DefaultExecStart != "./edge-server --port 9000" || gotBinC.LocalDir != "" {
		t.Fatalf("snapshot restore mismatch on C: err=%v proj=%+v", err, gotBinC)
	}
}

func TestProjectsPinnedLinksAndScriptEnvCredentialsSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Mac-B", mods)
	ctx := context.Background()

	// Disable credentials sync on both devices initially.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = false
		_, _ = d.st.SaveSyncSettings(cfg)
	}

	proj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Alpha", Slug: "alpha", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	pinned := true
	links := []modprojects.ProjectLink{
		{Label: "Staging", URL: "staging.example.com"},
		{Label: "Docs", URL: "https://docs.example.com"},
	}
	if _, err := devA.st.ProjectsStore().UpdateProjectMeta(proj.ID, modprojects.ProjectMeta{Pinned: &pinned, Links: &links}); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.st.ProjectsStore().SetProjectScripts(proj.ID, []modprojects.ProjectScript{
		{
			Name:    "dev",
			Command: "npm run dev",
			Dir:     "web",
			Pinned:  true,
			Env:     []modprojects.EnvVar{{Key: "API_TOKEN", Value: "secret-A"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	gotB, err := devB.st.ProjectsStore().GetProject(proj.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !gotB.Pinned || len(gotB.Links) != 2 || gotB.Links[0].URL != "https://staging.example.com" {
		t.Fatalf("pinned/links failed to sync to B: %+v", gotB)
	}
	scriptsB, err := devB.st.ProjectsStore().GetProjectScripts(proj.ID)
	if err != nil || len(scriptsB) != 1 || scriptsB[0].Dir != "web" || !scriptsB[0].Pinned || len(scriptsB[0].Env) != 0 {
		t.Fatalf("expected script synced without secrets on B, got %+v err=%v", scriptsB, err)
	}

	// B sets its own local script env; A later updates description -> B's local script env must be preserved!
	if _, err := devB.st.ProjectsStore().SetProjectScripts(proj.ID, []modprojects.ProjectScript{
		{Name: "dev", Command: "npm run dev", Dir: "web", Pinned: true, Env: []modprojects.EnvVar{{Key: "API_TOKEN", Value: "secret-B"}}},
	}); err != nil {
		t.Fatal(err)
	}
	_, _ = devB.eng.RunSync(ctx, nil)
	desc := "updated from A"
	_, _ = devA.st.ProjectsStore().UpdateProjectMeta(proj.ID, modprojects.ProjectMeta{Description: &desc})
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	scriptsB, _ = devB.st.ProjectsStore().GetProjectScripts(proj.ID)
	if len(scriptsB) != 1 || len(scriptsB[0].Env) != 1 || scriptsB[0].Env[0].Value != "secret-B" {
		t.Fatalf("expected B local script env preserved when sync_credentials=false, got %+v", scriptsB)
	}

	// Second sync convergence must upload 0 bytes.
	be.ResetStats()
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after convergence, got %d", be.UploadedBytes)
	}

	// Enable credentials sync and verify script env syncs across devices + snapshot round-trip.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	_, _ = devA.st.ProjectsStore().SetProjectScripts(proj.ID, []modprojects.ProjectScript{
		{Name: "dev", Command: "npm run dev", Dir: "web", Pinned: true, Env: []modprojects.EnvVar{{Key: "API_TOKEN", Value: "shared-secret"}}},
	})
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	scriptsB, _ = devB.st.ProjectsStore().GetProjectScripts(proj.ID)
	if len(scriptsB) != 1 || len(scriptsB[0].Env) != 1 || scriptsB[0].Env[0].Value != "shared-secret" {
		t.Fatalf("expected script env synced when sync_credentials=true, got %+v", scriptsB)
	}
}

func TestProjectsSyncDeployments(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true, store.SyncModHosts: true}
	devA := newProjectsTestDevice(t, be, "Mac-A", mods)
	devB := newProjectsTestDevice(t, be, "Mac-B", mods)
	devA.eng.Register(deploystore.NewHostsAdapter(devA.st.DeployStore()))
	devB.eng.Register(deploystore.NewHostsAdapter(devB.st.DeployStore()))
	ctx := context.Background()

	// Disable credentials sync initially on both devices.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = false
		_, _ = d.st.SaveSyncSettings(cfg)
	}

	host, err := devA.st.DeployStore().CreateHost(hostmodel.HostInput{
		Name:     "Prod-1",
		Host:     "10.0.0.10",
		Port:     22,
		Username: "deploy",
		AuthType: "password",
		Password: "ssh-secret",
	})
	if err != nil {
		t.Fatal(err)
	}
	proj, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{
		Name:             "WebAPI",
		Slug:             "webapi",
		Kind:             modprojects.ProjectKindDeploy,
		ServiceType:      "binary",
		DefaultRemoteDir: "/opt/dashbord/apps/webapi",
		DefaultExecStart: "./webapi",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create a remote deployment with secrets and Caddy BasicAuth.
	dep, err := devA.st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID:          proj.ID,
		HostID:             host.ID,
		InstanceName:       "primary",
		RemoteDir:          "/opt/dashbord/apps/webapi-primary",
		ProcessMode:        "systemd",
		ServiceName:        "dashbord-webapi-primary",
		ExecStart:          "./webapi --port 8080",
		RunUser:            "deploy",
		AutoStart:          true,
		EnvVars:            []modprojects.EnvVar{{Key: "DB_PASS", Value: "secret-db-A"}},
		ConfigFiles:        []hostmodel.ConfigFile{{Path: "config.yaml", Content: "token: secret-A"}},
		SharedDirs:         []string{"logs"},
		SharedPaths:        []modprojects.SharedPathRule{{Path: "data", Mode: modprojects.SharedModeSeedOnce}},
		HealthCheckType:    "tcp",
		HealthCheckTarget:  "127.0.0.1:8080",
		HealthCheckTimeout: 20,
		CaddyEnabled:       true,
		CaddyConfig: hostmodel.CaddyConfig{
			Mode:          "domain",
			ListenAddr:    "api.example.com",
			BasicAuthUser: "admin",
			BasicAuthPass: "plain-pass-A",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	// Create a __local__ deployment -> must NEVER sync!
	localDep, err := devA.st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID:   proj.ID,
		HostID:      hostmodel.LocalHostID,
		ProcessMode: "process",
		ExecStart:   "./webapi --local",
	})
	if err != nil {
		t.Fatal(err)
	}

	// Simulate an actual deploy success (deployedNow=true).
	if err := devA.st.DeployStore().UpdateDeploymentRuntime(dep.ID, "20261218-100000-abc123", "running", "部署成功", true); err != nil {
		t.Fatal(err)
	}

	// First sync A -> B (sync_credentials=false).
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}

	// __local__ deployment must NOT appear on B.
	if _, err := devB.st.DeployStore().GetDeployment(localDep.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected __local__ deployment excluded on B, got err=%v", err)
	}

	// Remote deployment must arrive on B without secrets and with runtime_status="unknown".
	gotB, err := devB.st.DeployStore().GetDeployment(dep.ID)
	if err != nil {
		t.Fatalf("expected remote deployment on B, got err=%v", err)
	}
	if gotB.InstanceName != "primary" || gotB.RemoteDir != "/opt/dashbord/apps/webapi-primary" ||
		gotB.CurrentRelease != "20261218-100000-abc123" || gotB.LastDeployedAt == nil {
		t.Fatalf("unexpected deployment config/release on B: %+v", gotB)
	}
	if gotB.RuntimeStatus != "unknown" || gotB.LastStatusMsg != "" || gotB.LocalServiceID != "" {
		t.Fatalf("runtime fields must not sync to B: status=%q msg=%q svc=%q", gotB.RuntimeStatus, gotB.LastStatusMsg, gotB.LocalServiceID)
	}
	if len(gotB.EnvVars) != 0 || len(gotB.ConfigFiles) != 0 || gotB.CaddyConfig.BasicAuthPass != "" {
		t.Fatalf("secrets must not sync when sync_credentials=false: env=%+v cfg=%+v pass=%q", gotB.EnvVars, gotB.ConfigFiles, gotB.CaddyConfig.BasicAuthPass)
	}

	// Routine status probe (deployedNow=false) on A must NOT emit a sync change or upload bytes.
	be.ResetStats()
	if err := devA.st.DeployStore().UpdateDeploymentRuntime(dep.ID, "", "stopped", "进程已停止", false); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("routine probe (deployedNow=false) must upload 0 bytes, got %d", be.UploadedBytes)
	}

	// B sets its own local secrets and runtime state; A updates AutoStart -> B's secrets & runtime stay intact!
	depBLocal := *gotB
	depBLocal.EnvVars = []modprojects.EnvVar{{Key: "DB_PASS", Value: "local-B-secret"}}
	depBLocal.ConfigFiles = []hostmodel.ConfigFile{{Path: "config.yaml", Content: "token: local-B"}}
	depBLocal.CaddyConfig.BasicAuthPass = "local-B-pass"
	if _, err := devB.st.DeployStore().UpdateDeployment(dep.ID, depBLocal); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.DeployStore().UpdateDeploymentRuntime(dep.ID, gotB.CurrentRelease, "running", "本地探活正常", false); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if err := devA.st.DeployStore().SetDeploymentAutoStart(dep.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotB, _ = devB.st.DeployStore().GetDeployment(dep.ID)
	if gotB.AutoStart {
		t.Fatalf("expected AutoStart=false synced from A")
	}
	if len(gotB.EnvVars) != 1 || gotB.EnvVars[0].Value != "local-B-secret" ||
		len(gotB.ConfigFiles) != 1 || gotB.ConfigFiles[0].Content != "token: local-B" ||
		gotB.CaddyConfig.BasicAuthPass == "" {
		t.Fatalf("expected B local secrets preserved when sync_credentials=false, got env=%+v cfg=%+v pass=%q",
			gotB.EnvVars, gotB.ConfigFiles, gotB.CaddyConfig.BasicAuthPass)
	}
	if gotB.RuntimeStatus != "running" || gotB.LastStatusMsg != "本地探活正常" {
		t.Fatalf("expected B local runtime state preserved, got status=%q msg=%q", gotB.RuntimeStatus, gotB.LastStatusMsg)
	}

	// Second sync convergence must upload 0 bytes.
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("expected 0 bytes after deployment convergence, got %d", be.UploadedBytes)
	}

	// Enable sync_credentials=true -> A's secrets sync to B.
	for _, d := range []*testDevice{devA, devB} {
		cfg, _ := d.st.GetSyncSettings()
		cfg.SyncCredentials = true
		_, _ = d.st.SaveSyncSettings(cfg)
	}
	if err := devA.st.DeployStore().UpdateDeploymentRuntime(dep.ID, "20261218-110000-def456", "running", "二次发布成功", true); err != nil {
		t.Fatal(err)
	}
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	gotB, _ = devB.st.DeployStore().GetDeployment(dep.ID)
	if gotB.CurrentRelease != "20261218-110000-def456" {
		t.Fatalf("expected new release synced to B, got %q", gotB.CurrentRelease)
	}
	if len(gotB.EnvVars) != 1 || gotB.EnvVars[0].Value != "secret-db-A" ||
		len(gotB.ConfigFiles) != 1 || gotB.ConfigFiles[0].Content != "token: secret-A" {
		t.Fatalf("expected secrets synced when sync_credentials=true, got env=%+v cfg=%+v", gotB.EnvVars, gotB.ConfigFiles)
	}

	// Snapshot restore round-trip onto fresh Device C.
	devC := newProjectsTestDevice(t, be, "Mac-C", mods)
	devC.eng.Register(deploystore.NewHostsAdapter(devC.st.DeployStore()))
	adapterA := newProjectsAdapter(devA.st)
	records, err := adapterA.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	adapterC := newProjectsAdapter(devC.st)
	if _, err := adapterC.RestoreSnapshot(ctx, records, syncer.ApplyOpts{IncludeCredentials: true}); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	gotC, err := devC.st.DeployStore().GetDeployment(dep.ID)
	if err != nil || gotC.CurrentRelease != "20261218-110000-def456" || len(gotC.EnvVars) != 1 || gotC.EnvVars[0].Value != "secret-db-A" {
		t.Fatalf("restored deployment mismatch on C: err=%v dep=%+v", err, gotC)
	}
	if _, err := devC.st.DeployStore().GetDeployment(localDep.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected __local__ deployment excluded from snapshot, got err=%v", err)
	}

	// Cascade delete via DeleteDeployment.
	dep2, err := devA.st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID:    proj.ID,
		HostID:       host.ID,
		InstanceName: "canary",
		ProcessMode:  "systemd",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if _, err := devB.st.DeployStore().GetDeployment(dep2.ID); err != nil {
		t.Fatalf("expected dep2 on B before delete: %v", err)
	}
	if err := devA.st.DeployStore().DeleteDeployment(dep2.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if _, err := devB.st.DeployStore().GetDeployment(dep2.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected dep2 deleted on B after DeleteDeployment, got err=%v", err)
	}

	// Cascade delete via DeleteHost.
	depHost, err := devA.st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID:    proj.ID,
		HostID:       host.ID,
		InstanceName: "blue",
		ProcessMode:  "systemd",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if err := devA.st.DeployStore().DeleteHost(host.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if _, err := devB.st.DeployStore().GetDeployment(depHost.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected depHost deleted on B after DeleteHost, got err=%v", err)
	}

	// Cascade delete via DeleteProject.
	host2, err := devA.st.DeployStore().CreateHost(hostmodel.HostInput{
		Name: "Prod-2", Host: "10.0.0.11", Port: 22, Username: "deploy", AuthType: "password", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	proj2, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Worker", Slug: "worker", Kind: modprojects.ProjectKindDeploy})
	if err != nil {
		t.Fatal(err)
	}
	depProj, err := devA.st.DeployStore().CreateDeployment(hostmodel.Deployment{
		ProjectID: proj2.ID, HostID: host2.ID, ProcessMode: "systemd",
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if err := devA.st.ProjectsStore().DeleteProject(proj2.ID); err != nil {
		t.Fatal(err)
	}
	_, _ = devA.eng.RunSync(ctx, nil)
	_, _ = devB.eng.RunSync(ctx, nil)
	if _, err := devB.st.DeployStore().GetDeployment(depProj.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected depProj deleted on B after DeleteProject, got err=%v", err)
	}
}
