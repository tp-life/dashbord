// 笔记侧以本地端口替身模拟权限和版本变化，避免测试依赖项目实现或其数据库。
package notes

import (
	"context"
	"strings"
	"testing"
	"time"

	"dashbord/modules/notes/domain/knowledge"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/events"
)

// TestDecisionTaskApproval 接收 t（独立测试上下文），无返回值。跳过任务复核、版本过期仍采纳或复制标题时失败。
func TestDecisionTaskApproval(t *testing.T) {
	ctx := t.Context()
	_, st := openTestNotesStore(t)
	m := NewWithStore(st, t.TempDir())
	m.Events = events.New()
	root, err := st.CreateNote(Note{Title: "项目资料"})
	if err != nil {
		t.Fatal(err)
	}
	project, task := uuid.NewString(), uuid.NewString()
	body, err := knowledge.DecisionDraft("选型", knowledge.TaskRefs{Project: project, IDs: []string{task}})
	if err != nil {
		t.Fatal(err)
	}
	for _, section := range []string{"背景", "约束", "备选方案", "取舍", "结论", "后果"} {
		body = strings.Replace(body, "## "+section+"\n", "## "+section+"\n\n已核对\n", 1)
	}
	// 草稿与采纳记录分开提交。单独改变端口版本模拟两次用户操作之间另一个终端的更新。
	draft, err := st.CreateNote(Note{Title: "选型", ParentID: root.ID, Content: body})
	if err != nil {
		t.Fatal(err)
	}
	req := decisionApproval{Confirm: true, Title: draft.Title, Version: draft.UpdatedAt, Content: draft.Content}
	if _, err = m.adoptDecision(ctx, draft.ID, req); err == nil {
		t.Fatal("省略已关联任务仍采纳")
	}
	row := decisionTask{ID: task, Title: "暂时展示", Number: 4, At: time.Now().UTC()}
	req.Tasks = []decisionTask{row}
	if _, err = m.adoptDecision(ctx, draft.ID, req); err == nil {
		t.Fatal("缺少提供方仍采纳")
	}
	// 模拟解析器按目录和有序标识返回当前摘要。错误的读取范围立即失败，取消由调用上下文传递。
	m.lookupDecision = func(ctx context.Context, parent string, refs knowledge.TaskRefs) ([]decisionTask, error) {
		if parent != root.ID || refs.Project != project || len(refs.IDs) != 1 || refs.IDs[0] != task {
			t.Fatal("复核范围变化")
		}
		return []decisionTask{row}, ctx.Err()
	}
	row.At = row.At.Add(time.Second)
	if _, err = m.adoptDecision(ctx, draft.ID, req); err == nil {
		t.Fatal("旧任务确认仍生效")
	}
	req.Tasks = []decisionTask{row}
	id, err := m.adoptDecision(ctx, draft.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := st.GetNote(id)
	if err != nil || !strings.Contains(saved.Content, project+"/"+task) || strings.Contains(saved.Content, row.Title) {
		t.Fatal("采纳记录没有只保留稳定引用", err)
	}
}

// TestDecisionTaskSyntax 接收 t（测试上下文），无返回值。重复、跨项目、破损或错误位置的引用必须阻止自动核对。
func TestDecisionTaskSyntax(t *testing.T) {
	project, task := uuid.NewString(), uuid.NewString()
	line := "- 项目任务@" + project + "/" + task
	section := "## 关联任务\n"
	for _, body := range []string{line, section + line + "\n" + line, section + line + "/extra", section + line + "\n- 项目任务@" + uuid.NewString() + "/" + uuid.NewString()} {
		if _, err := knowledge.DecisionTasks(body); err == nil {
			t.Fatal("接受损坏引用", body)
		}
	}
	if refs, err := knowledge.DecisionTasks(section + "手动核对 #12"); err != nil || len(refs.IDs) > 0 {
		t.Fatal("旧编号被误解析", err)
	}
}
