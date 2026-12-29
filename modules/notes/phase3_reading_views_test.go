package notes

import (
	"context"
	"testing"
	"time"
)

// TestPhase3ReadingProgressAndClearEpoch 验证：
// 1. 桌面和手机共用同一服务仍各自独立记住阅读位置；
// 2. 只读访问绝不改变 notes_pages.updated_at；
// 3. 清空访问记录推进 clear_epoch，旧离线事件不会复活。
func TestPhase3ReadingProgressAndClearEpoch(t *testing.T) {
	_, st := openPhase0TestModule(t)
	// 执行 v2/v3 迁移确保表齐全
	for _, mig := range Migrations() {
		if mig.Version <= 1 {
			continue
		}
		if mig.UpSQL != "" {
			if _, err := st.db.Exec(mig.UpSQL); err != nil {
				t.Fatalf("migrate v%d sql: %v", mig.Version, err)
			}
		}
		if mig.UpFunc != nil {
			tx, _ := st.db.Begin()
			if err := mig.UpFunc(tx); err != nil {
				_ = tx.Rollback()
				t.Fatalf("migrate v%d func: %v", mig.Version, err)
			}
			_ = tx.Commit()
		}
	}

	n, err := st.CreateNote(Note{Title: "长文阅读测试", Content: "段落一\n\n段落二\n\n段落三"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}
	origUpdated := n.UpdatedAt

	// 等待 2ms 以便核对 updated_at 确未变动。
	time.Sleep(2 * time.Millisecond)

	if _, err := st.RecordReadingVisit(n.ID, RecordVisitInput{
		ClientID:       "desktop-chrome-1",
		ClientLabel:    "macOS 浏览器",
		ParagraphIndex: 2,
		ScrollRatio:    0.75,
		CountVisit:     true,
	}); err != nil {
		t.Fatalf("desktop visit: %v", err)
	}
	if _, err := st.RecordReadingVisit(n.ID, RecordVisitInput{
		ClientID:       "mobile-safari-1",
		ClientLabel:    "手机端",
		ParagraphIndex: 1,
		ScrollRatio:    0.35,
		CountVisit:     true,
	}); err != nil {
		t.Fatalf("mobile visit: %v", err)
	}

	// 核对页面 updated_at 完全保持不变。
	after, _ := st.GetNote(n.ID)
	if !after.UpdatedAt.Equal(origUpdated) {
		t.Fatalf("reading visit must NOT change updated_at: before=%v after=%v", origUpdated, after.UpdatedAt)
	}

	// 核对两端进度独立保存。
	viewDesktop, err := st.GetNoteProgress(n.ID, "desktop-chrome-1")
	if err != nil || viewDesktop.Self == nil || viewDesktop.Self.ParagraphIndex != 2 || len(viewDesktop.Others) != 1 || viewDesktop.Others[0].ClientID != "mobile-safari-1" {
		t.Fatalf("unexpected desktop progress view: %+v err=%v", viewDesktop, err)
	}

	// 核对快捷访问聚合：总访问次数 = 1 + 1 = 2。
	qa, err := st.GetQuickAccess(20, 8)
	if err != nil || len(qa.Recent) != 1 || qa.Recent[0].VisitCount != 2 {
		t.Fatalf("unexpected quick access: %+v err=%v", qa, err)
	}

	// 清空记录推进 clear_epoch，旧代次（clear_epoch=0）的离线回放不得复活。
	nextEpoch, err := st.ClearReadingHistory()
	if err != nil || nextEpoch != 1 {
		t.Fatalf("clear history: epoch=%d err=%v", nextEpoch, err)
	}
	if err := st.SyncUpsertReading(ReadingProgress{
		NoteID:        n.ID,
		ClientID:      "desktop-chrome-1",
		VisitCount:    5,
		LastVisitedAt: time.Now().UTC(),
		ClearEpoch:    0,
		UpdatedAt:     time.Now().UTC(),
	}); err != nil {
		t.Fatalf("stale sync upsert: %v", err)
	}
	qaAfter, _ := st.GetQuickAccess(20, 8)
	if len(qaAfter.Recent) != 0 {
		t.Fatalf("stale offline reading record must NOT resurrect after clear, got %+v", qaAfter.Recent)
	}
}

// TestPhase3SmartViewsStableAcrossFolderRenameAndMove 验证目录重命名/移动后智能视图仍按稳定 ID 有效。
func TestPhase3SmartViewsStableAcrossFolderRenameAndMove(t *testing.T) {
	_, st := openPhase0TestModule(t)
	for _, mig := range Migrations() {
		if mig.Version <= 1 {
			continue
		}
		if mig.UpSQL != "" {
			_, _ = st.db.Exec(mig.UpSQL)
		}
	}

	ctx := context.Background()
	parentA, _ := st.CreateNote(Note{Title: "老项目目录", Content: "根"})
	parentB, _ := st.CreateNote(Note{Title: "新归档父目录", Content: "根2"})
	doc, _ := st.CreateNote(Note{ParentID: parentA.ID, Title: "需求规格", Content: "正文内容", Tags: []string{"核心"}})
	rootUnlinked, _ := st.CreateNote(Note{Title: "未分类随想", Content: "无标签孤立笔记"})

	view, err := st.SaveView(SavedView{
		Name:     "项目核心文档",
		FolderID: parentA.ID,
		Tags:     []string{"核心"},
	})
	if err != nil {
		t.Fatalf("save view: %v", err)
	}

	// 重命名并移动目录 parentA 到 parentB 下，智能视图仍能命中 doc！
	renamed := "已重命名项目目录"
	if _, err := st.UpdateNote(parentA.ID, NotePatch{Title: &renamed, ParentID: &parentB.ID}); err != nil {
		t.Fatalf("rename/move folder: %v", err)
	}
	hits, err := st.EvaluateSmartView(ctx, view.ID, 50)
	if err != nil || len(hits) != 1 || hits[0].ID != doc.ID {
		t.Fatalf("saved view must stay valid after folder rename/move, got %+v err=%v", hits, err)
	}

	// 验证内置视图：未分类、无标签、孤立笔记。
	uncat, _ := st.EvaluateSmartView(ctx, "builtin:uncategorized", 50)
	foundUncat := false
	for _, x := range uncat {
		if x.ID == rootUnlinked.ID {
			foundUncat = true
		}
	}
	if !foundUncat {
		t.Fatalf("expected rootUnlinked in builtin:uncategorized, got %+v", uncat)
	}
}
