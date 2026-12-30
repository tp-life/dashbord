// 本机工作流用例只操作临时项目目录。检查点应可核实成功项，但不允许重复使用批准或从历史恢复停止权限。
package projects

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"dashbord/modules/projects/domain/script"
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
	record, err := m.workflowHistory(p.ID, id)
	if err != nil || record.State != "success" || record.Steps["复制"].Attempts != 1 {
		t.Fatal(record, err)
	}
	req.Previous = id
	reuse := prepare()
	if !reuse.Reuse["复制"] {
		t.Fatal("应复用已核实产物")
	}
	ticket, err := m.workflows.authorize(reuse, "")
	if err != nil {
		t.Fatal(err)
	}
	write("output", "已修改")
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
