// 编号碰撞使用同一项目下两个稳定任务身份。缓存只作为候选，即使曾确认过关联也不能按旧号自动归属。
package projects

import (
	"errors"
	"testing"
)

// TestNumberCollisionKeepsIdentity 接收 t（临时项目仓储），无返回值。重复合入、旧号重挂或改号丢失确认引用时失败。
func TestNumberCollisionKeepsIdentity(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "任务编号"})
	if err != nil {
		t.Fatal(err)
	}
	local, err := s.CreateTask(Task{ProjectID: p.ID, Title: "本机", DevelopmentEdit: []string{"branch:mine"}})
	if err != nil {
		t.Fatal(err)
	}
	incoming := Task{ID: "00000000-0000-4000-8000-000000000000", ProjectID: p.ID, Title: "另一端", Number: local.Number, Status: TaskTodo}
	for range 2 {
		if _, err = s.SyncUpsertTask(incoming); err != nil {
			t.Fatal(err)
		}
	}
	moved, err := s.GetTask(local.ID)
	if err != nil || moved.Number != 2 || len(moved.details().PreviousNumbers) != 1 || !moved.details().Development.SameSelection(local.details().Development) {
		t.Fatal("更号或重复合入丢失历史", moved, err)
	}
	if _, err = s.GetTaskByNumber(p.ID, 1); !errors.Is(err, ErrNotFound) {
		t.Fatal("歧义号不应解析为当前占用者", err)
	}
	if changed, err := s.linkScannedCommit(p.ID, 1, incoming.ID, TaskCommit{SHA: "old"}); err != nil || changed {
		t.Fatal("改号后仍写入旧提交候选", err)
	}
	if row, err := s.GetTaskByNumber(p.ID, 2); err != nil || row.ID != local.ID {
		t.Fatal("新号必须能唯一定位", err)
	}
}
