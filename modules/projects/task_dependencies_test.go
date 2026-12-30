// 任务依赖回归使用项目自己的迁移库。目标生命周期、直接写入和看板移列都必须遵守同一推进规则。
package projects

import (
	"errors"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// TestTaskDependencies 接收 t（隔离测试环境），无返回值。跨项目引用、环路、人工例外或候选范围不符时终止。
func TestTaskDependencies(t *testing.T) {
	_, s := openTestProjectsStore(t)
	p, err := s.CreateProject(Project{Name: "交付"})
	if err != nil {
		t.Fatal(err)
	}
	q, err := s.CreateProject(Project{Name: "核对"})
	if err != nil {
		t.Fatal(err)
	}
	target, err := s.CreateTask(Task{ProjectID: q.ID, Title: "审批"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := s.CreateTask(Task{ProjectID: p.ID, Title: "上线", DependencyEdit: &board.DependencyEdit{IDs: []string{target.ID}}})
	if err != nil || task.Gate == nil || len(task.Gate.Pending) != 1 || task.Schedulable {
		t.Fatal("跨项目阻塞丢失", err)
	}
	for _, id := range []string{target.ID, task.ID, "不可见"} {
		target.DependencyEdit = &board.DependencyEdit{IDs: []string{id}, Reason: "不构成授权"}
		if _, err = s.UpdateTask(target.ID, *target); err == nil {
			t.Fatal("接受了非法关系", id)
		}
	}
	if err = s.MoveTasks(p.ID, TaskDoing, []string{task.ID}); !errors.Is(err, board.ErrBlocked) {
		t.Fatal("快捷入口绕过阻塞", err)
	}
	task.Status = TaskDoing
	task.DependencyEdit = &board.DependencyEdit{IDs: []string{target.ID}, Reason: "先在隔离环境演练"}
	task, err = s.UpdateTask(task.ID, *task)
	if err != nil || len(task.details().History) != 1 || task.Gate == nil {
		t.Fatal("人工推进未留下依据", err)
	}
	for _, item := range task.details().History {
		if item.Reason != "先在隔离环境演练" || len(item.Pending) != 1 || item.Pending[0] != target.ID || item.To != "doing" {
			t.Fatal("推进依据不完整", item)
		}
	}
	if err = s.MoveTasks(p.ID, TaskDone, []string{task.ID}); !errors.Is(err, board.ErrBlocked) {
		t.Fatal("越过授权被重复使用", err)
	}
	filter := TaskFilter{ProjectID: p.ID, SchedulableOnly: true}
	if rows, err := s.ListTasks(filter); err != nil || len(rows) != 0 {
		t.Fatal("有前置的任务进入排程", err)
	}
	if err = s.MoveTasks(q.ID, TaskDone, []string{target.ID}); err != nil {
		t.Fatal(err)
	}
	if rows, err := s.ListTasks(filter); err != nil || len(rows) != 1 || rows[0].ID != task.ID {
		t.Fatal("前置完成后没有重新计算", err)
	}
	if err = s.DeleteTask(target.ID); err != nil {
		t.Fatal(err)
	}
	task.Title = "重新核对"
	task.Work = nil
	task, err = s.UpdateTask(task.ID, *task)
	if err != nil || task.Gate == nil || !task.Gate.Unknown || len(task.details().History) != 1 {
		t.Fatal("旧表单没有保留悬空关系和越过记录", err)
	}
	task.Status = TaskDone
	task.DependencyEdit = &board.DependencyEdit{IDs: []string{target.ID}, Reason: "不可代替权限"}
	if _, err = s.UpdateTask(task.ID, *task); !errors.Is(err, board.ErrUnresolved) {
		t.Fatal("无法判定时不应推进", err)
	}
	task.DependencyEdit = &board.DependencyEdit{IDs: []string{}}
	task, err = s.UpdateTask(task.ID, *task)
	if err != nil || task.details().Requires[target.ID] != 2 || task.Schedulable {
		t.Fatal("解除依赖或完成状态错误", err)
	}
}

// TestUnknownDependencyClosure 接收 t（领域测试环境），无返回值。离线环、缺失及其后继必须隔离，已解除边不参与判定。
func TestUnknownDependencyClosure(t *testing.T) {
	graph := board.Graph{
		"a": {Requires: map[string]uint32{"b": 1}},
		"b": {Requires: map[string]uint32{"a": 1}},
		"c": {Requires: map[string]uint32{"a": 1}},
		"d": {Requires: map[string]uint32{"missing": 3}},
		"e": {Requires: map[string]uint32{"a": 2}},
	}
	bad := graph.Unknown()
	if len(bad) != 4 || !bad["a"] || !bad["b"] || !bad["c"] || !bad["d"] {
		t.Fatal("未知范围有误", bad)
	}
}
