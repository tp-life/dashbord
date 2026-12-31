// 本机检查的回归样本使用项目自有的临时工作树和内存票据。所有远端都是临时裸仓库。
package projects

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// localCITestContext 接收 t（*testing.T），返回带本机请求身份的测试上下文，无错误。
// 直接调用取证函数时也要带上原身份，避免因缺少请求被提前拒绝而掩盖分支漂移和回执重放。
func localCITestContext(t *testing.T) context.Context {
	t.Helper()
	return context.WithValue(t.Context(), localCIReaderKey{}, httptest.NewRequest("POST", "/", nil))
}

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
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, &view) != 200 || view.Token == "" ||
		view.Project != p.ID || view.Purpose != in.Purpose || view.History != in.History || view.Script.ID != in.Script {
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
	// 使用新的响应对象，避免 JSON 省略的字段沿用上次预览内容掩盖错位或票据泄漏。
	var result localCIView
	if repoBatchRequest(t, m, p.ID, "ci/check/result", in, &result) != 200 || result.Run != started.ID || result.Script.ID != in.Script ||
		result.Project != p.ID || result.Purpose != in.Purpose || result.History != in.History || result.Token != "" || result.Digest != view.Digest {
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
	if repoBatchRequest(t, m, p.ID, "ci/check/list", in, nil) != 409 ||
		repoBatchRequest(t, m, p.ID, "ci/check/launch", in, nil) != 409 {
		t.Fatal("提交到错误步骤的批准可以重放")
	}
	in.Token = ""
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, &view) != 200 {
		t.Fatal("无法重新预览检查")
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

// TestLocalCIWindow 接收 t（*testing.T），无返回值。临时仓库和脚本保持不变，只有工作台用户和启用周期变化。
// 跨用户启动、借用成功记录、误耗他人回执或停用后继续放行均会导致失败。
func TestLocalCIWindow(t *testing.T) {
	p, m, _, id := ciFixture(t)
	owner := "first"
	// 接收当前请求（*http.Request），返回模拟的用户标识，无错误。测试串行切换，不与后台任务共享可变状态。
	m.DraftOwner = func(*http.Request) string { return owner }
	in := localCIRequest{Purpose: "manual", Script: id}
	var view localCIView
	if repoBatchRequest(t, m, p.ID, "ci/check/preview", in, &view) != 200 || view.Token == "" {
		t.Fatal("未取得原用户的启动批准")
	}
	in.Token = view.Token
	owner = "second"
	if repoBatchRequest(t, m, p.ID, "ci/check/launch", in, nil) != 409 {
		t.Fatal("切换用户后仍可启动")
	}
	owner = "first"
	in.Token = ""
	in.Run = runFixtureCI(t, m, p, in)
	owner = "second"
	if repoBatchRequest(t, m, p.ID, "ci/check/result", in, nil) != 409 {
		t.Fatal("向另一用户交付检查证据")
	}
	owner = "first"
	if repoBatchRequest(t, m, p.ID, "ci/check/result", in, nil) != 200 {
		t.Fatal("查询他人检查误耗原回执")
	}
	m.setExecutionEnabled(false)
	m.setExecutionEnabled(true)
	if repoBatchRequest(t, m, p.ID, "ci/check/result", in, nil) != 409 {
		t.Fatal("恢复后沿用停用前的检查")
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
	other := in
	other.Script = "other"
	if repoBatchRequest(t, m, p.ID, "ci/check/result", other, nil) != 409 {
		t.Fatal("为其他脚本交付了成功回执")
	}
	if repoBatchRequest(t, m, p.ID, "scripts/run", map[string]string{"replay": in.Run}, nil) != 409 {
		t.Fatal("控制台重放复用了检查")
	}
	if _, err := m.verifyLocalCI(localCITestContext(t), p, in.Run, "commit", "token", true); err == nil {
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
	// 用户勾选了检查但客户端还没收到运行号，不能用空值降级成普通提交。
	for _, missing := range []any{"", nil} {
		body := map[string]any{"action": "commit", "message": intent.Message, "token": plan.Token, "local_ci": missing}
		if repoBatchRequest(t, m, p.ID, "git/history", body, nil) != 400 {
			t.Fatal("缺少运行号仍能提交")
		}
	}
	cmd := historyCommand{HistoryIntent: intent, Token: plan.Token, LocalCI: localCIRunID(run)}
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

// TestLocalCICommitHook 接收 t（*testing.T），无返回值。使用临时仓库的自定义钩子目录，禁止接触开发者仓库。
// 钩子写入的文件应被 Git 正常提交，但不能报告已通过原始检查，也不能自动回滚或复用回执。
func TestLocalCICommitHook(t *testing.T) {
	p, m, dir, id := ciFixture(t)
	hooks := t.TempDir()
	fixtureGit(t, dir, "config", "core.hooksPath", hooks)
	// 仅在该临时仓库中模拟格式化工具，覆盖暂存内容后返回成功。
	const hook = "#!/bin/sh\n# 模拟在提交前更新生成文件的工具。\nprintf 'formatted\\n' > checked && git add -- checked\n"
	path := filepath.Join(hooks, "pre-commit")
	if err := os.WriteFile(path, []byte(hook), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "checked"), []byte("original\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "checked")
	intent := repository.HistoryIntent{Action: "commit", Message: "hook"}
	var plan historyPlan
	if repoBatchRequest(t, m, p.ID, "git/history/preview", intent, &plan) != 200 {
		t.Fatal("无法预览提交")
	}
	in := localCIRequest{Purpose: "commit", History: plan.Token, Script: id}
	in.Run = runFixtureCI(t, m, p, in)
	cmd := historyCommand{HistoryIntent: intent, Token: plan.Token, LocalCI: localCIRunID(in.Run)}
	if repoBatchRequest(t, m, p.ID, "git/history", cmd, nil) != 409 || fixtureGit(t, dir, "show", "HEAD:checked") != "formatted" {
		t.Fatal("未保留钩子行为或把改写后的提交误报为已检查")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != hook {
		t.Fatal("自定义钩子被替换", err)
	}
	if run := m.localCIRun(p.ID, in.Run, "commit"); run == nil || !run.ci.used.Load() {
		t.Fatal("提交已写入，但原检查未被消费")
	}
}

// TestLocalCIPush 接收 t（临时仓库），无返回值。上游或工作树变化时拒绝，成功后要求本地裸仓库指向已审阅的完整提交。
func TestLocalCIPush(t *testing.T) {
	p, m, dir, id := ciFixture(t)
	remote := filepath.Join(filepath.Dir(dir), "ci-upstream.git")
	fixtureGit(t, dir, "init", "--bare", "-b", "main", remote)
	fixtureGit(t, dir, "remote", "add", "origin", remote)
	fixtureGit(t, dir, "push", "-u", "origin", "main")
	// 在生成第一份检查前同步本机远端，避免之后刷新项目时更新绑定版本，掩盖单独的远端漂移。
	m.syncRemote(t.Context(), p, dir)
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "checked")
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	run := runFixtureCI(t, m, p, localCIRequest{Purpose: "push", Script: id})
	fixtureGit(t, dir, "config", "branch.main.merge", "refs/heads/other")
	if _, err := m.verifyLocalCI(localCITestContext(t), p, run, "push", "", false); err == nil {
		t.Fatal("更换上游后检查仍有效")
	}
	fixtureGit(t, dir, "config", "branch.main.merge", "refs/heads/main")
	if _, err := m.verifyLocalCI(localCITestContext(t), p, run, "push", "", false); err == nil {
		t.Fatal("还原上游后复用了失效的检查结果")
	}
	run = runFixtureCI(t, m, p, localCIRequest{Purpose: "push", Script: id})
	var result struct {
		OK bool `json:"ok"`
	}
	// 直接移动临时裸仓库的引用，本机跟踪分支不动，只有真实远端探测能发现漂移。
	old := fixtureGit(t, remote, "rev-parse", "refs/heads/main")
	fixtureGit(t, remote, "config", "user.name", "fixture")
	fixtureGit(t, remote, "config", "user.email", "fixture@example.invalid")
	other := fixtureGit(t, remote, "commit-tree", old+"^{tree}", "-p", old, "-m", "concurrent")
	fixtureGit(t, remote, "update-ref", "refs/heads/main", other, old)
	if repoBatchRequest(t, m, p.ID, "git/push", map[string]string{"local_ci": run}, &result) != 200 || result.OK {
		t.Fatal("远端已变化却仍推送")
	}
	fixtureGit(t, remote, "update-ref", "refs/heads/main", old, other)
	if _, err := m.verifyLocalCI(localCITestContext(t), p, run, "push", "", false); err == nil {
		t.Fatal("远端移回原提交后旧回执仍有效")
	}
	// 在仓库外创建独立的测试钩子。第一次拒绝写入，显式放行后只接受重新检查得到的新回执。
	hooks := t.TempDir()
	fixtureGit(t, dir, "config", "core.hooksPath", hooks)
	hook := filepath.Join(hooks, "pre-push")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n# 记录 Git 实际调用并要求测试显式放行。\necho called >> \"$0.calls\"\ntest -f \"$0.allow\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	run = runFixtureCI(t, m, p, localCIRequest{Purpose: "push", Script: id})
	if repoBatchRequest(t, m, p.ID, "git/push", map[string]string{"local_ci": run}, &result) != 200 || result.OK ||
		fixtureGit(t, remote, "rev-parse", "refs/heads/main") != old {
		t.Fatal("推送绕过了原有钩子")
	}
	if err := os.WriteFile(hook+".allow", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := m.verifyLocalCI(localCITestContext(t), p, run, "push", "", false); err == nil {
		t.Fatal("钩子拒绝推送后仍可重放旧回执")
	}
	run = runFixtureCI(t, m, p, localCIRequest{Purpose: "push", Script: id})
	if repoBatchRequest(t, m, p.ID, "git/push", map[string]string{"local_ci": run}, &result) != 200 || !result.OK || fixtureGit(t, remote, "rev-parse", "refs/heads/main") != head {
		t.Fatal("未推送预览中的提交")
	}
	if got, err := os.ReadFile(hook + ".calls"); err != nil || string(got) != "called\ncalled\n" {
		t.Fatal("推送钩子调用次数不符", err)
	}
}
