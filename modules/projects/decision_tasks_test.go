// 只用项目模块自身的数据与宿主调用身份模拟决策任务核对，不需要安装笔记模块。
package projects

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
)

// TestDecisionTaskScope 接收 t（独立测试环境），无返回值。错目录、旧版本、越权读取或部分返回均使测试失败。
func TestDecisionTaskScope(t *testing.T) {
	ctx := t.Context()
	_, st := openTestProjectsStore(t)
	m := &Module{st: st}
	parent := uuid.NewString()
	// 创建两个关联同一主目录的项目，验证授权不能只凭主目录推断任务归属。各次写入由项目仓储独立提交。
	var rows []*Task
	for _, name := range []string{"架构", "交付"} {
		p, err := st.CreateProject(Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		// 关联目录是项目元数据，建立部署配置不会自动绑定。通过正式保存路径授权，避免误把空引用当作有效目录。
		p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{NoteID: &parent})
		if err != nil {
			t.Fatal(err)
		}
		task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "当前任务", Description: "不可跨模块读取"})
		if err != nil {
			t.Fatal(err)
		}
		rows = append(rows, task)
	}
	first := rows[0]
	picks := []decisionPick{{ID: first.ID, At: first.UpdatedAt}}
	ids, err := st.decisionIDs(ctx, first.ProjectID, parent, picks)
	if err != nil || len(ids) != 1 || ids[0] != first.ID {
		t.Fatal("有效任务未被选择", err)
	}
	picks[0].At = picks[0].At.Add(-time.Second)
	if _, err := st.decisionIDs(ctx, first.ProjectID, parent, picks); err == nil {
		t.Fatal("旧版本允许创建")
	}
	scope := decisionScope{Project: first.ProjectID, Parent: parent, IDs: ids}
	raw, err := json.Marshal(scope)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.readDecisionTasks(ctx, broker.BuiltinCaller("other"), json.RawMessage(raw)); err == nil {
		t.Fatal("未限制调用方")
	}
	result, err := m.readDecisionTasks(ctx, broker.BuiltinCaller("notes"), json.RawMessage(raw))
	data, ok := result.([]byte)
	if err != nil || !ok || strings.Contains(string(data), "不可跨模块读取") || !strings.Contains(string(data), "当前任务") {
		t.Fatal("任务投影不符合授权", err)
	}
	for _, bad := range []decisionScope{
		{Project: first.ProjectID, Parent: uuid.NewString(), IDs: ids},
		{Project: first.ProjectID, Parent: parent, IDs: []string{first.ID, rows[1].ID}},
		{Project: first.ProjectID, Parent: parent, IDs: []string{first.ID, first.ID}},
	} {
		if got, err := st.decisionTasks(ctx, bad); err == nil || len(got) != 0 {
			t.Fatal("未整组拒绝", bad)
		}
	}
	if err := st.DeleteTask(first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.decisionTasks(ctx, scope); err == nil {
		t.Fatal("已删除任务仍可解析")
	}
}
