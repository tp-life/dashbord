// 统一入口、回滚、动态引用和并发重放回归。每个测试使用临时 SQLite 数据库，不访问用户工作台。
package notes

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// TestCaptureDailyReplayAndRollback 接收测试上下文，无返回值。确认模板、采集日、身份冲突及事务边界，失败终止测试。
func TestCaptureDailyReplayAndRollback(t *testing.T) {
	m, s := openPhase0TestModule(t)
	applyAllMigrations(t, s)
	cfg, _ := s.GetNotesSettings()
	cfg.ClipTemplate = "## {{title}}\n\n{{quote}}\n\n{{note}}"
	if err := s.SaveNotesSettings(cfg); err != nil {
		t.Fatal(err)
	}
	const date = "2026-10-12"
	for i := 0; i < 2; i++ {
		r := httptest.NewRequest(http.MethodPost, "/notes/daily/append", strings.NewReader(`{"date":"2026-10-12","time":"23:58","title":"网页","quote":"第一段","note":"第二段","url":"https://example.org"}`))
		r.Header.Set("Idempotency-Key", "browser-replay")
		w := httptest.NewRecorder()
		m.handleDailyAppend(w, r)
		if w.Code != http.StatusOK {
			t.Fatalf("每日追加失败 %d %s", w.Code, w.Body.String())
		}
	}
	list, err := s.listCaptures("pending", "browser", date, 10, 0)
	if err != nil || len(list) != 1 || !strings.Contains(list[0].Snippet, "第二段") {
		t.Fatalf("多段模板入箱错误 %+v %v", list, err)
	}
	n, _ := s.GetNote(DailyNoteID(date))
	if strings.Count(n.Content, "第二段") != 1 || len(ParseAnchors(n.Content)) != 1 {
		t.Fatal(n.Content)
	}
	if _, err := m.Capture(CaptureReq{CaptureID: list[0].ID, Content: "另一份内容"}); err == nil {
		t.Fatal("错误接受同键不同载荷")
	}
	// 注入最后一步插入错误，既有当日笔记不得改变，新日期也不能遗留空白页。
	if _, err := s.db.Exec("CREATE TRIGGER fail_capture BEFORE INSERT ON notes_captures BEGIN SELECT RAISE(ABORT,'capture failed'); END"); err != nil {
		t.Fatal(err)
	}
	for _, day := range []string{date, "2026-10-13"} {
		if _, err := m.Capture(CaptureReq{CapturedDate: day, Content: "必须回滚"}); err == nil {
			t.Fatal("注入失败应阻止写入")
		}
	}
	if cur, _ := s.GetNote(n.ID); cur.Content != n.Content {
		t.Fatal("追加未回滚")
	}
	if _, err := s.GetNote(DailyNoteID("2026-10-13")); !errors.Is(err, ErrNotFound) {
		t.Fatal("遗留空白每日页", err)
	}
}

// TestCaptureConcurrentQuickAndOrganize 接收测试上下文，无返回值。并发重试只允许一篇快速笔记及一次追加，冲突不得误完成。
func TestCaptureConcurrentQuickAndOrganize(t *testing.T) {
	m, s := openPhase0TestModule(t)
	applyAllMigrations(t, s)
	var group sync.WaitGroup
	req := CaptureReq{CaptureID: "offline-home", Mode: "quick_note", Source: "home", Title: "标题", Content: "正文"}
	for i := 0; i < 8; i++ {
		group.Add(1)
		go func() {
			defer group.Done()
			if _, err := m.Capture(req); err != nil {
				t.Error(err)
			}
		}()
	}
	group.Wait()
	items, err := s.ListCaptures("pending", "home", 10)
	if err != nil || len(items) != 1 || items[0].NoteTitle != "标题" {
		t.Fatal(items, err)
	}
	notes, _ := s.ListNotes("")
	if len(notes) != 1 {
		t.Fatal("重复生成快速笔记", len(notes))
	}
	dst, err := s.CreateNote(Note{Title: "目标"})
	if err != nil {
		t.Fatal(err)
	}
	org := OrganizeReq{ActionKind: "append", TargetNoteID: dst.ID, TargetUpdatedAt: &dst.UpdatedAt}
	for _, complete := range []bool{false, false, true} {
		org.Complete = complete
		result, err := m.OrganizeCapture(items[0].ID, org)
		if err != nil || (result.Capture.Status == "done") != complete {
			t.Fatal(result, err)
		}
	}
	if n, _ := s.GetNote(dst.ID); strings.Count(n.Content, "正文") != 1 {
		t.Fatal("重复追加", n.Content)
	}
	reopen := OrganizeReq{ActionKind: "reopen"}
	for i := 0; i < 2; i++ {
		result, err := m.OrganizeCapture(items[0].ID, reopen)
		if err != nil || result.Capture.ReopenEpoch != 1 {
			t.Fatal("重复推进代次", result, err)
		}
	}
	if _, err := m.OrganizeCapture(items[0].ID, org); err == nil {
		t.Fatal("未阻止目标版本漂移")
	}
}

// TestCaptureLiveRefAndMoveRollback 接收测试上下文，无返回值。验证只保存标识、回收与恢复、重复候选保护及动作失败时的双页回滚。
func TestCaptureLiveRefAndMoveRollback(t *testing.T) {
	m, s := openPhase0TestModule(t)
	applyAllMigrations(t, s)
	src, _ := s.CreateNote(Note{Title: "来源", Content: "开头\r\n\r\n选中段落\r\n\r\n尾段\n"})
	dst, _ := s.CreateNote(Note{Title: "引用目标"})
	item, err := m.Capture(CaptureReq{Mode: "manual", NoteID: src.ID, Selection: "选中段落", SourceUpdatedAt: &src.UpdatedAt})
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.OrganizeCapture(item.ID, OrganizeReq{ActionKind: "quote_ref", TargetNoteID: dst.ID})
	if err != nil || res.Capture.Status != "pending" {
		t.Fatal(res, err)
	}
	current, _ := s.GetNote(dst.ID)
	if strings.Contains(current.Content, "选中段落") || !strings.Contains(current.Content, item.AnchorID) {
		t.Fatal("引用快照泄漏", current.Content)
	}
	batch, _, err := s.TrashNote(src.ID, "测试设备")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if ref := s.ResolveReference(ctx, item.AnchorID, src.ID, nil); ref.Status != "deleted" || ref.Content != "" {
		t.Fatal(ref)
	}
	if _, err := s.RestoreTrashBatch(batch); err != nil {
		t.Fatal(err)
	}
	before, _ := s.GetNote(src.ID)
	if ref := s.ResolveReference(ctx, item.AnchorID, src.ID, nil); ref.Status != "ok" || ref.Content != "选中段落" {
		t.Fatal(ref)
	}
	if _, err := s.db.Exec("CREATE TRIGGER fail_organize BEFORE INSERT ON notes_actions BEGIN SELECT RAISE(ABORT,'action failed'); END"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.OrganizeCapture(item.ID, OrganizeReq{ActionKind: "move", TargetNoteID: dst.ID}); err == nil {
		t.Fatal("动作错误没有回滚")
	}
	if n, _ := s.GetNote(src.ID); n.Content != before.Content {
		t.Fatal("来源未恢复")
	}
	if n, _ := s.GetNote(dst.ID); n.Content != current.Content {
		t.Fatal("目标未恢复")
	}
	if _, err := s.CreateNote(Note{Title: "同步中的副本", Content: before.Content}); err != nil {
		t.Fatal(err)
	}
	if ref := s.ResolveReference(ctx, item.AnchorID, src.ID, nil); ref.Status != "pending_sync" || ref.Content != "" {
		t.Fatal("存在多个候选时不能选择其一", ref)
	}
}

// TestCaptureFreezeAndExport 接收测试上下文，无返回值。静态化后源文变化不影响摘录，导出不含私有标识。
func TestCaptureFreezeAndExport(t *testing.T) {
	m, s := openPhase0TestModule(t)
	applyAllMigrations(t, s)
	c, err := m.Capture(CaptureReq{Mode: "flash", Content: "独立摘录"})
	if err != nil {
		t.Fatal(err)
	}
	dst, err := s.CreateNote(Note{Title: "已有笔记"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.OrganizeCapture(c.ID, OrganizeReq{ActionKind: "quote_ref", TargetNoteID: dst.ID}); err != nil {
		t.Fatal(err)
	}
	live, _ := s.GetNote(dst.ID)
	if public := publicReferenceText(live.Content); strings.Contains(public, c.NoteID) || !strings.Contains(public, "实时引用") {
		t.Fatal(public)
	}
	if _, err := m.OrganizeCapture(c.ID, OrganizeReq{ActionKind: "freeze_ref", TargetNoteID: dst.ID, TargetUpdatedAt: &live.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	frozen, _ := s.GetNote(dst.ID)
	if strings.Contains(frozen.Content, "data-note-ref") || !strings.Contains(frozen.Content, "独立摘录") {
		t.Fatal(frozen.Content)
	}
}
