// 项目回收回归使用项目自有迁移库，借路由验证预检、出站恢复、跨版本删除保护和批次隔离。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/release"
	"github.com/tp-life/workbench/syncer"
)

// TestProjectRecycleBatch 接收 t（*testing.T）管理隔离仓储，无返回值。
// 旧预览可提交、执行中可回收、父项登记重复、子项被永久移除或独立批次被恢复时均失败。
func TestProjectRecycleBatch(t *testing.T) {
	ctx := t.Context()
	wb, st := openTestProjectsStore(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "local.txt")
	if err := os.WriteFile(file, []byte("本机资料"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject(Project{Name: "批次", LocalDir: dir, DefaultRemoteDir: "/srv/example"})
	if err != nil {
		t.Fatal(err)
	}
	m, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "一期"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "可见任务"})
	if err != nil {
		t.Fatal(err)
	}
	hidden, err := st.CreateTask(Task{ProjectID: p.ID, Title: "独立回收"})
	if err != nil {
		t.Fatal(err)
	}
	if err = st.changeRecycle(ctx, "task", hidden.ID, removalVersion{p.ID, hidden.UpdatedAt}, ""); err != nil {
		t.Fatal(err)
	}
	plan := release.Plan{ProjectID: p.ID, Version: "v1.0.0", Target: strings.Repeat("a", 64), SHA: strings.Repeat("b", 40)}
	if _, err = st.saveReleasePlan(plan); err != nil {
		t.Fatal(err)
	}

	// preview 无参数，返回当前脱敏摘要。读取失败、暴露路径或未提供确认标记时终止。
	preview := func() projectImpact {
		t.Helper()
		var out projectImpact
		w := taskRequest(t, st, http.MethodGet, p.ID+"/recycle/preview", nil)
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Token == "" || strings.Contains(w.Body.String(), dir) || strings.Contains(w.Body.String(), "/srv/example") {
			t.Fatal("预览失败或包含本机信息", w.Code, w.Body.String())
		}
		return out
	}
	// submit 按预览 value（projectImpact）、action（动作）提交一次，期望状态 want（int）。无返回值，状态不符失败。
	submit := func(value projectImpact, action string, want int) {
		t.Helper()
		w := taskRequest(t, st, http.MethodPost, p.ID+"/recycle/project", map[string]string{"action": action, "batch": value.Batch, "token": value.Token})
		if w.Code != want {
			t.Fatal(action, w.Code, w.Body.String())
		}
		// 在回收、恢复与冲突返回时各自检查，防止恢复步骤掩盖回收时误删文件的问题。
		if data, err := os.ReadFile(file); err != nil || string(data) != "本机资料" {
			t.Fatal("回收操作改动了本机文件", action, err)
		}
	}
	submit(projectImpact{}, "recycle", 428)
	module := NewWithStore(st)
	module.busy[p.ID] = "pull"
	busy, _, err := module.previewProject(ctx, p.ID, module.confirmationFor(&http.Request{}))
	if err != nil || busy.Active != 1 || !errors.Is(module.changeProject(ctx, p.ID, busy.Token, "", module.confirmationFor(&http.Request{})), errProjectBusy) {
		t.Fatal("未阻止执行中回收", err)
	}
	// 使用同一项目、同一库及同一组成员，只有请求身份改变。另一工作台不能借用本机窗口的预览。
	before := preview()
	other := NewWithStore(st)
	// 接收已鉴权请求，返回模拟工作台身份，无异常。与本机路由隔离，不改变项目正文。
	other.DraftOwner = func(*http.Request) string { return "other" }
	if code := repoBatchRequest(t, other, p.ID, "recycle/project", map[string]string{"action": "recycle", "token": before.Token}, nil); code != http.StatusConflict {
		t.Fatal("接受另一身份的回收确认", code)
	}
	st.restoreEpoch.Add(1)
	submit(before, "recycle", http.StatusConflict)
	old := preview()
	if old.Tasks != 1 || old.Milestones != 1 || old.Plans != 1 || old.Independent != 1 || old.Deployment != nil {
		t.Fatal("影响统计错误", old)
	}
	task.MilestoneID = m.ID
	if _, err = st.UpdateTask(task.ID, *task); err != nil {
		t.Fatal(err)
	}
	submit(old, "recycle", 409)
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 模拟内核暂时无法登记。业务提交仍有效，恢复登记只补项目一条更新，不为每个子项制造出站。
	wb.SetSyncHook(func(string, string, string, bool) error { return errors.New("模拟登记失败") })
	submit(preview(), "recycle", 202)
	if err = st.requireRemovalReceipts(); err == nil {
		t.Fatal("遗漏项目登记故障")
	}
	wb.SetSyncHook(nil)
	for range 2 {
		if err = NewStore(wb).recoverRecycles(); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(rows) != 1 || rows[0].EntityType != "project" || rows[0].EntityID != p.ID || rows[0].Deleted {
		t.Fatal("错误出站", err)
	}
	if _, err = st.GetProject(p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("回收后仍可见", err)
	}
	if _, err = st.GetTask(task.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("回收后仍可编辑子项", err)
	}
	if plans, err := st.releasePlans(p.ID); err != nil || len(plans) != 0 {
		t.Fatal("版本计划未隐藏", err)
	}
	if _, err = st.CreateTask(Task{ProjectID: p.ID, Title: "迟到创建"}); !errors.Is(err, ErrNotFound) {
		t.Fatal("隐藏后仍可新增任务", err)
	}

	// 父批次遮挡时收到的旧协议删除可能先于新版项目消息到达，不能让任何一种子项永久丢失。
	a := NewProjectsAdapter(st)
	for kind, id := range map[string]string{"project": p.ID, "task": task.ID, "milestone": m.ID, "release_plan": plan.ID()} {
		res, err := a.ApplyRemote(ctx, syncer.ChangeRecord{EntityType: kind, EntityID: id, HLC: "1800000000000-00001-peer", Deleted: true}, nil, syncer.ApplyOpts{})
		if err != nil || !res.NeedsPush || res.Conflict == nil {
			t.Fatal("旧墓碑未拦截", kind, err)
		}
	}
	restore := preview()
	if restore.Batch == "" || restore.Changed != 0 {
		t.Fatal("批次或成员异常")
	}
	// 即使外部部署不可见，仍应列出全部成员及独立批次，同时给出无法确认的原因。
	path := p.ID + "/recycle/cleanup?" + url.Values{"kind": {"project"}, "id": {p.ID}, "batch": {restore.Batch}}.Encode()
	check := taskRequest(t, st, http.MethodGet, path, nil)
	var report cleanupSummary
	if check.Code != 200 || check.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(check.Body.Bytes(), &report) != nil ||
		report.Affected != 5 || report.Independent != 1 || !slices.Contains(report.Blockers, "independent") ||
		!slices.Contains(report.Blockers, "deployment_unknown") || !slices.Contains(report.Blockers, "unknown_devices") {
		t.Fatal("清理范围或缺失能力提示错误", check.Code, check.Body.String())
	}
	stale := restore
	stale.Batch = "旧批次"
	submit(stale, "restore", 409)
	submit(restore, "restore", 200)
	if restored, err := st.GetProject(p.ID); err != nil || restored.LocalDir != dir || restored.DefaultRemoteDir != "/srv/example" {
		t.Fatal("项目恢复后原路径配置丢失", err)
	}
	if check = taskRequest(t, st, http.MethodGet, path, nil); check.Code != 409 {
		t.Fatal("恢复后仍能检查旧批次", check.Code)
	}
	submit(restore, "restore", 409)
	got, err := st.GetTask(task.ID)
	if err != nil || got.MilestoneID != m.ID || got.Number != task.Number {
		t.Fatal("任务身份或归属丢失", err)
	}
	if _, err = st.GetTask(hidden.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("独立回收项被恢复", err)
	}
	if plans, err := st.releasePlans(p.ID); err != nil || len(plans) != 1 || plans[0] != plan {
		t.Fatal("版本计划未保留", err)
	}
}
