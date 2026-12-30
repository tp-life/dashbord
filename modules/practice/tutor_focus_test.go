// 专注辅导通过真实学习库与本机模型替身核对按次授权。所有版本和会话均为测试专用，不连接外部服务。
package practice

import (
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
)

// TestFocusTutorGrant 接收测试上下文 t（*testing.T），无返回值。复用旧停点许可或跨任务追问时立即失败。
func TestFocusTutorGrant(t *testing.T) {
	_, st := openTestPracticeStore(t)
	model := &tutorDouble{}
	gate := &application.TutorGate{}
	defer gate.Close()
	first, second := uuid.NewString(), uuid.NewString()
	day := domain.Day{Date: "2026-12-29", Zone: "UTC"}
	// write 按顺序插入一条已构造的学习事件 e（domain.StudyEvent），无返回值。单线程测试的每次写入由 SQLite 独立提交，
	// 模拟另一端在预览和确认之间完成同步。没有持有跨模型请求的锁，写失败时终止。
	write := func(e domain.StudyEvent) {
		t.Helper()
		e.Day = day
		if err := st.insertStudy(e); err != nil {
			t.Fatal(err)
		}
	}
	for _, id := range []string{first, second} {
		text := "选中这句，保密内容"
		write(domain.StudyEvent{ID: id, Seq: 1, Focus: &domain.Focus{Task: domain.Task{Title: "同名任务"}}})
		write(domain.StudyEvent{ID: uuid.NewString(), Seq: 2, Point: &domain.Checkpoint{Session: id, Note: &text}})
	}
	in := domain.TutorInput{Purpose: "coach", Mode: "socratic", Text: "为什么", Focus: &domain.TutorFocus{Session: first, Note: "选中这句"}}
	// preview 无参数，返回 string 类型的预览号。如有未勾选内容或未带入所选文字，立即终止。
	preview := func() string {
		t.Helper()
		v, err := gate.Preview(st, model, "a", uuid.NewString(), in)
		if err != nil || !strings.Contains(v.Prompt.User, in.Focus.Note) || strings.Contains(v.Prompt.User, "保密") || strings.Contains(v.Prompt.User, "同名任务") {
			t.Fatal("选段范围异常", err)
		}
		return v.ID
	}
	key := preview()
	update := "选中这句，保密内容更新"
	write(domain.StudyEvent{ID: uuid.NewString(), Seq: 3, Point: &domain.Checkpoint{Session: first, Note: &update}})
	if _, err := gate.Run(t.Context(), st, model, "a", key, in, uuid.NewString); err == nil || model.count.Load() != 0 {
		t.Fatal("含有相同选段的新停点沿用了旧许可")
	}
	key = preview()
	// 计时不改正文版本。新的独立计时事件不应使有效提问失效。
	write(domain.StudyEvent{ID: uuid.NewString(), Seq: 4, Point: &domain.Checkpoint{Session: first, Spans: []domain.Span{{From: 10, To: 11}}}})
	if _, err := gate.Run(t.Context(), st, model, "a", key, in, uuid.NewString); err != nil || model.count.Load() != 1 {
		t.Fatal("纯计时阻断提问", err)
	}
	in.Previous, in.Quote = key, "请解释你的选择"
	preview()
	in.Focus.Session = second
	if _, err := gate.Preview(st, model, "a", uuid.NewString(), in); err == nil {
		t.Fatal("同名任务跨会话复用了引文")
	}
}

// TestFocusTutorSource 接收测试上下文 t（*testing.T），无返回值。目标不符、资料换版、考试和结束后仍能提问时失败。
func TestFocusTutorSource(t *testing.T) {
	now := time.Unix(1800000000, 0)
	session, book, goal := uuid.NewString(), uuid.NewString(), uuid.NewString()
	req := domain.TutorFocus{Session: session, Reading: &domain.TutorReading{Material: book, Heads: []string{book}, Text: "正文"}}
	events := []domain.StudyEvent{{ID: session, Focus: &domain.Focus{Task: domain.Task{Goal: goal}}}}
	root := domain.MaterialRevision{MaterialCommand: domain.MaterialCommand{Material: book, ID: book, Value: domain.MaterialValue{Title: "手册", Source: domain.MaterialSource{Format: "book"}, Progress: domain.MaterialProgress{State: "new"}}}, Seq: 1, At: 10}
	rows := []domain.MaterialRevision{root}
	board := domain.DrillBoard{}
	if _, err := req.Check(goal, now, board, events, rows); err != nil {
		t.Fatal(err)
	}
	if _, err := req.Check(uuid.NewString(), now, board, events, rows); err == nil {
		t.Fatal("错误目标")
	}
	next := root
	next.ID, next.Parents, next.Seq, next.Value.Source.Edition = uuid.NewString(), []string{book}, 2, "修订版"
	if _, err := req.Check(goal, now, board, events, append(rows, next)); err == nil {
		t.Fatal("旧书目版本仍可用")
	}
	exam := domain.DrillBoard{Sessions: []domain.DrillState{{Set: &domain.DrillSet{Mode: "exam"}, Current: &domain.ExerciseVersion{}, Deadline: now.Unix(), Paused: true}}}
	if _, err := req.Check(goal, now, exam, events, rows); err == nil {
		t.Fatal("暂停考试在截止秒仍可提问")
	}
	events = append(events, domain.StudyEvent{Point: &domain.Checkpoint{Session: session, Done: true}})
	if _, err := req.Check(goal, now, board, events, rows); err == nil {
		t.Fatal("任务结束仍可提问")
	}
}
