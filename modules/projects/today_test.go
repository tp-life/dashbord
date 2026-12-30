// 项目侧用本模块的真实任务仓储和本地协议清单验证来源与结束版本，不引入日程实现。
package projects

import (
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
)

// TestTodayReceiptCoverage 接收 t（*testing.T），无返回值。回执可以包含原有占用，但必须完整覆盖本次选择。
// 同一瞬间的其他时区表达应匹配。时段缺失、时长不符或重复选择被当作完整确认时失败。
func TestTodayReceiptCoverage(t *testing.T) {
	start := time.Date(2027, 1, 7, 9, 0, 0, 0, time.FixedZone("东八区", 8*3600))
	first := todaySlot{Start: start, End: start.Add(30 * time.Minute)}
	second := todaySlot{Start: start.Add(time.Hour), End: start.Add(90 * time.Minute)}
	reply := todayReply{Existing: []todaySlot{second, {Start: first.Start.UTC(), End: first.End.UTC()}}}
	if !reply.covers([]todaySlot{first}) || !reply.covers([]todaySlot{first, second}) {
		t.Fatal("乱序或跨时区回执未匹配")
	}
	if reply.covers([]todaySlot{first, first}) || reply.covers([]todaySlot{{Start: first.Start, End: second.End}}) {
		t.Fatal("重复选择或不等长时段被确认")
	}
	reply.Existing = []todaySlot{first, first}
	if reply.covers([]todaySlot{first, second}) {
		t.Fatal("缺失的第二块被同数量回执掩盖")
	}
}

// TestPromotedTaskPlanning 接收 t（隔离数据库），无返回值。来源重复、旧表单丢失约束或重开后仍释放时终止。
func TestPromotedTaskPlanning(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "升级"})
	if err != nil {
		t.Fatal(err)
	}
	task := Task{Title: "验证升级", ProjectID: p.ID, Work: &board.Work{Timing: &board.Timing{Minutes: 90, Earliest: "2026-12-08T09:00:00+08:00"}}}
	saved, created, err := st.promoteTodo(task, "source")
	if err != nil || !created {
		t.Fatal(err)
	}
	again, created, err := st.promoteTodo(task, "source")
	if err != nil || created || again.ID != saved.ID || again.details().SourceTodo != "source" {
		t.Fatal(again, err)
	}
	saved.Status = TaskDone
	saved.Work = &board.Work{Estimate: 3, SourceTodo: "伪造"}
	done, err := st.UpdateTask(saved.ID, *saved)
	if err != nil || done.details().SourceTodo != "source" || done.details().Timing == nil || done.details().Timing.Earliest != "2026-12-08T01:00:00Z" {
		t.Fatal(done, err)
	}
	if _, _, err = st.promoteTodo(task, "source"); err == nil {
		t.Fatal("修改后不能把原待办当作刚刚成功转入")
	}
	slots := []futureSlot{{ID: "one", Ref: saved.ID, Updated: time.Now().UTC()}, {ID: "two", Ref: "missing"}}
	finished, err := st.finishedSlots(t.Context(), slots)
	if err != nil || len(finished) != 1 || !finished[0].Version.Equal(done.UpdatedAt) || !finished[0].Ended.Equal(*done.DoneAt) {
		t.Fatal(finished, err)
	}
	done.Status = TaskTodo
	done.Work = &board.Work{Timing: &board.Timing{}}
	reopened, err := st.UpdateTask(saved.ID, *done)
	if err != nil || reopened.details().Timing != nil || !reopened.Schedulable {
		t.Fatal(reopened, err)
	}
	if after, err := st.finishedSlots(t.Context(), slots); err != nil || len(after) != 0 {
		t.Fatal(after, err)
	}
}
