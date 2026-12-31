// 多仓库回归使用独立临时目录和本地裸仓库，禁止读取用户远端、启动图形程序或调用公网服务。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// repoBatchRequest 接收 t（测试上下文）、m（共享票据的项目实例）、id、path（请求目标）、body（输入）及 reply（可选接收对象）。
// 返回 HTTP 状态，编码或解码失败立即终止。所有请求使用同一模块实例，模拟浏览器丢失回执后重新查询。
func repoBatchRequest(t *testing.T, m *Module, id, path string, body, reply any) int {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	m.Mount(router)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, httptest.NewRequest("POST", "/projects-hub/"+id+"/"+path, bytes.NewReader(raw)))
	if reply != nil && response.Code == 200 {
		if err = json.Unmarshal(response.Body.Bytes(), reply); err != nil {
			t.Fatal(err)
		}
	}
	return response.Code
}

// repoBatchApprove 接收 t（测试上下文）、m（模块）、p（项目）、action（动作）及 target（目标），返回仅含票据的请求，预览受阻时失败。
func repoBatchApprove(t *testing.T, m *Module, p *Project, action repository.BatchAction, target string) repoBatchChoice {
	t.Helper()
	var plan repoBatchPlan
	in := repoBatchChoice{Action: action, Target: target, Version: p.UpdatedAt}
	if repoBatchRequest(t, m, p.ID, "batch/preview", in, &plan) != 200 || plan.Ticket == "" || plan.ID != p.ID || plan.Group == "" || plan.Action != action || !plan.Version.Equal(p.UpdatedAt) {
		t.Fatal("未取得确认", plan)
	}
	return repoBatchChoice{Ticket: plan.Ticket}
}

// TestRepoBatchSwitchReceipt 接收 t（测试上下文），无返回值。确认后出现文件、跨入口消费、版本过期或完成后重放都会触发断言。
func TestRepoBatchSwitchReceipt(t *testing.T) {
	p, st, ws := treeFixture(t)
	m := NewWithStore(st)
	fixtureGit(t, ws.Base.Root, "branch", "topic")
	ticket := repoBatchApprove(t, m, p, repository.BatchSwitch, "topic")
	if repoBatchRequest(t, m, p.ID, "scripts/run", map[string]string{"batch_ticket": ticket.Ticket}, nil) != 409 {
		t.Fatal("命令入口消费了切换票据")
	}
	path := filepath.Join(ws.Base.Root, "draft")
	if err := os.WriteFile(path, []byte("保留"), 0600); err != nil {
		t.Fatal(err)
	}
	var result repoBatchResult
	if repoBatchRequest(t, m, p.ID, "batch/apply", ticket, &result) != 200 || result.Outcome != "skipped" || fixtureGit(t, ws.Base.Root, "branch", "--show-current") != "main" {
		t.Fatal("旧批准覆盖未跟踪内容", result)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	ticket = repoBatchApprove(t, m, p, repository.BatchSwitch, "topic")
	if repoBatchRequest(t, m, p.ID, "batch/apply", ticket, &result) != 200 || result.Outcome != "success" || fixtureGit(t, ws.Base.Root, "branch", "--show-current") != "topic" {
		t.Fatal("分支切换失败", result)
	}
	fixtureGit(t, ws.Base.Root, "switch", "main")
	for _, path := range []string{"batch/result", "batch/apply"} {
		var duplicate repoBatchResult
		if repoBatchRequest(t, m, p.ID, path, ticket, &duplicate) != 200 || duplicate != result || fixtureGit(t, ws.Base.Root, "branch", "--show-current") != "main" {
			t.Fatal("读取回执重复执行", duplicate)
		}
	}
}

// TestRepoBatchScriptApproval 接收 t（测试上下文），无返回值。清单变化必须使旧授权失效，脚本退出失败不可误报成功，重放不能再次启动。
func TestRepoBatchScriptApproval(t *testing.T) {
	p, st, ws := treeFixture(t)
	m := NewWithStore(st)
	file := filepath.Join(ws.Base.Root, "Makefile")
	if err := os.WriteFile(file, []byte("test:\n\ttrue\n"), 0600); err != nil {
		t.Fatal(err)
	}
	ticket := repoBatchApprove(t, m, p, repository.BatchTest, "make:test")
	if repoBatchRequest(t, m, p.ID, "batch/apply", ticket, nil) != 409 {
		t.Fatal("Git 入口执行了测试命令")
	}
	if err := os.WriteFile(file, []byte("test:\n\tfalse\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var result repoBatchResult
	if repoBatchRequest(t, m, p.ID, "scripts/run", map[string]string{"batch_ticket": ticket.Ticket}, &result) != 200 || result.Outcome != "skipped" || len(m.projectRuns(p.ID)) != 0 {
		t.Fatal("旧批准启动了变化后的目标", result)
	}
	ticket = repoBatchApprove(t, m, p, repository.BatchTest, "make:test")
	for range 2 {
		if repoBatchRequest(t, m, p.ID, "scripts/run", map[string]string{"batch_ticket": ticket.Ticket}, &result) != 200 || result.Outcome != "failed" || result.Run == "" {
			t.Fatal("脚本退出状态丢失", result)
		}
	}
	if len(m.projectRuns(p.ID)) != 1 {
		t.Fatal("票据重放再次启动了命令")
	}
}

// TestRepoBatchRemote 接收 t（测试上下文），无返回值。通过本地裸仓库核对抓取、明确分支推送和远端提交回读，不接触公网。
func TestRepoBatchRemote(t *testing.T) {
	p, st, ws := treeFixture(t)
	m := NewWithStore(st)
	root := ws.Base.Root
	remote := filepath.Join(filepath.Dir(root), "upstream.git")
	fixtureGit(t, root, "init", "--bare", "-b", "main", remote)
	fixtureGit(t, root, "remote", "add", "origin", remote)
	fixtureGit(t, root, "push", "-u", "origin", "main")
	fixtureGit(t, root, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "ahead")
	head := fixtureGit(t, root, "rev-parse", "HEAD")
	for _, action := range []repository.BatchAction{repository.BatchFetch, repository.BatchPush} {
		in := repoBatchApprove(t, m, p, action, "")
		var result repoBatchResult
		if repoBatchRequest(t, m, p.ID, "batch/apply", in, &result) != 200 || result.Outcome != "success" {
			t.Fatal(action, result)
		}
	}
	if fixtureGit(t, remote, "rev-parse", "refs/heads/main") != head {
		t.Fatal("实际远端未指向批准的提交")
	}
}

// TestRepoBatchTicketScope 接收 t（测试上下文），无返回值。错误入口不得消耗执行权，
// 停用、恢复和命令撤权不得复活待确认操作，也不能丢失已认领操作的最终回执。
func TestRepoBatchTicketScope(t *testing.T) {
	m := &Module{}
	ledger := &m.repoBatches
	choice := repoBatchChoice{Action: repository.BatchBuild, access: m.batchAccess()}
	ticket, err := ledger.issue("one", choice, "digest")
	if err != nil {
		t.Fatal(err)
	}
	script, git := true, false
	if _, _, err = ledger.read("two", ticket, &script); err == nil {
		t.Fatal("跨项目取票")
	}
	if _, _, err = ledger.read("one", ticket, &git); err == nil {
		t.Fatal("错误入口取票")
	}
	if _, first, err := ledger.read("one", ticket, nil); first || err != nil {
		t.Fatal("只读消耗执行权")
	}
	if _, first, err := ledger.read("one", ticket, &script); !first || err != nil {
		t.Fatal("首次取票失败")
	}
	if row, first, err := ledger.read("one", ticket, &script); first || err != nil || row.result.Outcome != "running" {
		t.Fatal("重复消费票据")
	}
	unused, err := ledger.issue("one", choice, "digest")
	if err != nil {
		t.Fatal(err)
	}
	m.setExecutionEnabled(false)
	if m.batchAccess() != "" {
		t.Fatal("停用时仍可申请预览")
	}
	// 停用时允许已经结束的真实进程登记结果。恢复后未用票据和迟到的旧预览都不可再执行。
	ledger.record(ticket, repoBatchResult{ID: "one", Outcome: "success"})
	m.setExecutionEnabled(true)
	if m.batchAuthorized(choice.access) {
		t.Fatal("恢复后旧授权仍然有效")
	}
	if _, _, err := ledger.read("one", unused, &script); err == nil {
		t.Fatal("重新启用后复用了旧确认")
	}
	if _, err := ledger.issue("one", choice, "digest"); err == nil {
		t.Fatal("迟到的旧预览仍然签发了票据")
	}
	choice.access = m.batchAccess()
	unused, err = ledger.issue("one", choice, "digest")
	if err != nil {
		t.Fatal(err)
	}
	// 模拟仅撤回命令能力。接收能力名字符串，返回布尔许可，不改变项目开关。
	m.hostAllows = func(capability string) bool { return capability != "projects.scripts" }
	if m.batchAccess() != "" {
		t.Fatal("命令权限拒绝后仍可执行")
	}
	m.hostAllows = nil
	if _, _, err := ledger.read("one", unused, &script); err == nil || m.batchAuthorized(choice.access) {
		t.Fatal("命令权限恢复后旧票据仍可执行")
	}
	ledger.record(ticket, repoBatchResult{ID: "one", Outcome: "failed"})
	if row, first, err := ledger.read("one", ticket, &script); first || err != nil || row.result.Outcome != "success" {
		t.Fatal("回执终态被改变")
	}
}

// TestRepoBatchDirectoryReplacement 接收 t（*testing.T，临时工作树上下文），无返回值。
// 原地替换私有目录时，分支、路径和文件内容都可以不变。旧批准必须失效，新批准的成功不能改写旧回执。
func TestRepoBatchDirectoryReplacement(t *testing.T) {
	p, st, ws := treeFixture(t)
	m := NewWithStore(st)
	fixtureGit(t, ws.Base.Root, "branch", "topic")
	old := repoBatchApprove(t, m, p, repository.BatchSwitch, "topic")
	replaceFixtureDirectory(t, filepath.Join(ws.Base.Root, ".git"))
	var skipped, success, previous repoBatchResult
	if repoBatchRequest(t, m, p.ID, "batch/apply", old, &skipped) != 200 ||
		skipped.Ticket != old.Ticket || skipped.Outcome != "skipped" || fixtureGit(t, ws.Base.Root, "branch", "--show-current") != "main" {
		t.Fatal("目录替换后仍使用旧批准")
	}
	fresh := repoBatchApprove(t, m, p, repository.BatchSwitch, "topic")
	if fresh.Ticket == old.Ticket || repoBatchRequest(t, m, p.ID, "batch/apply", fresh, &success) != 200 ||
		success.Ticket != fresh.Ticket || success.Outcome != "success" || fixtureGit(t, ws.Base.Root, "branch", "--show-current") != "topic" {
		t.Fatal("重新预览后未取得对应的成功回执")
	}
	if repoBatchRequest(t, m, p.ID, "batch/result", old, &previous) != 200 || previous != skipped {
		t.Fatal("同一项目的不同批次串用了回执")
	}
}
