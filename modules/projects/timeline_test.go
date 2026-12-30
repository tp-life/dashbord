// 项目组计划调整回归。用项目自己的仓储验证预览与提交，不需要日程服务或后台进程。
package projects

import (
	"errors"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
)

// TestTimelineApproval 接收 t（测试上下文），无返回值。未经批准跨项改期、过期操作部分写入或修改提醒时失败。
func TestTimelineApproval(t *testing.T) {
	ctx := t.Context()
	_, s := openTestProjectsStore(t)
	id, err := s.changeGroup(ctx, groupCommand{Action: "create", Name: "协作"})
	if err != nil {
		t.Fatal(err)
	}
	catalog, err := s.groupCatalog(ctx)
	if err != nil || len(catalog.Groups) != 1 {
		t.Fatal(err)
	}
	due := time.Date(2027, 1, 20, 8, 0, 0, 0, time.UTC)
	var tasks []*Task
	for _, name := range []string{"开发", "验收"} {
		p, err := s.CreateProject(Project{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = s.changeGroup(ctx, groupCommand{Action: "assign", ID: id, ProjectID: p.ID, Expected: p.UpdatedAt, TargetVersion: catalog.Groups[0].UpdatedAt}); err != nil {
			t.Fatal(err)
		}
		input := Task{ProjectID: p.ID, Title: name, DueAt: &due, RemindMinutes: 30}
		if len(tasks) > 0 {
			input.DependencyEdit = &board.DependencyEdit{IDs: []string{tasks[0].ID}}
		}
		task, err := s.CreateTask(input)
		if err != nil {
			t.Fatal(err)
		}
		tasks = append(tasks, task)
	}
	project := tasks[0].ProjectID
	// preview 接收目标 task、起止日期 start、end（字符串）与 cascade（是否顺延），返回绑定当前快照的批准命令。
	// 仅读取两次独立快照。任何版次偏移、误写或结构错误都应使当前用例失败。
	preview := func(task *Task, start, end string, cascade bool) timelineRequest {
		t.Helper()
		result, wrote, err := s.timeline(ctx, project, true, time.UTC, nil)
		if err != nil || wrote {
			t.Fatal(err)
		}
		cmd := timelineRequest{Version: result.(timelineView).Version, ID: task.ID, Span: &board.Span{Start: start, End: end}, Cascade: cascade}
		reply, wrote, err := s.timeline(ctx, project, true, time.UTC, &cmd)
		if err != nil || wrote {
			t.Fatal(err)
		}
		cmd.Confirm = reply.(map[string]any)["token"].(string)
		return cmd
	}
	// approve 接收 cmd（原批准命令），无返回值。仅完整写入被视为成功。
	approve := func(cmd timelineRequest) {
		t.Helper()
		if _, wrote, err := s.timeline(ctx, project, true, time.UTC, &cmd); err != nil || !wrote {
			t.Fatal(err)
		}
	}
	approve(preview(tasks[1], "2027-01-05", "2027-01-06", false))
	stale := preview(tasks[0], "2027-01-04", "2027-01-07", true)
	other, err := s.GetTask(tasks[1].ID)
	if err != nil {
		t.Fatal(err)
	}
	other.Title = "补充验收"
	if _, err = s.UpdateTask(other.ID, *other); err != nil {
		t.Fatal(err)
	}
	if _, wrote, err := s.timeline(ctx, project, true, time.UTC, &stale); wrote || !errors.Is(err, errTaskConflict) {
		t.Fatal("过期提案未拦截", err)
	}
	first, err := s.GetTask(tasks[0].ID)
	if err != nil || first.details().PlanSpan != nil {
		t.Fatal("预览或过期确认产生改动", err)
	}
	approve(preview(first, "2027-01-04", "2027-01-07", true))
	last, err := s.GetTask(other.ID)
	if err != nil || last.details().PlanSpan == nil || last.details().PlanSpan.Start != "2027-01-08" || last.details().PlanSpan.End != "2027-01-09" || last.DueAt == nil || !last.DueAt.Equal(due) || last.RemindMinutes != 30 {
		t.Fatal(last, err)
	}
}
