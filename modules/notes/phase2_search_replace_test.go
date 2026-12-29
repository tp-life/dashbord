package notes

import (
	"context"
	"strings"
	"testing"
)

// TestPhase2UnifiedQueryRules 验证多关键词（标题+正文分担）、精确短语、排除词、目录子树与权限隔离。
func TestPhase2UnifiedQueryRules(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	ctx := context.Background()

	folder, _ := st.CreateNote(Note{Title: "项目开发", Content: "项目根目录"})
	n1, _ := st.CreateNote(Note{
		ParentID: folder.ID,
		Title:    "预算草案",
		Content:  "第一段：本周复盘总结。\n\n第二段：Go 并发设计与部署说明。",
		Tags:     []string{"技术", "财务"},
	})
	n2, _ := st.CreateNote(Note{
		ParentID: folder.ID,
		Title:    "部署测试",
		Content:  "Go 语言与并发分开出现，不应被精确短语命中。",
		Tags:     []string{"技术"},
	})
	locked, _ := st.CreateNote(Note{
		Title:   "预算机密",
		Content: "本周复盘秘密内容",
		Tags:    []string{"技术"},
	})
	if err := mod.LockNoteForTest(locked.ID, "secret123"); err != nil {
		t.Fatalf("lock note: %v", err)
	}

	// 1. 标题“预算草案” + 正文“本周复盘”被“预算 复盘”命中，且定位到第 1 段。
	r1, err := st.QueryNotes(ctx, NoteQueryReq{Query: "预算 复盘"})
	if err != nil {
		t.Fatalf("query 1: %v", err)
	}
	if len(r1.Hits) != 1 || r1.Hits[0].ID != n1.ID || len(r1.Hits[0].Matches) == 0 || r1.Hits[0].Matches[0].ParagraphIndex != 0 {
		t.Fatalf("expected only n1 matched at paragraph 0, got %+v", r1.Hits)
	}

	// 2. 精确短语 "Go 并发" 只命中 n1，不误报 n2。
	r2, err := st.QueryNotes(ctx, NoteQueryReq{Query: `"Go 并发"`})
	if err != nil {
		t.Fatalf("query 2: %v", err)
	}
	if len(r2.Hits) != 1 || r2.Hits[0].ID != n1.ID {
		t.Fatalf("phrase query must only hit n1, got %+v", r2.Hits)
	}

	// 3. 组合过滤：in:项目开发 tag:技术 -测试 只命中 n1。
	r3, err := st.QueryNotes(ctx, NoteQueryReq{Query: "in:项目开发 tag:技术 -测试"})
	if err != nil {
		t.Fatalf("query 3: %v", err)
	}
	if len(r3.Hits) != 1 || r3.Hits[0].ID != n1.ID {
		t.Fatalf("combined filter must only hit n1, got %+v (n2=%s)", r3.Hits, n2.ID)
	}

	// 4. 分页目录查询按需返回，且不加载正文。
	page, err := st.ListNotesPaged(folder.ID, 0, 1)
	if err != nil || page.Total != 2 || len(page.Items) != 1 || !page.HasMore || page.Items[0].Content != "" {
		t.Fatalf("unexpected tree page: %+v err=%v", page, err)
	}
}

// TestPhase2BatchReplaceSafetyAndUndo 验证批量替换跳过保护区/加密页、版本冲突不覆盖与整批撤销。
func TestPhase2BatchReplaceSafetyAndUndo(t *testing.T) {
	mod, st := openPhase0TestModule(t)
	ctx := context.Background()

	n1, _ := st.CreateNote(Note{
		Title:   "文档一",
		Content: "旧名称说明 [旧名称链接](https://example.com/旧名称) <!-- notes-anchor:旧名称 -->\n\n再提一次旧名称。",
	})
	n2, _ := st.CreateNote(Note{
		Title:   "文档二",
		Content: "这里也有旧名称。",
	})
	locked, _ := st.CreateNote(Note{
		Title:   "加密文档",
		Content: "旧名称秘密",
	})
	if err := mod.LockNoteForTest(locked.ID, "secret123"); err != nil {
		t.Fatalf("lock: %v", err)
	}

	prev, err := st.PreviewBatchReplace(ctx, BatchReplaceReq{
		Find:    "旧名称",
		Replace: "新名称",
		NoteIDs: []string{n1.ID, n2.ID, locked.ID},
	})
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if len(prev.Items) != 2 || len(prev.Skipped) != 1 || prev.Skipped[0].NoteID != locked.ID {
		t.Fatalf("unexpected preview: items=%+v skipped=%+v", prev.Items, prev.Skipped)
	}

	// 在执行替换前模拟另一端修改了 n2，验证版本冲突项不会被覆盖。
	concurrent := "另一端并发修改了旧名称"
	if _, err := st.UpdateNote(n2.ID, NotePatch{Content: &concurrent}); err != nil {
		t.Fatalf("concurrent update n2: %v", err)
	}

	var targets []BatchReplaceTarget
	for _, it := range prev.Items {
		targets = append(targets, BatchReplaceTarget{NoteID: it.NoteID, BaseUpdatedAt: it.BaseUpdatedAt})
	}
	applied, err := st.ApplyBatchReplace(ctx, BatchReplaceApplyReq{
		Find:    "旧名称",
		Replace: "新名称",
		Targets: targets,
	})
	if err != nil {
		t.Fatalf("apply: %v", err)
	}
	if applied.AppliedCount != 1 || len(applied.Failed) != 1 || applied.Failed[0].NoteID != n2.ID {
		t.Fatalf("expected n1 applied and n2 skipped due to version conflict, got %+v", applied)
	}

	// 验证 n1 正文被替换，但链接目标 URL 与 HTML 注释锚点保持完整！
	got1, _ := st.GetNote(n1.ID)
	if !strings.Contains(got1.Content, "新名称说明") ||
		!strings.Contains(got1.Content, "(https://example.com/旧名称)") ||
		!strings.Contains(got1.Content, "<!-- notes-anchor:旧名称 -->") {
		t.Fatalf("protected regions were corrupted: %q", got1.Content)
	}
	// 验证 n2 未被覆盖。
	got2, _ := st.GetNote(n2.ID)
	if got2.Content != concurrent {
		t.Fatalf("n2 concurrent edit was overwritten: %q", got2.Content)
	}

	// 整批撤销：n1 自动恢复到替换前原文。
	undone, err := st.UndoBatchReplace(ctx, applied.BatchID)
	if err != nil || len(undone.RestoredIDs) != 1 || undone.RestoredIDs[0] != n1.ID {
		t.Fatalf("undo failed: %+v err=%v", undone, err)
	}
	got1After, _ := st.GetNote(n1.ID)
	if !strings.Contains(got1After.Content, "旧名称说明") {
		t.Fatalf("n1 not restored after undo: %q", got1After.Content)
	}
}

// BenchmarkPhase2Corpus10kQuery 测量 10,000 篇语料下的统一全文检索耗时。
func BenchmarkPhase2Corpus10kQuery(b *testing.B) {
	st := seedBenchmarkCorpus(b, 10000, 20261228)
	ctx := context.Background()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := st.QueryNotes(ctx, NoteQueryReq{Query: "预算 复盘", Limit: 50})
		if err != nil || res.TotalNotes == 0 {
			b.Fatalf("QueryNotes: total=%d err=%v", res.TotalNotes, err)
		}
	}
}
