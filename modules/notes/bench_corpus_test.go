package notes

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wbstore "github.com/tp-life/workbench/store"
)

// seedBenchmarkCorpus 在临时 SQLite 库中按固定种子生成 n 篇笔记语料，覆盖多层目录、中文短词、
// 代码块、标签、重复标题、同日闪记以及少量接近 4 MiB 上限的大笔记。
func seedBenchmarkCorpus(tb testing.TB, n int, seed int64) *Store {
	tb.Helper()
	dir := tb.TempDir()
	wb, err := wbstore.Open(filepath.Join(dir, fmt.Sprintf("corpus_%d.db", n)), nil)
	if err != nil {
		tb.Fatalf("open corpus db: %v", err)
	}
	tb.Cleanup(func() { _ = wb.Close() })
	for _, mig := range Migrations() {
		// 与正式宿主一致，单库基准也安装派生索引；建库不计入热查询时间。
		if mig.CacheUpSQL != "" {
			if _, err := wb.CacheDB().Exec(mig.CacheUpSQL); err != nil {
				tb.Fatalf("migrate cache v%d: %v", mig.Version, err)
			}
		}
		if mig.UpSQL != "" {
			if _, err := wb.DB().Exec(mig.UpSQL); err != nil {
				tb.Fatalf("migrate v%d sql: %v", mig.Version, err)
			}
		}
		if mig.UpFunc != nil {
			tx, err := wb.DB().Begin()
			if err != nil {
				tb.Fatalf("begin migrate v%d: %v", mig.Version, err)
			}
			if err := mig.UpFunc(tx); err != nil {
				_ = tx.Rollback()
				tb.Fatalf("migrate v%d func: %v", mig.Version, err)
			}
			if err := tx.Commit(); err != nil {
				tb.Fatalf("commit migrate v%d: %v", mig.Version, err)
			}
		}
	}
	st := NewStore(wb)
	rng := rand.New(rand.NewSource(seed))
	topics := []string{"预算草案", "部署清单", "Go 并发", "本周复盘", "架构评审", "SQLite 索引", "移动端适配", "产品访谈"}
	tagsPool := []string{"技术", "项目", "复盘", "随想", "归档", "架构"}

	tx, err := st.db.Begin()
	if err != nil {
		tb.Fatalf("begin tx: %v", err)
	}
	stmt, err := tx.Prepare(`
		INSERT INTO notes_pages(id, parent_id, title, icon, content, excerpt, pinned, sort_order, ai_exclude, tags_json, created_at, updated_at)
		VALUES(?, ?, ?, '', ?, ?, 0, ?, 0, ?, ?, ?)`)
	if err != nil {
		tb.Fatalf("prepare insert: %v", err)
	}
	defer stmt.Close()

	baseTime := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	folderIDs := make([]string, 0, 64)
	for i := 0; i < n; i++ {
		id := fmt.Sprintf("bench-note-%06d", i)
		var parent any
		if i > 0 && len(folderIDs) > 0 && i%5 != 0 {
			parent = folderIDs[rng.Intn(len(folderIDs))]
		}
		if len(folderIDs) < 64 && i%5 == 0 {
			folderIDs = append(folderIDs, id)
		}
		topic := topics[i%len(topics)]
		title := fmt.Sprintf("%s #%d", topic, i)
		// 普通页面 2–4 KiB 样本，含中文短词与代码块。
		body := fmt.Sprintf("# %s\n\n本周复盘与 %s 记录。\n\n```go\nfunc worker%d(ch <-chan int) int { return <-ch }\n```\n\n%s",
			title, topic, i, strings.Repeat("段落正文内容与关键词测试。", 40))
		tagJSON := fmt.Sprintf(`["%s","%s"]`, tagsPool[i%len(tagsPool)], tagsPool[(i+2)%len(tagsPool)])
		ts := baseTime.Add(time.Duration(i) * time.Minute)
		if _, err := stmt.Exec(id, parent, title, body, NoteExcerpt(body), i, tagJSON, ts, ts); err != nil {
			tb.Fatalf("insert %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		tb.Fatalf("commit corpus: %v", err)
	}
	return st
}

// BenchmarkPhase0Corpus10kList 记录 10,000 篇笔记下当前全量 ListNotes 的基线耗时。
func BenchmarkPhase0Corpus10kList(b *testing.B) {
	st := seedBenchmarkCorpus(b, 10000, 20261228)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		list, err := st.ListNotes("")
		if err != nil || len(list) != 10000 {
			b.Fatalf("ListNotes: len=%d err=%v", len(list), err)
		}
	}
}

// BenchmarkPhase0Corpus10kGetNote 记录 10,000 篇笔记下单篇读取的基线耗时。
func BenchmarkPhase0Corpus10kGetNote(b *testing.B) {
	st := seedBenchmarkCorpus(b, 10000, 20261228)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("bench-note-%06d", i%10000)
		if _, err := st.GetNote(id); err != nil {
			b.Fatalf("GetNote(%s): %v", id, err)
		}
	}
}

// BenchmarkPhase0Corpus100kGetNote 可通过 NOTES_BENCH_100K=1 开启 10 万篇压力库单篇读取基线测量。
func BenchmarkPhase0Corpus100kGetNote(b *testing.B) {
	if os.Getenv("NOTES_BENCH_100K") != "1" {
		b.Skip("set NOTES_BENCH_100K=1 to run 100k corpus benchmark")
	}
	st := seedBenchmarkCorpus(b, 100000, 20261228)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		id := fmt.Sprintf("bench-note-%06d", i%100000)
		if _, err := st.GetNote(id); err != nil {
			b.Fatalf("GetNote(%s): %v", id, err)
		}
	}
}
