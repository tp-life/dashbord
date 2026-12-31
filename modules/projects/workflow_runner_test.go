// 本机工作流用例只操作临时项目目录。检查点应可核实成功项，但不允许重复使用批准或从历史恢复停止权限。
package projects

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"dashbord/modules/projects/domain/script"
	"github.com/google/uuid"
)

// TestWorkflowResume 接收 t（测试上下文），无返回值。覆盖输入与产物改变、重复批准和无进程回执的异常中断。
func TestWorkflowResume(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := t.TempDir()
	p, err := st.CreateProject(Project{Name: "构建", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	defer m.Close()
	// write 接收 name（相对文件名）、value（内容），无返回值。模拟用户在两次确认之间变更文件，写入失败即终止。
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("input", "初始")
	v := script.Revision{ProjectID: p.ID, ProfileID: "0bb6fbb4-d2f4-4d23-9009-300c64785053", Definition: &script.Profile{
		Name: "复制", Kind: "task", Program: "cp", Args: []string{"input", "output"}, Files: []string{"input"}, Dir: ".", Timeout: 5, Success: []int{0},
	}}
	if err := st.saveRunProfile(v); err != nil {
		t.Fatal(err)
	}
	flow := script.Revision{ProjectID: p.ID, WorkflowID: "bd83862e-f234-4545-b62c-8b5206c92c98", Flow: &script.Workflow{
		Name: "构建", Parallel: 1, Failure: "continue", Steps: []script.Step{{Key: "复制", Profile: v.ProfileID, Outputs: []string{"output"}}},
	}}
	if err := st.saveRunProfile(flow); err != nil {
		t.Fatal(err)
	}
	req := workflowRequest{ID: flow.WorkflowID, Version: flow.ID()}
	// prepare 无参数，返回使用当前请求及设备事实计算的执行计划，任何预检错误均终止用例。
	prepare := func() workflowPlan {
		t.Helper()
		plan, err := m.prepareWorkflow(t.Context(), p.ID, req)
		if err != nil {
			t.Fatal(err)
		}
		return plan
	}
	plan := prepare()
	token, err := m.workflows.authorize(plan, "")
	if err != nil || token == "" {
		t.Fatal(err)
	}
	if _, err := m.workflows.authorize(prepare(), token); err != nil {
		t.Fatal(err)
	}
	if _, err := m.workflows.authorize(plan, token); err == nil {
		t.Fatal("重复批准")
	}
	// 保留一份已确认但未登记的计划、一张未使用的票据和一个单项快照。停用再恢复期间没有改变任何业务输入。
	pending, err := m.workflows.authorize(plan, "")
	if err != nil {
		t.Fatal(err)
	}
	_, permit, _, err := m.resolveProfile(t.Context(), p, v.ProfileID, v.ID(), profileRuntime{}, false)
	if err != nil {
		t.Fatal(err)
	}
	old, err := m.profilePermits.authorize("", permit)
	if err != nil {
		t.Fatal(err)
	}
	m.Stop()
	if _, err := m.prepareWorkflow(t.Context(), p.ID, req); err == nil {
		t.Fatal("停用期间仍可预检")
	}
	// 用例不启动后台轮询，串行模拟恢复时的授权切换，避免引入与本次验证无关的网络访问。
	m.setExecutionEnabled(true)
	if _, err := m.workflows.authorize(plan, ""); err == nil {
		t.Fatal("停用前的预检不能补签")
	}
	if _, err := m.startWorkflow(plan); err == nil {
		t.Fatal("停用前确认的计划不能补登")
	}
	plan = prepare()
	if _, err := m.workflows.authorize(plan, pending); err == nil {
		t.Fatal("恢复后沿用了旧工作流批准")
	}
	_, current, _, err := m.resolveProfile(t.Context(), p, v.ProfileID, v.ID(), profileRuntime{}, false)
	if err != nil || m.profilePermits.allowsStart(&permit) || !m.profilePermits.allowsStart(&current) {
		t.Fatal("启用周期判断异常", err)
	}
	if _, err := m.profilePermits.authorize(old, current); err == nil {
		t.Fatal("恢复后沿用了旧配置批准")
	}
	token, err = m.workflows.authorize(plan, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.workflows.authorize(plan, token); err != nil {
		t.Fatal(err)
	}
	record := runFixtureWorkflow(t, m, plan)
	if record.State != "success" || record.Steps["复制"].Attempts != 1 {
		t.Fatal(record)
	}
	req.Previous = record.ID
	reuse := prepare()
	if !reuse.Reuse["复制"] {
		t.Fatal("应复用已核实产物")
	}
	if again := runFixtureWorkflow(t, m, reuse); again.ID == record.ID || again.State != "success" || again.Steps["复制"].State != "reused" || again.Steps["复制"].Attempts != 0 {
		t.Fatal("复核成功应写新记录且不启动任务", again)
	}
	ticket, err := m.workflows.authorize(reuse, "")
	if err != nil {
		t.Fatal(err)
	}
	write("output", "已修改")
	// 模拟确认至实际调度之间有外部写入。即使所有步骤都候选复用，也要再核对，不能直接成功或重新执行复制。
	if stale := runFixtureWorkflow(t, m, reuse); stale.State != "error" || stale.Steps["复制"].Attempts != 0 {
		t.Fatal("错误接受过期的续办范围", stale)
	}
	next := prepare()
	if next.Reuse["复制"] {
		t.Fatal("错误复用被改写的产物")
	}
	if _, err := m.workflows.authorize(next, ticket); err == nil {
		t.Fatal("复用范围变化未失效")
	}
	write("output", "初始")
	write("input", "新值")
	if prepare().Reuse["复制"] {
		t.Fatal("错误复用输入变化的步骤")
	}
	record.ID = "interrupted"
	record.State = "running"
	record.Steps["复制"] = workflowStepRecord{Project: p.ID, Key: "复制", State: "running"}
	if err := st.checkpoint(record); err != nil {
		t.Fatal(err)
	}
	req.Previous = record.ID
	if _, err := m.prepareWorkflow(t.Context(), p.ID, req); err == nil {
		t.Fatal("不能将丢失的进程回执当作已退出")
	}
}

// TestWorkflowHistoryProcessReceipt 接收 t（*testing.T，测试上下文），无返回值。
// 纯内存模拟重启后的历史投影，核对误判、脱敏遗漏及原始检查点被修改的情况，任一不符即失败。
func TestWorkflowHistoryProcessReceipt(t *testing.T) {
	m := &Module{}
	for _, tc := range []struct {
		name, state, want string
		pid, ready        int
		active, blocked   bool
	}{
		{name: "首次启动未回写", state: "running", want: "unknown", blocked: true},
		{name: "重试无回执", state: "unknown", want: "unknown", blocked: true},
		{name: "已保存进程号", state: "running", want: "unknown", pid: 123},
		{name: "只读复核", state: "checking", want: "skipped"},
		{name: "服务等待实例", state: "running", want: "unknown", ready: 5},
		{name: "服务应答丢失", state: "unknown", want: "unknown", ready: 5},
		{name: "仍由当前宿主调度", state: "running", want: "running", active: true},
	} {
		flow := &script.Workflow{Steps: []script.Step{{Key: "step", ReadySeconds: tc.ready}}}
		row := workflowStepRecord{Key: "step", State: tc.state, Run: "old", PID: tc.pid, Input: "input", Output: "output"}
		record := workflowRecord{State: "interrupted", Active: tc.active, Steps: map[string]workflowStepRecord{"step": row}}
		if tc.active {
			record.State = "running"
		}
		result := m.workflowView(record, flow)
		got := result.Steps["step"]
		if result.ResumeBlocked != tc.blocked || got.State != tc.want || (tc.blocked && got.Message == "") {
			t.Fatalf("%s 的续办提示不符，状态 %s，禁止续办 %t", tc.name, got.State, result.ResumeBlocked)
		}
		if got.PID != 0 || got.Input != "" || got.Output != "" || got.Run != "" || record.Steps["step"] != row {
			t.Fatalf("%s 的历史脱敏或原始检查点不符", tc.name)
		}
	}
}

// TestWorkflowOutputAliases 接收 t（测试上下文），无返回值。临时文件覆盖父目录链接、同一物理产物及未生成路径。
func TestWorkflowOutputAliases(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "one")
	if err := os.WriteFile(first, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(first, filepath.Join(dir, "two")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := workflowOutputKeys(dir, []string{"link/result"}); err == nil {
		t.Fatal("接受链接目录")
	}
	a, err := workflowOutputKeys(dir, []string{"one", "build/result"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := workflowOutputKeys(dir, []string{"two"})
	if err != nil {
		t.Fatal(err)
	}
	flow := script.Workflow{Name: "输出", Failure: "stop", Parallel: 2, Steps: []script.Step{
		{Key: "甲", Profile: "0bb6fbb4-d2f4-4d23-9009-300c64785053"},
		{Key: "乙", Profile: "bd83862e-f234-4545-b62c-8b5206c92c98"},
	}}
	resources := map[string]script.Resource{"甲": {Profile: "one", Outputs: a}, "乙": {Profile: "two", Outputs: b}}
	if _, err := flow.Layers(resources); err == nil {
		t.Fatal("同一产物的两个硬链接不能并行写")
	}
	flow.Steps[1].Needs = []string{"甲"}
	if _, err := flow.Layers(resources); err != nil {
		t.Fatal("明确串行时允许交接产物", err)
	}
}

// runFixtureWorkflow 接收 t（测试上下文）、m（本机模块）和 plan（冻结范围），返回终态记录，启动失败或等待超时则终止用例。
// 调度可能在取得锁前完成，因此不能等待已删除的作业。只读历史前先释放调度锁，避免与回写检查点互相等待。
func runFixtureWorkflow(t *testing.T, m *Module, plan workflowPlan) workflowRecord {
	t.Helper()
	id, err := m.startWorkflow(plan)
	if err != nil {
		t.Fatal(err)
	}
	m.workflows.mu.Lock()
	job, active := m.workflows.jobs[id]
	m.workflows.mu.Unlock()
	if active {
		select {
		case <-job.done:
		case <-time.After(9 * time.Second):
			t.Fatal("未完成")
		}
	}
	record, err := m.workflowHistory(plan.owner, id)
	if err != nil {
		t.Fatal(err)
	}
	return record
}

// TestWorkflowInterruptedBranches 接收 t（临时工作台），无返回值。使用两个可并行的复制命令和一个汇合步骤。
// 模拟宿主丢失运行内存后部分产物失效，要求只重跑失效分支和依赖它的后继，并保留旧检查点供人工比对。
func TestWorkflowInterruptedBranches(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := t.TempDir()
	p, err := st.CreateProject(Project{Name: "续办", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	defer m.Close()
	if err := os.WriteFile(filepath.Join(dir, "input"), []byte("data"), 0600); err != nil {
		t.Fatal(err)
	}
	flow := script.Revision{ProjectID: p.ID, WorkflowID: uuid.NewString(), Flow: &script.Workflow{Name: "并行构建", Parallel: 2, Failure: "stop"}}
	for _, name := range []string{"first", "second", "finish"} {
		v := script.Revision{ProjectID: p.ID, ProfileID: uuid.NewString(), Definition: &script.Profile{
			Name: name, Kind: "task", Program: "cp", Args: []string{"input", name}, Files: []string{"input"}, Dir: ".", Timeout: 5, Success: []int{0},
		}}
		if err := st.saveRunProfile(v); err != nil {
			t.Fatal(err)
		}
		step := script.Step{Key: name, Profile: v.ProfileID, Outputs: []string{name}}
		if name == "finish" {
			step.Needs = []string{"first", "second"}
		}
		flow.Flow.Steps = append(flow.Flow.Steps, step)
	}
	if err := st.saveRunProfile(flow); err != nil {
		t.Fatal(err)
	}
	req := workflowRequest{ID: flow.WorkflowID, Version: flow.ID()}
	plan, err := m.prepareWorkflow(t.Context(), p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	prior := runFixtureWorkflow(t, m, plan)
	if prior.State != "success" {
		t.Fatal(prior)
	}
	// 单写者已完成，复制一份独立检查点模拟最后一次状态提交前中断，不修改第一次真实运行的历史。
	prior.ID, prior.State = uuid.NewString(), "running"
	if err := st.checkpoint(prior); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, "second")); err != nil {
		t.Fatal(err)
	}
	req.Previous = prior.ID
	resume, err := m.prepareWorkflow(t.Context(), p.ID, req)
	if err != nil || !resume.Reuse["first"] || resume.Reuse["second"] || resume.Reuse["finish"] {
		t.Fatal("复用范围没有沿依赖传播", err)
	}
	result := runFixtureWorkflow(t, m, resume)
	if result.State != "success" || result.Steps["first"].State != "reused" || result.Steps["second"].Attempts != 1 || result.Steps["finish"].Attempts != 1 {
		t.Fatal(result)
	}
	old, err := m.workflowHistory(p.ID, prior.ID)
	if err != nil || old.State != "interrupted" || old.Steps["first"].State != "success" {
		t.Fatal("续办覆盖了原始记录", err)
	}
}
