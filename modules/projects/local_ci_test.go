// 本机检查的回归样本使用项目自有的临时工作树和内存票据。所有远端都是临时裸仓库。
package projects

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// ciFixture 接收 t（测试上下文），返回项目、共享运行记录的模块、工作树和真实脚本标识。独占测试库，保存失败立即终止。
func ciFixture(t *testing.T) (*Project, *Module, string, string) {
	t.Helper()
	p, st, ws := treeFixture(t)
	fixtureGit(t, ws.Base.Root, "config", "user.name", "fixture")
	fixtureGit(t, ws.Base.Root, "config", "user.email", "fixture@example.invalid")
	rows, err := st.saveProjectScripts(p.ID, []ProjectScript{{Name: "smoke", Command: "true"}, {Name: "watch", Command: "true"}}, "")
	if err != nil {
		t.Fatal(err)
	}
	p, err = st.GetProject(p.ID)
	if err != nil {
		t.Fatal(err)
	}
	return p, NewWithStore(st), ws.Base.Root, "custom-id:" + rows[0].ID
}

// runFixtureCI 接收 t（测试上下文）、m（模块）、p（项目）及 in（检查选择），返回已结束的真实运行号。等待有上限，失败不会自动重跑。
func runFixtureCI(t *testing.T, m *Module, p *Project, in localCIRequest) string {
	t.Helper()
	var view localCIView
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, &view) != 200 || view.Token == "" {
		t.Fatal("无法预览检查")
	}
	in.Token = view.Token
	var started RunInfo
	if repoBatchRequest(t, m, p.ID, "ci/check/launch", in, &started) != 200 || started.LocalCI != in.Purpose {
		t.Fatal("未启动检查", started)
	}
	m.runs.mu.Lock()
	run := m.runs.byID[started.ID]
	m.runs.mu.Unlock()
	if run == nil {
		t.Fatal("运行记录缺失")
	}
	select {
	case <-run.done:
	case <-time.After(10 * time.Second):
		m.stopScript(started.ID)
		t.Fatal("检查未结束")
	}
	if repoBatchRequest(t, m, p.ID, "ci/check/launch", in, nil) != 409 {
		t.Fatal("重复消费了检查授权")
	}
	in.Run, in.Token = started.ID, ""
	if repoBatchRequest(t, m, p.ID, "ci/check/result", in, &view) != 200 || view.Run != started.ID || view.Script.ID != in.Script {
		t.Fatal("未识别通过的检查")
	}
	return started.ID
}

// TestLocalCILaunchOnce 接收 t（*testing.T），在临时工作树移走元数据后尝试启动，无返回值。
// 取证失败时必须消耗授权，否则同一路径恢复后迟到的请求会启动用户以为已经失败的检查。
func TestLocalCILaunchOnce(t *testing.T) {
	p, m, dir, id := ciFixture(t)
	in := localCIRequest{Purpose: "manual", Script: id}
	var view localCIView
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, &view) != 200 || view.Token == "" {
		t.Fatal("无法预览检查")
	}
	in.Token = view.Token
	meta, old := filepath.Join(dir, ".git"), filepath.Join(dir, ".git-saved")
	if err := os.Rename(meta, old); err != nil {
		t.Fatal(err)
	}
	if repoBatchRequest(t, m, p.ID, "ci/check/launch", in, nil) == 200 {
		t.Fatal("缺少仓库时启动了脚本")
	}
	if err := os.Rename(old, meta); err != nil {
		t.Fatal(err)
	}
	if repoBatchRequest(t, m, p.ID, "ci/check/launch", in, nil) != 409 {
		t.Fatal("恢复仓库后旧确认仍有效")
	}
}

// TestLocalCIInputDrift 接收 t（临时仓库），无返回值。同路径同长度未跟踪内容改变、用途混用或运行历史重放被放行时失败。
func TestLocalCIInputDrift(t *testing.T) {
	p, m, dir, id := ciFixture(t)
	var list []Script
	if repoBatchRequest(t, m, p.ID, "ci/check/list", localCIRequest{}, &list) != 200 {
		t.Fatal("无法读取本地脚本")
	}
	for _, sc := range list {
		if sc.Long || sc.HasEnv {
			t.Fatal("不应允许的脚本", sc.ID)
		}
	}
	file := filepath.Join(dir, "input")
	if err := os.WriteFile(file, []byte("one"), 0600); err != nil {
		t.Fatal(err)
	}
	in := localCIRequest{Purpose: "manual", Script: id}
	var view localCIView
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, &view) != 200 {
		t.Fatal("预览失败")
	}
	if err := os.WriteFile(file, []byte("two"), 0600); err != nil {
		t.Fatal(err)
	}
	in.Token = view.Token
	if repoBatchRequest(t, m, p.ID, "ci/check/launch", in, nil) != 409 || len(m.projectRuns(p.ID)) != 0 {
		t.Fatal("内容变化后执行了旧批准")
	}
	in.Token = ""
	in.Run = runFixtureCI(t, m, p, in)
	if repoBatchRequest(t, m, p.ID, "scripts/run", map[string]string{"replay": in.Run}, nil) != 409 {
		t.Fatal("控制台重放复用了检查")
	}
	if _, err := m.verifyLocalCI(t.Context(), p, in.Run, "commit", "token", true); err == nil {
		t.Fatal("手动检查批准了提交")
	}
	if err := os.WriteFile(file, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if repoBatchRequest(t, m, p.ID, "ci/check/result", in, nil) != 409 {
		t.Fatal("内容变化未使结果失效")
	}
}

// TestLocalCICommit 接收 t（临时仓库），无返回值。有未暂存内容、脚本过期或旧回执跨次执行时失败。用户钩子仅比较原文，不安装可执行文件。
func TestLocalCICommit(t *testing.T) {
	p, m, dir, id := ciFixture(t)
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("user hook"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "new-file"), []byte("content"), 0600); err != nil {
		t.Fatal(err)
	}
	in := localCIRequest{Purpose: "commit", Script: id, History: "draft"}
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, nil) != 409 {
		t.Fatal("未跟踪文件参与了提交前检查")
	}
	fixtureGit(t, dir, "add", "new-file")
	intent := repository.HistoryIntent{Action: "commit", Message: "checked"}
	var plan historyPlan
	if repoBatchRequest(t, m, p.ID, "git/history/preview", intent, &plan) != 200 {
		t.Fatal("无法预览提交")
	}
	in.History = plan.Token
	run := runFixtureCI(t, m, p, in)
	cmd := historyCommand{HistoryIntent: intent, Token: plan.Token, LocalCI: run}
	if repoBatchRequest(t, m, p.ID, "git/history", cmd, nil) != 200 || fixtureGit(t, dir, "log", "-1", "--format=%s") != "checked" {
		t.Fatal("未提交检查通过的内容")
	}
	if repoBatchRequest(t, m, p.ID, "ci/check/result", localCIRequest{Purpose: "commit", History: plan.Token, Run: run}, nil) != 409 {
		t.Fatal("已使用的回执仍有效")
	}
	if got, err := os.ReadFile(hook); err != nil || string(got) != "user hook" {
		t.Fatal("用户钩子被修改", err)
	}
}

// TestLocalCIPush 接收 t（临时仓库），无返回值。上游或工作树变化时拒绝，成功后要求本地裸仓库指向已审阅的完整提交。
func TestLocalCIPush(t *testing.T) {
	p, m, dir, id := ciFixture(t)
	remote := filepath.Join(filepath.Dir(dir), "ci-upstream.git")
	fixtureGit(t, dir, "init", "--bare", "-b", "main", remote)
	fixtureGit(t, dir, "remote", "add", "origin", remote)
	fixtureGit(t, dir, "push", "-u", "origin", "main")
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "checked")
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	run := runFixtureCI(t, m, p, localCIRequest{Purpose: "push", Script: id})
	fixtureGit(t, dir, "config", "branch.main.merge", "refs/heads/other")
	if _, err := m.verifyLocalCI(t.Context(), p, run, "push", "", false); err == nil {
		t.Fatal("更换上游后检查仍有效")
	}
	fixtureGit(t, dir, "config", "branch.main.merge", "refs/heads/main")
	if _, err := m.verifyLocalCI(t.Context(), p, run, "push", "", false); err == nil {
		t.Fatal("还原上游后复用了失效的检查结果")
	}
	run = runFixtureCI(t, m, p, localCIRequest{Purpose: "push", Script: id})
	var result struct {
		OK bool `json:"ok"`
	}
	if repoBatchRequest(t, m, p.ID, "git/push", map[string]string{"local_ci": run}, &result) != 200 || !result.OK || fixtureGit(t, remote, "rev-parse", "refs/heads/main") != head {
		t.Fatal("未推送预览中的提交")
	}
}
