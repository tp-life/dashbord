// 宿主组合场景验证项目与部署分区的多设备收敛、备份和凭据隔离。
package adapters_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/modules/deploy/domain/delivery"
	deploymodel "dashbord/modules/deploy/model"
	deploystore "dashbord/modules/deploy/store"
	hostmodel "dashbord/modules/hostkit/model"
	modprojects "dashbord/modules/projects"
	modschedule "dashbord/modules/schedule"
)

// assertBuildArgsHidden 用 t（*testing.T）检查 d（*testDevice）中 kind、id（string）对应的两种导出。
// 无返回值。任一导出缺失或包含测试凭据时失败，避免仅靠接收端过滤掩盖上传泄漏。
func assertBuildArgsHidden(t *testing.T, d *testDevice, kind, id string) {
	t.Helper()
	a := newProjectsAdapter(t, d.st)
	opts := syncer.ExportOpts{}
	one, err := a.ExportEntity(t.Context(), kind, id, opts)
	if err != nil || one == nil || strings.Contains(string(one.Payload), "build-secret-A") {
		t.Fatalf("%s 单条导出凭据隔离失败 %v", kind, err)
	}
	all, err := a.ExportAll(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range all {
		if rec.EntityID == id && rec.EntityType == kind {
			if rec.Hash != one.Hash || strings.Contains(string(rec.Payload), "build-secret-A") {
				t.Fatalf("%s 全量导出凭据隔离失败", kind)
			}
			return
		}
	}
	t.Fatalf("%s 缺少全量导出记录", kind)
}

// newProjectsTestDevice 接收 t（*testing.T）、be（syncer.Backend）、设备名 name（string）及模块开关 mods（map[string]bool）。
// 返回按旗舰装配的测试设备，初始化失败直接由测试框架报告。
func newProjectsTestDevice(t *testing.T, be syncer.Backend, name string, mods map[string]bool) *testDevice {
	t.Helper()
	d := newTestDevice(t, be, name, mods)
	// 每台设备提供独立的项目只读能力。同步只传引用，交互式创建实例仍必须由本机项目核对。
	b := broker.New(nil, nil)
	if err := d.st.ProjectsStore().ProvideDeploymentReader(b); err != nil {
		t.Fatal(err)
	}
	d.st.SetModuleBroker(b)
	pm := modprojects.NewWithStore(d.st.ProjectsStore())
	meta := pm.SyncMeta()
	d.eng.RegisterModule(newProjectsAdapter(t, d.st), &meta, pm.SyncRefreshEvents())
	d.eng.Register(newPrefsAdapter(d.st))
	return d
}

// TestProjectsFullSyncLocalDirIsolationCredentialsAndBackup 以 t（*testing.T）管理三台隔离设备。
// 无返回值，凭据或路径越界、提交误关任务、同步不收敛及整机恢复不完整时失败。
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
		Name:                "Dashbord",
		Slug:                "dashbord",
		Kind:                modprojects.ProjectKindDeploy,
		ServiceType:         "binary",
		Description:         "多端同步面板",
		LocalDir:            "/Users/alice/code/dashbord",
		BuildCommand:        "make build",
		GitAccountID:        acc.ID,
		DefaultEnvVars:      []modprojects.EnvVar{{Key: "API_SECRET", Value: "env-secret-A"}},
		DefaultDockerConfig: modprojects.DockerConfig{BuildArgs: []modprojects.EnvVar{{Key: "TOKEN", Value: "build-secret-A"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	assertBuildArgsHidden(t, devA, "project", proj.ID)
	const safeRemote = "https://github.com/alice/dashbord.git"
	repoRemote := "https://alice:fixture-secret@github.com/alice/dashbord.git?token=fixture-secret#fragment"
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
	// 旧调用方即使仍传递关闭标记，也只能缓存提交，不应将完成状态同步给另一台设备。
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
	if err != nil || projB.Name != "Dashbord" || projB.LocalDir != "" || projB.Git != nil || len(projB.DefaultDockerConfig.BuildArgs) != 0 || len(projB.DefaultEnvVars) != 0 || projB.GithubRepo != "alice/dashbord" || projB.RepoRemote != safeRemote {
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
	if err != nil || tk2B.Status != modprojects.TaskDoing || tk2B.ClosedByCommit != "" || tk2B.DoneAt != nil || len(tk2B.Commits) != 0 {
		t.Fatalf("提交扫描不应修改任务或跨端传播缓存: err=%v tk=%+v", err, tk2B)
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
	if projB.RepoRemote != safeRemote || len(projB.DefaultDockerConfig.BuildArgs) != 1 || projB.DefaultDockerConfig.BuildArgs[0].Value != "build-secret-A" || len(projB.DefaultEnvVars) != 1 || projB.DefaultEnvVars[0].Value != "env-secret-A" {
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
	if err != nil || projC.LocalDir != "" || projC.RepoRemote != safeRemote || len(projC.DefaultDockerConfig.BuildArgs) != 1 || projC.DefaultDockerConfig.BuildArgs[0].Value != "build-secret-A" || len(projC.DefaultEnvVars) != 1 {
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

// TestProjectsOfflineTaskNumberCollisionAndSlugDisambiguation 接收 t（双设备同步环境），无返回值。
// 编号、历史归属或别名发生分歧时失败。只通过宿主注册的公开仓储和同步入口观察两端结果。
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

	// 双端离线创建，初始展示号相同，稳定标识保持独立。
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

	// 同时创建别名相同但归属不同的两个项目。
	pA, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Dup A", Slug: "dup-app", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	pB, err := devB.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Dup B", Slug: "dup-app", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}

	// 两端依次读取对方操作，并回传重新分配后的标识。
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
	for _, row := range []*modprojects.Task{gotAA, gotAB, gotBA, gotBB} {
		if row.Number != 2 && (row.Work == nil || len(row.Work.PreviousNumbers) != 1 || row.Work.PreviousNumbers[0] != 2) {
			t.Fatal("改号后丢失双端共用的原始编号", row)
		}
	}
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

// TestProjectsOfflineNewerEditAndDeletePropagation 以 t（*testing.T）模拟双端离线编辑与乱序删除。
// 无返回值。旧内容覆盖新修改、子项遗漏、墓碑重放引起重复上传时失败。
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

	// 项目与任务墓碑由内核分别分配时钟，父项可能先到。第一轮必须处理任务，第二轮才能保证父项已重放。
	if err := devB.st.ProjectsStore().DeleteProject(proj.ID); err != nil {
		t.Fatal(err)
	}
	if rep, err := devB.eng.RunSync(ctx, nil); err != nil || rep.Error != "" {
		t.Fatal("发送项目删除失败", rep.Error, err)
	}
	if rep, err := devA.eng.RunSync(ctx, nil); err != nil || rep.Error != "" {
		t.Fatal("接收子项删除失败", rep.Error, err)
	}
	if _, err := devA.st.ProjectsStore().GetTask(tk.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatal("首轮遗漏任务墓碑", err)
	}
	be.ResetStats()
	if rep, err := devA.eng.RunSync(ctx, nil); err != nil || rep.Error != "" || be.UploadedBytes != 0 {
		t.Fatal("父项重放失败或触发重复上传", rep.Error, err, be.UploadedBytes)
	}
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
	adapterA := newProjectsAdapter(t, devA.st)
	records, err := adapterA.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: false})
	if err != nil {
		t.Fatal(err)
	}
	adapterC := newProjectsAdapter(t, devC.st)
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

// TestProjectsSyncDeployments 用 t（*testing.T）验证部署环境、实例同步、凭据隔离和删除归属。
// 无返回值。只有明确删除实例才产生部署墓碑，项目和主机操作均须保留其他设备的部署。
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

	host, err := devA.st.DeployStore().CreateHost(deploymodel.HostInput{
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
	dep, err := devA.st.DeployStore().CreateDeployment(deploymodel.Deployment{
		ProjectID:          proj.ID,
		HostID:             host.ID,
		InstanceName:       "primary",
		RemoteDir:          "/opt/dashbord/apps/webapi-primary",
		ProcessMode:        "systemd",
		ServiceName:        "dashbord-webapi-primary",
		ExecStart:          "./webapi --port 8080",
		RunUser:            "deploy",
		AutoStart:          true,
		EnvVars:            []deploymodel.EnvVar{{Key: "DB_PASS", Value: "secret-db-A"}},
		DockerConfig:       deploymodel.DockerConfig{BuildArgs: []deploymodel.EnvVar{{Key: "TOKEN", Value: "build-secret-A"}}},
		ConfigFiles:        []deploymodel.ConfigFile{{Path: "config.yaml", Content: "token: secret-A"}},
		SharedDirs:         []string{"logs"},
		SharedPaths:        []deploymodel.SharedPathRule{{Path: "data", Mode: deploymodel.SharedModeSeedOnce}},
		HealthCheckType:    "tcp",
		HealthCheckTarget:  "127.0.0.1:8080",
		HealthCheckTimeout: 20,
		CaddyEnabled:       true,
		CaddyConfig: deploymodel.CaddyConfig{
			Mode:          "domain",
			ListenAddr:    "api.example.com",
			BasicAuthUser: "admin",
			BasicAuthPass: "plain-pass-A",
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	assertBuildArgsHidden(t, devA, "deployment", dep.ID)
	// 本机实例不进入同步和备份。
	localDep, err := devA.st.DeployStore().CreateDeployment(deploymodel.Deployment{
		ProjectID:   proj.ID,
		HostID:      hostmodel.LocalHostID,
		ProcessMode: "process",
		ExecStart:   "./webapi --local",
	})
	if err != nil {
		t.Fatal(err)
	}

	// 主机与项目使用真实适配器，远端动作只提交模拟的成功证据。两端不能共享本机产物或发布日志。
	ds := devA.st.DeployStore()
	// 由部署所有者生成独立的环境记录。远端实例只携带稳定键，本机实例即使引用同一环境也不外发。
	env, err := ds.SaveEnvironment(ctx, delivery.Environment{ProjectID: proj.ID, Name: "灰度", Risk: "staging"}, "")
	if err != nil {
		t.Fatal(err)
	}
	dep, err = ds.AssignEnvironment(ctx, *dep, env)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = ds.AssignEnvironment(ctx, *localDep, env); err != nil {
		t.Fatal(err)
	}
	receipt, err := ds.CreateRelease(deploymodel.Release{DeploymentID: dep.ID, Action: "deploy", Status: "running"})
	if err != nil {
		t.Fatal(err)
	}
	// 仅当前版本的内容摘要跨设备传输，B 不应因此获得本机文件登记。
	digest := strings.Repeat("a", 64)
	if _, err := ds.CreateArtifact(deploymodel.Artifact{ID: "local-only-artifact", ProjectID: proj.ID, Version: "build", SHA256: digest}); err != nil {
		t.Fatal(err)
	}
	receipt.ArtifactID, receipt.Version = "local-only-artifact", "20261218-100000-abc123"
	if err := ds.BindRelease(*receipt); err != nil {
		t.Fatal(err)
	}
	receipt.Status, receipt.LogOutput = "success", "仅 A 可见"
	if _, err := ds.FinishRelease(*receipt, *dep, &delivery.Runtime{Version: receipt.Version, Status: "running", Message: "部署完成", Deployed: true}); err != nil {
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

	if history, err := devB.st.DeployStore().ListReleases(dep.ID, 10); err != nil || len(history) != 0 {
		t.Fatalf("设备 B 不应收到执行流水 %v %v", history, err)
	}
	// Remote deployment must arrive on B without secrets and with runtime_status="unknown".
	gotB, err := devB.st.DeployStore().GetDeployment(dep.ID)
	if err != nil {
		t.Fatalf("expected remote deployment on B, got err=%v", err)
	}
	if gotB.CurrentArtifactSHA256 != digest {
		t.Fatal("当前版本缺少可核对的内容摘要")
	}
	if _, err := devB.st.DeployStore().GetArtifact(receipt.ArtifactID); !errors.Is(err, store.ErrNotFound) {
		t.Fatal("本机包登记不应复制到设备 B")
	}
	if gotB.EnvironmentID != env.ID || gotB.EnvironmentName != env.Name || gotB.EnvironmentRisk != env.Risk {
		t.Fatal("部署环境与实例分配未共同到达 B")
	}
	if gotB.InstanceName != "primary" || gotB.RemoteDir != "/opt/dashbord/apps/webapi-primary" ||
		gotB.CurrentRelease != "20261218-100000-abc123" || gotB.LastDeployedAt == nil {
		t.Fatalf("unexpected deployment config/release on B: %+v", gotB)
	}
	if gotB.RuntimeStatus != "unknown" || gotB.LastStatusMsg != "" || gotB.LocalServiceID != "" {
		t.Fatalf("runtime fields must not sync to B: status=%q msg=%q svc=%q", gotB.RuntimeStatus, gotB.LastStatusMsg, gotB.LocalServiceID)
	}
	if len(gotB.DockerConfig.BuildArgs) != 0 || len(gotB.EnvVars) != 0 || len(gotB.ConfigFiles) != 0 || gotB.CaddyConfig.BasicAuthPass != "" {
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

	// 关闭凭据同步时保留乙端密钥。甲端修改配置后，乙端旧版本的探活不能证明新配置已生效。
	// 设备 B 只更名，设备 A 独立修改实例自启。两条记录分别合入后再复用下方零上传和备份断言。
	renamed := env
	renamed.Name = "区域灰度"
	if _, err := devB.st.DeployStore().SaveEnvironment(ctx, renamed, env.Name); err != nil {
		t.Fatal(err)
	}
	depBLocal := *gotB
	depBLocal.DockerConfig.BuildArgs = []deploymodel.EnvVar{{Key: "TOKEN", Value: "build-local-B"}}
	depBLocal.EnvVars = []deploymodel.EnvVar{{Key: "DB_PASS", Value: "local-B-secret"}}
	depBLocal.ConfigFiles = []deploymodel.ConfigFile{{Path: "config.yaml", Content: "token: local-B"}}
	depBLocal.CaddyConfig.BasicAuthPass = "local-B-pass"
	if _, err := devB.st.DeployStore().UpdateDeployment(dep.ID, depBLocal); err != nil {
		t.Fatal(err)
	}
	if err := devB.st.DeployStore().UpdateDeploymentRuntime(dep.ID, gotB.CurrentRelease, "running", "本地探活正常", false); err != nil {
		t.Fatal(err)
	}
	// 先确认乙端单独写入的探活确实可见，避免把从未采样的初始状态当成配置变更后失效。
	if observed, err := devB.st.DeployStore().GetDeployment(dep.ID); err != nil || observed.RuntimeStatus != "running" || observed.LastStatusMsg != "本地探活正常" {
		t.Fatal("乙端本机探活未生效", err)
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
	if len(gotB.DockerConfig.BuildArgs) != 1 || gotB.DockerConfig.BuildArgs[0].Value != "build-local-B" || len(gotB.EnvVars) != 1 || gotB.EnvVars[0].Value != "local-B-secret" ||
		len(gotB.ConfigFiles) != 1 || gotB.ConfigFiles[0].Content != "token: local-B" ||
		gotB.CaddyConfig.BasicAuthPass == "" {
		t.Fatalf("expected B local secrets preserved when sync_credentials=false, got env=%+v cfg=%+v pass=%q",
			gotB.EnvVars, gotB.ConfigFiles, gotB.CaddyConfig.BasicAuthPass)
	}
	if gotB.RuntimeStatus != "unknown" || gotB.LastStatusMsg != "" {
		t.Fatalf("接收新配置后应等待本机重新巡检，实际状态 %q，说明 %q", gotB.RuntimeStatus, gotB.LastStatusMsg)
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
	if gotB.CurrentArtifactSHA256 != "" {
		t.Fatal("切换到未知版本未清除旧摘要")
	}
	if gotB.CurrentRelease != "20261218-110000-def456" {
		t.Fatalf("expected new release synced to B, got %q", gotB.CurrentRelease)
	}
	if len(gotB.DockerConfig.BuildArgs) != 1 || gotB.DockerConfig.BuildArgs[0].Value != "build-secret-A" || len(gotB.EnvVars) != 1 || gotB.EnvVars[0].Value != "secret-db-A" ||
		len(gotB.ConfigFiles) != 1 || gotB.ConfigFiles[0].Content != "token: secret-A" {
		t.Fatalf("expected secrets synced when sync_credentials=true, got env=%+v cfg=%+v", gotB.EnvVars, gotB.ConfigFiles)
	}

	// Snapshot restore round-trip onto fresh Device C.
	devC := newProjectsTestDevice(t, be, "Mac-C", mods)
	devC.eng.Register(deploystore.NewHostsAdapter(devC.st.DeployStore()))
	adapterA := newProjectsAdapter(t, devA.st)
	records, err := adapterA.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		t.Fatal(err)
	}
	adapterC := newProjectsAdapter(t, devC.st)
	if _, err := adapterC.RestoreSnapshot(ctx, records, syncer.ApplyOpts{IncludeCredentials: true}); err != nil {
		t.Fatalf("RestoreSnapshot failed: %v", err)
	}
	gotC, err := devC.st.DeployStore().GetDeployment(dep.ID)
	if err != nil || gotC.EnvironmentID != env.ID || gotC.EnvironmentName != renamed.Name || gotC.EnvironmentRisk != env.Risk || gotC.CurrentRelease != "20261218-110000-def456" || len(gotC.DockerConfig.BuildArgs) != 1 || gotC.DockerConfig.BuildArgs[0].Value != "build-secret-A" || len(gotC.EnvVars) != 1 || gotC.EnvVars[0].Value != "secret-db-A" {
		t.Fatalf("restored deployment mismatch on C: err=%v dep=%+v", err, gotC)
	}
	if _, err := devC.st.DeployStore().GetDeployment(localDep.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("expected __local__ deployment excluded from snapshot, got err=%v", err)
	}

	// 仅显式删除部署实例才向另一端传播实例墓碑。
	dep2, err := devA.st.DeployStore().CreateDeployment(deploymodel.Deployment{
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

	// 主机仍被部署引用时拒绝删除，再次同步也不应清理另一端的实例。
	depHost, err := devA.st.DeployStore().CreateDeployment(deploymodel.Deployment{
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
	if err := devA.st.DeployStore().DeleteHost(host.ID); err == nil {
		t.Fatal("仍有关联实例时删除了机器")
	}
	for _, device := range []*testDevice{devA, devB} {
		if _, err := device.eng.RunSync(ctx, nil); err != nil {
			t.Fatal(err)
		}
		d, err := device.st.DeployStore().GetDeployment(depHost.ID)
		if err != nil || d.HostID != host.ID || d.HostMissing {
			t.Fatal("拒绝删除后仍丢失机器或部署绑定", err)
		}
	}

	// 项目删除只影响项目，不能清除任何设备上的实例或发送部署墓碑。
	host2, err := devA.st.DeployStore().CreateHost(deploymodel.HostInput{
		Name: "Prod-2", Host: "10.0.0.11", Port: 22, Username: "deploy", AuthType: "password", Password: "p",
	})
	if err != nil {
		t.Fatal(err)
	}
	proj2, err := devA.st.ProjectsStore().CreateProject(modprojects.Project{Name: "Worker", Slug: "worker", Kind: modprojects.ProjectKindDeploy})
	if err != nil {
		t.Fatal(err)
	}
	depProj, err := devA.st.DeployStore().CreateDeployment(deploymodel.Deployment{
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
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.st.ProjectsStore().GetProject(proj2.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatal("项目删除未同步", err)
	}
	for _, st := range []*store.Store{devA.st, devB.st} {
		instances, err := st.DeployStore().ListDeployments(proj2.ID, "")
		if err != nil || len(instances) != 1 || instances[0].ID != depProj.ID || instances[0].ProjectSlug != "" {
			t.Fatal("应保留不可执行的部署引用", err)
		}
		if _, err := st.DeployStore().GetDeploymentForSync(depProj.ID); err != nil {
			t.Fatal("备份遗漏失联部署", err)
		}
	}
	be.ResetStats()
	if _, err := devA.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := devB.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if be.UploadedBytes != 0 {
		t.Fatalf("失联部署触发重复上传 %d", be.UploadedBytes)
	}
}

// brokenProjectBackup 用正常备份格式装载无效任务，验证引擎如何处理适配器的恢复错误。
type brokenProjectBackup struct{ syncer.Adapter }

// ExportAll 在 ctx（context.Context）中用 opts（syncer.ExportOpts）导出原记录，再追加缺少父项的任务。
// 返回 []syncer.ChangeRecord 和原导出错误。只污染内存中的测试样本，不写业务表。
func (b brokenProjectBackup) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	records, err := b.Adapter.ExportAll(ctx, opts)
	if err != nil {
		return nil, err
	}
	return append(records, syncer.ChangeRecord{
		EntityType: "task", EntityID: "broken-task",
		Payload: []byte(`{"project_id":"missing-project","title":"损坏任务","number":1}`),
	}), nil
}

// TestProjectsFailedBackupKeepsBaseline 用 t（*testing.T）验证整机备份按模块恢复失败时保留本机数据和基线。
// 无返回值。通过内存后端运行真实备份和恢复，误报成功、重置基线或污染下一轮同步时失败。
func TestProjectsFailedBackupKeepsBaseline(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "A", mods)
	b := newProjectsTestDevice(t, be, "B", mods)
	ctx := t.Context()
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "原项目"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := b.eng.RunSync(ctx, nil); err != nil {
		t.Fatal(err)
	}
	before, err := b.st.GetSyncState(store.SyncModProjects, "project", p.ID)
	if err != nil || before == nil || before.BaseHLC == "" {
		t.Fatalf("缺少初始基线 %v", err)
	}
	// 仅将变更放入备份，避免常规拉取与恢复写入相互干扰。
	name := "备份中的名称"
	if _, err := a.st.ProjectsStore().UpdateProjectMeta(p.ID, modprojects.ProjectMeta{Name: &name}); err != nil {
		t.Fatal(err)
	}
	a.eng.Register(brokenProjectBackup{newProjectsAdapter(t, a.st)})
	backup, err := a.eng.CreateDeviceBackup(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.eng.RestoreDeviceBackup(ctx, backup["key"].(string), []string{store.SyncModProjects}); err == nil || !strings.Contains(err.Error(), "broken-task") {
		t.Fatalf("未定位到失败任务 %v", err)
	}
	after, err := b.st.GetSyncState(store.SyncModProjects, "project", p.ID)
	if err != nil || after == nil || after.BaseHLC != before.BaseHLC || after.BaseHash != before.BaseHash {
		t.Fatalf("失败后基线被修改 %v", err)
	}
	if got, err := b.st.ProjectsStore().GetProject(p.ID); err != nil || got.Name != p.Name {
		t.Fatalf("失败后原项目被覆盖 %v", err)
	}
	be.ResetStats()
	if _, err := b.eng.RunSync(ctx, nil); err != nil || be.UploadedBytes != 0 {
		t.Fatalf("失败后产生意外上传 %d 字节，错误 %v", be.UploadedBytes, err)
	}
}

// TestProjectsArchiveRoundTrip 用 t（*testing.T）验证真实批量路由与双设备同步，无返回值。
// 两端依次归档和恢复，远端未刷新、子项丢失或收敛后仍重复上传时失败。
func TestProjectsArchiveRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "Mac-A", mods)
	b := newProjectsTestDevice(t, be, "Linux-B", mods)
	st := a.st.ProjectsStore()
	p, err := st.CreateProject(modprojects.Project{Name: "保留", Slug: "keep"})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.CreateMilestone(modprojects.Milestone{ProjectID: p.ID, Title: "一期"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(modprojects.Task{ProjectID: p.ID, MilestoneID: ms.ID, Title: "待办"})
	if err != nil {
		t.Fatal(err)
	}

	// 两个方向都从各自数据库取当前版本，不共享本地缓存。第二轮保留同一 ID 与里程碑关系。
	for _, step := range []struct {
		from, to *testDevice
		action   string
	}{{a, b, "archive"}, {b, a, "unarchive"}} {
		src := step.from.st.ProjectsStore()
		current, err := src.GetProject(p.ID)
		if err != nil {
			t.Fatal(err)
		}
		body, err := json.Marshal(map[string]any{
			"action": step.action, "preview": false,
			"targets": []any{map[string]any{"id": p.ID, "updated_at": current.UpdatedAt}},
		})
		if err != nil {
			t.Fatal(err)
		}
		r := chi.NewRouter()
		modprojects.NewWithStore(src).Mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/batch/v2", strings.NewReader(string(body))))
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"ok":true`) {
			t.Fatal(w.Code, w.Body.String())
		}
		for _, dev := range []*testDevice{step.from, step.to} {
			if _, err := dev.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
		dst := step.to.st.ProjectsStore()
		got, err := dst.GetProject(p.ID)
		if err != nil || got.Archived != (step.action == "archive") {
			t.Fatal("归档状态未传播", step.action, err)
		}
		if _, err := dst.GetMilestone(ms.ID); err != nil {
			t.Fatal(err)
		}
		if got, err := dst.GetTask(task.ID); err != nil || got.MilestoneID != ms.ID {
			t.Fatal("任务关联丢失", err)
		}
		be.ResetStats()
		for _, dev := range []*testDevice{step.to, step.from} {
			if _, err := dev.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
		if be.UploadedBytes != 0 {
			t.Fatal("归档状态回环", be.UploadedBytes)
		}
	}
}

// TestProjectsBoardPositionRoundTrip 使用 t（*testing.T）和内存后端在两台设备间往返看板位置。
// 无返回值。若隐藏项顺序改变、相同操作在另一端重复建任务、任务状态丢失或同步回环则失败。
func TestProjectsBoardPositionRoundTrip(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "Mac-A", mods)
	b := newProjectsTestDevice(t, be, "Linux-B", mods)
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "看板"})
	if err != nil {
		t.Fatal(err)
	}
	// post 将 body（任意 JSON 请求）交给 dev（*testDevice）的 path（string）路由。
	// 返回响应体 []byte，编码或执行失败时终止测试，不依赖外部网络。
	post := func(dev *testDevice, path string, body any) []byte {
		t.Helper()
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		r := chi.NewRouter()
		modprojects.NewWithStore(dev.st.ProjectsStore()).Mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/projects-hub/"+p.ID+"/tasks"+path, strings.NewReader(string(data))))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	// syncPair 顺序同步传入的设备（*testDevice），无返回值，任意同步错误立即终止测试。
	syncPair := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if _, err := d.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	input := map[string]any{"title": "甲", "operation_id": "721fca76-a44b-4ce6-a969-19c74d507874"}
	var first modprojects.Task
	if err := json.Unmarshal(post(a, "", input), &first); err != nil {
		t.Fatal(err)
	}
	middle, err := a.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: p.ID, Title: "隐藏"})
	if err != nil {
		t.Fatal(err)
	}
	last, err := a.st.ProjectsStore().CreateTask(modprojects.Task{ProjectID: p.ID, Title: "乙"})
	if err != nil {
		t.Fatal(err)
	}
	syncPair(a, b)
	var replay modprojects.Task
	if err := json.Unmarshal(post(b, "", input), &replay); err != nil || replay.ID != first.ID {
		t.Fatal("操作未命中原任务", err)
	}
	// updated_at 是合入所在设备的本地版本。B 必须使用自己读取的两张卡片，不能挪用 A 的时间戳。
	localLast, err := b.st.ProjectsStore().GetTask(last.ID)
	if err != nil {
		t.Fatal(err)
	}
	post(b, "/position", map[string]any{
		"id": localLast.ID, "updated_at": localLast.UpdatedAt, "from": "todo", "to": "todo", "anchor_id": replay.ID, "anchor_version": replay.UpdatedAt,
	})
	syncPair(b, a)
	tasks, err := a.st.ProjectsStore().ListTasks(modprojects.TaskFilter{ProjectID: p.ID})
	if err != nil || len(tasks) != 3 || tasks[0].ID != last.ID || tasks[1].ID != first.ID || tasks[2].ID != middle.ID {
		t.Fatal("位置同步异常", err)
	}
	post(a, "/position", map[string]any{"id": tasks[0].ID, "updated_at": tasks[0].UpdatedAt, "from": "todo", "to": "done"})
	syncPair(a, b)
	if done, err := b.st.ProjectsStore().GetTask(last.ID); err != nil || done.DoneAt == nil || done.Status != "done" {
		t.Fatal("完成状态未同步", err)
	}
	be.ResetStats()
	syncPair(b, a)
	if be.UploadedBytes != 0 {
		t.Fatal("位置变更重复上传", be.UploadedBytes)
	}
}

// TestProjectsIssueImportRoundTrip 以 t（*testing.T）验证两台设备对同一来源的重试、编辑和删除，无返回值。
// 只访问回环模拟实例。若第二台设备按展示编号或描述判重、重放改变本地编辑或收敛后仍上传则失败。
func TestProjectsIssueImportRoundTrip(t *testing.T) {
	// 仅提供仓库和议题的公开只读数据。参数 w 为 http.ResponseWriter，r 为 *http.Request。
	// 无返回值，请求不在样本内时返回 404，避免模拟端误接受外部写入。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.Error(w, "只读", 405)
			return
		}
		switch r.URL.Path {
		case "/api/v1/repos/team/demo":
			_ = json.NewEncoder(w).Encode(map[string]int{"id": 77})
		case "/api/v1/repos/team/demo/issues", "/api/v1/repos/team/demo/issues/12":
			item := map[string]any{"id": 123456, "number": 12, "title": "模拟议题", "html_url": "http://" + r.Host + "/team/demo/issues/12"}
			if strings.HasSuffix(r.URL.Path, "/12") {
				_ = json.NewEncoder(w).Encode(item)
			} else {
				_ = json.NewEncoder(w).Encode([]any{item})
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "Mac-A", mods)
	b := newProjectsTestDevice(t, be, "Linux-B", mods)
	// 两端各自选择同一实例的本机账号，账号 ID 不应成为关联的一部分。
	for _, d := range []*testDevice{a, b} {
		if _, err := d.st.ProjectsStore().CreateGitAccount(modprojects.GitAccountInput{Name: "模拟", Provider: "gitea", BaseURL: server.URL}); err != nil {
			t.Fatal(err)
		}
	}
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "议题"})
	if err != nil {
		t.Fatal(err)
	}
	remote := server.URL + "/team/demo.git"
	if _, err := a.st.ProjectsStore().UpdateProjectMeta(p.ID, modprojects.ProjectMeta{RepoRemote: &remote}); err != nil {
		t.Fatal(err)
	}
	// syncBoth 按顺序同步设备列表（...*testDevice），无返回值，错误立即终止。
	syncBoth := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if _, err := d.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	// importOn 在 d（*testDevice）上预览并提交，existing（bool）表示是否期望重放。
	// 返回导入的项目任务，列表标记、任务键或创建结果不匹配时失败。
	importOn := func(d *testDevice, existing bool) modprojects.Task {
		t.Helper()
		router := chi.NewRouter()
		modprojects.NewWithStore(d.st.ProjectsStore()).Mount(router)
		path := "/projects-hub/" + p.ID + "/collab/issues"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		var preview struct{ Issues []modprojects.RemoteIssue }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.Issues) != 1 || preview.Issues[0].Imported != existing {
			t.Fatal(w.Code, w.Body.String())
		}
		key := preview.Issues[0].ImportID
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodPost, path+"/12/import-task/v2", strings.NewReader(`{"import_id":"`+key+`"}`)))
		var got struct {
			Task    modprojects.Task
			Existed bool
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Existed != existing || got.Task.ID != key {
			t.Fatal(w.Code, w.Body.String())
		}
		return got.Task
	}
	// 仅同步项目。两端在各自尚未拿到对方新任务时独立导入，再合并验证稳定主键。
	syncBoth(a, b)
	first := importOn(a, false)
	parallel := importOn(b, false)
	if first.ID != parallel.ID {
		t.Fatal("离线导入分配了不同任务标识")
	}
	syncBoth(a, b, a)
	for _, dev := range []*testDevice{a, b} {
		rows, err := dev.st.ProjectsStore().ListTasks(modprojects.TaskFilter{ProjectID: p.ID})
		if err != nil || len(rows) != 1 {
			t.Fatal("合并产生重复任务", len(rows), err)
		}
	}
	other := importOn(b, true)
	if first.ID != other.ID {
		t.Fatal("同一来源产生多个任务")
	}
	other.Title, other.Description = "B 修改", ""
	if _, err := b.st.ProjectsStore().UpdateTask(other.ID, other); err != nil {
		t.Fatal(err)
	}
	syncBoth(b, a)
	if got := importOn(a, true); got.Title != other.Title || got.Description != "" {
		t.Fatal("导入覆盖本地修改")
	}
	be.ResetStats()
	syncBoth(a, b)
	if be.UploadedBytes != 0 {
		t.Fatal("重放产生额外上传", be.UploadedBytes)
	}
	if err := a.st.ProjectsStore().DeleteTask(first.ID); err != nil {
		t.Fatal(err)
	}
	syncBoth(a, b)
	if _, err := b.st.ProjectsStore().GetTask(first.ID); !errors.Is(err, modprojects.ErrNotFound) {
		t.Fatal("任务墓碑未合入", err)
	}
}

// TestProjectsAccountRemoval 以 t（*testing.T）验证本机按旧标识解绑、偏好单独恢复和双端收敛。
// 无返回值，改绑被覆盖、失效账号被错误解析、漏发项目记录或远端合入回环时失败。
func TestProjectsAccountRemoval(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true, store.SyncModPreferences: true}
	a := newProjectsTestDevice(t, be, "account-A", mods)
	b := newProjectsTestDevice(t, be, "account-B", mods)
	acc, err := a.st.CreateGitAccount(store.GitAccountInput{Name: "test", Provider: store.GitProviderGitHub})
	if err != nil {
		t.Fatal(err)
	}
	src, dst := a.st.ProjectsStore(), b.st.ProjectsStore()
	p, err := src.CreateProject(modprojects.Project{Name: "related", GitAccountID: acc.ID})
	if err != nil {
		t.Fatal(err)
	}
	other, err := src.CreateProject(modprojects.Project{Name: "unrelated", GitAccountID: "another-account"})
	if err != nil {
		t.Fatal(err)
	}
	// syncBoth 无参数，先推送再拉取，任一端失败即终止，不复用实体缓存。
	syncBoth := func() {
		t.Helper()
		for _, device := range []*testDevice{a, b} {
			if _, err := device.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	syncBoth()
	if err = b.st.SyncDeleteGitAccount(acc.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := dst.GetProject(p.ID); err != nil || got.GitAccountID != acc.ID {
		t.Fatal("仅恢复偏好时改动了项目", err)
	}
	if err = a.st.DeleteGitAccount(acc.ID); err != nil {
		t.Fatal(err)
	}
	syncBoth()
	for _, ps := range []*modprojects.Store{src, dst} {
		if got, err := ps.GetProject(p.ID); err != nil || got.GitAccountID != "" {
			t.Fatal("解绑未同步", err)
		}
		if got, err := ps.GetProject(other.ID); err != nil || got.GitAccountID != "another-account" {
			t.Fatal("误改其他弱引用", err)
		}
	}
	be.ResetStats()
	syncBoth()
	if be.UploadedBytes != 0 {
		t.Fatal("账号删除引发回环", be.UploadedBytes)
	}
}

// TestProjectsDeploymentEditorSync 用 t（*testing.T）模拟两台机器先后打开部署配置编辑器，无返回值。
// 关闭凭据同步时远端只改普通字段。旧草稿必须冲突，本机构建参数和目录不受影响，收敛后不再上传。
func TestProjectsDeploymentEditorSync(t *testing.T) {
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModProjects: true}
	a := newProjectsTestDevice(t, be, "A", mods)
	b := newProjectsTestDevice(t, be, "B", mods)
	for _, d := range []*testDevice{a, b} {
		cfg, err := d.st.GetSyncSettings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.SyncCredentials = false
		if _, err := d.st.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}
	p, err := a.st.ProjectsStore().CreateProject(modprojects.Project{Name: "开发", Slug: "app", LocalDir: "/fixture/work", Kind: modprojects.ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	// save 接收设备 d（*testDevice）、草稿 edit（modprojects.Project）和预期状态 want（int）。
	// 无返回值。通过公开路由发起写入，序列化失败或状态不符时终止测试。
	save := func(d *testDevice, edit modprojects.Project, want int) {
		t.Helper()
		raw, err := json.Marshal(edit)
		if err != nil {
			t.Fatal(err)
		}
		r := chi.NewRouter()
		modprojects.NewWithStore(d.st.ProjectsStore()).Mount(r)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/projects-hub/deployment/v1/"+p.ID, strings.NewReader(string(raw))))
		if w.Code != want {
			t.Fatalf("保存返回 %d，期望 %d", w.Code, want)
		}
	}
	// exchange 接收按顺序同步的设备列表 ds（...*testDevice），无返回值，上传或下载失败时终止测试。
	exchange := func(ds ...*testDevice) {
		t.Helper()
		for _, d := range ds {
			if _, err := d.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	p.DefaultDockerConfig.BuildArgs = []modprojects.EnvVar{{Key: "TOKEN", Value: "a-only"}}
	save(a, *p, http.StatusOK)
	draft, err := a.st.ProjectsStore().GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	exchange(a, b)
	remote, err := b.st.ProjectsStore().GetProject(p.ID)
	if err != nil || remote.Kind != modprojects.ProjectKindDeploy || remote.LocalDir != "" || len(remote.DefaultDockerConfig.BuildArgs) != 0 {
		t.Fatalf("首次启用或隔离失败 %v", err)
	}
	remote.BuildCommand = "make release"
	save(b, *remote, http.StatusOK)
	exchange(b, a)
	save(a, *draft, http.StatusConflict)
	got, err := a.st.ProjectsStore().GetProject(p.ID)
	if err != nil || got.BuildCommand != remote.BuildCommand || got.LocalDir != p.LocalDir || len(got.DefaultDockerConfig.BuildArgs) != 1 || got.DefaultDockerConfig.BuildArgs[0].Value != "a-only" {
		t.Fatalf("远端配置、本机构建参数或目录丢失 %v", err)
	}
	be.ResetStats()
	exchange(a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("收敛后上传了 %d 字节", be.UploadedBytes)
	}
}
