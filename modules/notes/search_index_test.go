// 真实 SQLite 投影回归。单库与独立缓存库分别验证事务边界、增量更新和权限失效。
package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestPhase2IndexLifecycle 以 t（测试上下文）验证中文短词、代码、重建、删除、无缓存降级与查询取消。
// 无返回值。任一结果与原文不符时中止，不允许测试只经过降级路径。
func TestPhase2IndexLifecycle(t *testing.T) {
	_, st := openPhase0TestModule(t)
	if _, err := st.wb.CacheDB().Exec(searchMigration().CacheUpSQL); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	parent, err := st.CreateNote(Note{Title: "工作目录"})
	if err != nil {
		t.Fatal(err)
	}
	n, err := st.CreateNote(Note{ParentID: parent.ID, Title: "预算", Content: "第一段\n\n复盘 复盘\n\n```go\nfunc main(){ a_b() }\n```"})
	if err != nil {
		t.Fatal(err)
	}
	check := func(query string, total int) NoteQueryRes {
		t.Helper()
		if _, _, err := st.searchCandidates(ctx, ParseNoteQuery(query, time.Local), false); err != nil {
			t.Fatal(err)
		}
		got, err := st.QueryNotes(ctx, NoteQueryReq{Query: query})
		if err != nil || !got.FTSAvailable || got.TotalNotes != total {
			t.Fatalf("%s: %+v err=%v", query, got, err)
		}
		return got
	}
	got := check("预算 复盘", 1)
	if got.TotalMatches != 2 || got.Hits[0].Matches[1].ParagraphIndex != 1 {
		t.Fatalf("bad location: %+v", got)
	}
	check("盘", 1)
	check("a_b()", 1)
	newBody := "更新后的正文"
	if _, err := st.UpdateNote(n.ID, NotePatch{Content: &newBody}); err != nil {
		t.Fatal(err)
	}
	check("复盘", 0)
	check("更新", 1)
	if _, err := st.db.Exec(`UPDATE notes_pages SET lock_iter=2 WHERE id=?`, parent.ID); err != nil {
		t.Fatal(err)
	}
	check("更新", 0)
	check("预算", 1)
	if _, err := st.db.Exec(`UPDATE notes_pages SET lock_iter=0 WHERE id=?`, parent.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.searchCandidates(ctx, ParsedNoteQuery{}, true); err != nil {
		t.Fatal(err)
	}
	check("更新", 1)
	if _, err := st.db.Exec(`DELETE FROM notes_pages WHERE id=?`, n.ID); err != nil {
		t.Fatal(err)
	}
	check("更新", 0)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := st.QueryNotes(canceled, NoteQueryReq{Query: "目录"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

// TestPhase2PageMetadata 以 t 验证父链解析、分页数量和标签聚合。无返回值，失败通过测试上下文报告。
func TestPhase2PageMetadata(t *testing.T) {
	_, st := openPhase0TestModule(t)
	p, _ := st.CreateNote(Note{Title: "父页"})
	n, _ := st.CreateNote(Note{ParentID: p.ID, Title: "后代", Tags: []string{"分页"}})
	root, err := st.ListNotesPaged("", 0, 50)
	if err != nil || len(root.Items) != 1 || root.ChildCounts[p.ID] != 1 {
		t.Fatalf("root: %+v %v", root, err)
	}
	page, err := st.listNotePage(context.Background(), "*", 0, 50, "created_asc", "分页", "")
	if err != nil || page.Total != 1 || page.Items[0].ID != n.ID {
		t.Fatalf("tag: %+v %v", page, err)
	}
	path, err := st.listNotePage(context.Background(), "", 0, 50, "", "", n.ID)
	if err != nil || path.Total != 2 {
		t.Fatalf("path: %+v %v", path, err)
	}
}

// TestPhase2StorageP95 按环境变量 NOTES_P95 选择万篇或十万篇语料，在 t 中输出 100 次真实库耗时的 P95。
// 无返回值。索引准备单独计时，未命中、未走索引或超时均按测试失败处理。浏览器端到端另行度量。
func TestPhase2StorageP95(t *testing.T) {
	n := 10000
	switch os.Getenv("NOTES_P95") {
	case "100000":
		n = 100000
	case "10000":
	default:
		t.Skip("set NOTES_P95=10000 or 100000")
	}
	st := seedBenchmarkCorpus(t, n, 20261228)
	ctx := context.Background()
	start := time.Now()
	if _, _, err := st.searchCandidates(ctx, ParsedNoteQuery{}, true); err != nil {
		t.Fatal(err)
	}
	t.Logf("n=%d index build=%v", n, time.Since(start))
	samples := map[string][]time.Duration{}
	for i := 0; i < 100; i++ {
		start = time.Now()
		tree, err := st.ListNotesPaged("", 0, 100)
		if err != nil || len(tree.Items) == 0 {
			t.Fatalf("directory: %v", err)
		}
		samples["directory"] = append(samples["directory"], time.Since(start))
		start = time.Now()
		if _, err := st.GetNote(tree.Items[i].ID); err != nil {
			t.Fatal(err)
		}
		samples["get"] = append(samples["get"], time.Since(start))
		start = time.Now()
		res, err := st.QueryNotes(ctx, NoteQueryReq{Query: "预算 复盘", Limit: 50})
		if err != nil || !res.FTSAvailable || len(res.Hits) == 0 {
			t.Fatalf("query: %v", err)
		}
		samples["query"] = append(samples["query"], time.Since(start))
	}
	for name, times := range samples {
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		t.Logf("%s p95=%v n=%d", name, times[94], len(times))
	}
}

// TestPhase2SeedWorkspace 为浏览器脚本的临时工作区一次性生成确定性测试页，避免十万次 HTTP 调用干扰测量。
// 参数 t 为测试上下文，无返回值。只接受专有临时目录及显式标记，绝不覆盖已有笔记。写入失败时整批回滚。
// 本夹具不生成同步事件；测试实例在造数前没有打开浏览器，后续通过正常 HTTP 接口重建并核验全文索引。
func TestPhase2SeedWorkspace(t *testing.T) {
	dir := os.Getenv("NOTES_BROWSER_FIXTURE")
	if dir == "" {
		t.Skip("requires isolated browser fixture")
	}
	root, err := filepath.Abs(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Dir(dir) != filepath.Clean(root) || !strings.HasPrefix(filepath.Base(dir), "notes-search-") {
		t.Fatalf("unexpected fixture directory %q", dir)
	}
	if _, err := os.Stat(filepath.Join(dir, ".notes-search-fixture")); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.Join(dir, "dashbord.db")+"?mode=rw&_pragma=busy_timeout(10000)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var count int
	if err := tx.QueryRow("SELECT COUNT(*) FROM notes_pages").Scan(&count); err != nil {
		t.Fatal(err)
	}
	size := 10000
	if os.Getenv("NOTES_TARGET_SIZE") == "100000" {
		size = 100000
	}
	if count != 0 {
		t.Fatalf("expected isolated workspace, got %d notes", count)
	}
	stmt, err := tx.Prepare(`INSERT INTO notes_pages(id,parent_id,title,icon,content,excerpt,pinned,sort_order,ai_exclude,tags_json,created_at,updated_at) VALUES(?, ?, ?, '', ?, ?, 0, ?,0,'["性能"]',?,?)`)
	if err != nil {
		t.Fatal(err)
	}
	defer stmt.Close()
	body := strings.Repeat("正文段落与检索性能验证。", 70) + "\n\n" + strings.Repeat("测试段落。\n\n", 42)
	excerpt := NoteExcerpt(body)
	for i := count; i < size; i++ {
		var parent any
		if i >= 100 && i%5 != 0 {
			parent = fmt.Sprintf("fixture-%06d", i%100)
		}
		when := time.Date(2026, 12, 1, 0, 0, i, 0, time.UTC)
		if _, err := stmt.Exec(fmt.Sprintf("fixture-%06d", i), parent, fmt.Sprintf("预算草案 %d", i), body+fmt.Sprintf("复盘定位%d结束", i), excerpt, i, when, when); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TestPhase2RankedPagesAndReplace 用 t 验证相关度分页覆盖全部结果、字面量标题不会误解析为指令。
// 用超出单页上限的 205 篇笔记验证替换预览。无返回值，顺序、总数或跨页范围错误时中止测试。
func TestPhase2RankedPagesAndReplace(t *testing.T) {
	st := seedBenchmarkCorpus(t, 205, 20261228)
	ctx := context.Background()
	seen := map[string]bool{}
	for offset := 0; offset < 205; offset += 50 {
		res, err := st.QueryNotes(ctx, NoteQueryReq{Query: "正文内容", Offset: offset, Limit: 50})
		if err != nil || res.TotalNotes != 205 || len(res.Hits) != min(50, 205-offset) || res.HasMore != (offset+50 < 205) {
			t.Fatalf("offset %d: %d hits total=%d err=%v", offset, len(res.Hits), res.TotalNotes, err)
		}
		for _, hit := range res.Hits {
			if seen[hit.ID] || len(hit.Matches) == 0 {
				t.Fatalf("duplicate or missing match: %s", hit.ID)
			}
			seen[hit.ID] = true
		}
	}
	byTitle, err := st.QueryNotes(ctx, NoteQueryReq{TitleFilter: "预算草案 #0", Limit: 9})
	if err != nil || len(byTitle.Hits) != 1 || byTitle.Hits[0].ID != "bench-note-000000" {
		t.Fatalf("literal: %+v err=%v", byTitle, err)
	}
	preview, err := st.PreviewBatchReplace(ctx, BatchReplaceReq{Find: "本周复盘与", Replace: "上周复盘与"})
	if err != nil || len(preview.Items) != 205 || preview.TotalMatches != 205 {
		t.Fatalf("preview=%d matches=%d err=%v", len(preview.Items), preview.TotalMatches, err)
	}
}

// TestPhase2MissingAncestorAndFallback 在测试上下文 t 中模拟缺少索引和同步目录环。
// 验证降级检索仍可见普通页面，无法验证祖先权限的页面对模型不可见，无返回值，断言失败时中止。
func TestPhase2MissingAncestorAndFallback(t *testing.T) {
	_, st := openPhase0TestModule(t)
	n, err := st.CreateNote(Note{Title: "可见标题", Content: "普通正文"})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := st.wb.CacheDB().Exec("DROP TABLE IF EXISTS notes_search_fts"); err != nil {
		t.Fatal(err)
	}
	res, err := st.QueryNotes(ctx, NoteQueryReq{Query: "普通正文", ForAI: true})
	if err != nil || res.FTSAvailable || res.TotalNotes != 1 {
		t.Fatalf("fallback: %+v %v", res, err)
	}
	// 单行自引用不依赖外键开关，能够复现祖先链不可证明的场景。
	if _, err := st.db.Exec("UPDATE notes_pages SET parent_id=id WHERE id=?", n.ID); err != nil {
		t.Fatal(err)
	}
	res, err = st.QueryNotes(ctx, NoteQueryReq{Query: "普通正文", ForAI: true})
	if err != nil || res.TotalNotes != 0 {
		t.Fatalf("cycle: %+v %v", res, err)
	}
}

// TestPhase2IndexWarmup 用 t 验证空库无写入、启动预热与被占用时关闭可中断。
// 无返回值，关闭超时表示维护协程未正确监听停止信号，必须使测试失败。
func TestPhase2IndexWarmup(t *testing.T) {
	m, st := openPhase0TestModule(t)
	cache := st.wb.CacheDB()
	if _, err := cache.Exec(searchMigration().CacheUpSQL); err != nil {
		t.Fatal(err)
	}
	if err := st.warmSearchIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := cache.QueryRow("SELECT COUNT(*) FROM notes_search_state").Scan(&count); err != nil || count != 0 {
		t.Fatalf("empty warmup: %d, %v", count, err)
	}
	if _, err := st.CreateNote(Note{Title: "预热", Content: "启动自动索引"}); err != nil {
		t.Fatal(err)
	}
	if err := st.warmSearchIndex(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := cache.QueryRow("SELECT COUNT(*) FROM notes_search_docs").Scan(&count); err != nil || count != 1 {
		t.Fatalf("warmup: %d, %v", count, err)
	}
	searchWriter <- struct{}{}
	defer func() { <-searchWriter }()
	m.Start()
	stopped := make(chan struct{})
	go func() { m.Stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(2 * time.Second):
		t.Fatal("stop blocked on index writer")
	}
}
