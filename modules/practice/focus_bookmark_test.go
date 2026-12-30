// 专注中的阅读位置应当随操作事件恢复，不能和资料库的全局停点或同一任务的其他会话互相覆盖。
package practice

import (
	"reflect"
	"slices"
	"strings"
	"testing"

	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// TestFocusBookmark 接收测试上下文 t，无返回值。模拟两端乱序重复同步、恢复备份与历史回读，发现越界或错配即失败。
func TestFocusBookmark(t *testing.T) {
	_, source := openTestPracticeStore(t)
	_, peer := openTestPracticeStore(t)
	_, restored := openTestPracticeStore(t)
	d := domain.Day{Date: "2026-12-30", Zone: "Asia/Shanghai"}
	start, _, err := d.Bounds()
	if err != nil {
		t.Fatal(err)
	}
	task := domain.Task{Kind: "manual", Ref: "read", Title: "读同一资料", Minutes: 10}
	task.ID = task.TaskID(d)
	focus := &domain.Focus{Task: task, Mode: "free", Work: 10, Rest: 5, Started: start.Unix() + 60}
	first, second, third := uuid.NewString(), uuid.NewString(), uuid.NewString()
	text := domain.FocusBookmark{Material: uuid.NewString(), Revision: uuid.NewString(), Line: 20}
	back := text
	back.Line = 3
	media := domain.FocusBookmark{Material: uuid.NewString(), Revision: uuid.NewString(), Version: strings.Repeat("a", 64)}
	note := "下一节再核对"
	events := []domain.StudyEvent{
		{ID: d.ID()},
		{ID: first, Focus: focus}, {ID: second, Focus: focus}, {ID: third, Focus: focus},
		{Point: &domain.Checkpoint{Session: first, Bookmark: &text}},
		{Point: &domain.Checkpoint{Session: second, Bookmark: &text}},
		{Point: &domain.Checkpoint{Session: first, Bookmark: &back}},
		{Point: &domain.Checkpoint{Session: third, Bookmark: &media}},
		{Point: &domain.Checkpoint{Session: first, Note: &note}},
	}
	// 同一写事务保存事件和出站操作。空资料库模拟父资料尚未同步，不能因此丢弃有效会话。
	err = source.write(func(u *Store) error {
		for i, event := range events {
			event.Day, event.Seq = d, int64(i)
			if event.ID == "" {
				event.ID = uuid.NewString()
			}
			if e := event.Validate(); e != nil {
				return e
			}
			if e := u.AppendStudy(event); e != nil {
				return e
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ad := NewPracticeAdapter(source)
	rows, err := ad.ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	target := NewPracticeAdapter(peer)
	// 停点先抵达，最后才收到规划日和会话。第二轮重复重放，不能再次插入计时和书签。
	slices.SortStableFunc(rows, func(a, b syncer.ChangeRecord) int {
		return strings.Compare(a.EntityType, b.EntityType)
	})
	for pass := 0; pass < 2; pass++ {
		for _, row := range rows {
			if row.EntityType != "session" && row.EntityType != "resume" && row.EntityType != "study_day" {
				continue
			}
			if _, err = target.ApplyRemote(t.Context(), row, nil, syncer.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if _, err = NewPracticeAdapter(restored).RestoreSnapshot(t.Context(), rows, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	want := map[string]domain.FocusBookmark{first: back, second: text, third: media}
	for _, store := range []*Store{source, peer, restored} {
		history, e := store.StudyHistory()
		if e != nil || len(history) != len(events) {
			t.Fatal(e, len(history))
		}
		day, e := domain.ReplayStudy(d, history)
		if e != nil || day.Seconds != 0 {
			t.Fatal(e, day.Seconds)
		}
		got := map[string]domain.FocusBookmark{}
		for _, s := range day.Sessions {
			if s.Bookmark == nil || s.ID == first && s.Note != note {
				t.Fatal("位置或笔记丢失", s)
			}
			got[s.ID] = *s.Bookmark
		}
		if !reflect.DeepEqual(want, got) {
			t.Fatal("会话位置发生串用", got)
		}
	}
	// 直接构造异常定位，确保不能混入媒体与文本字段或借用标识传入本机路径。
	for _, b := range []domain.FocusBookmark{
		{Material: "/private/file", Revision: text.Revision, Line: 1},
		{Material: text.Material, Revision: "", Line: 1},
		{Material: text.Material, Revision: text.Revision, Line: 1000000},
		{Material: text.Material, Revision: text.Revision, Line: 2, Version: media.Version},
		{Material: text.Material, Revision: text.Revision, Version: "bad"},
		{Material: text.Material, Revision: text.Revision, Version: media.Version, AtMS: -1},
		{Material: text.Material, Revision: text.Revision, Version: media.Version, AtMS: 1 << 53},
	} {
		event := domain.StudyEvent{ID: uuid.NewString(), Day: d, Seq: 99, Point: &domain.Checkpoint{Session: first, Bookmark: &b}}
		if event.Validate() == nil {
			t.Fatal("不应接受无效停点", b)
		}
	}
}
