// 验证本机报告任务和可同步的历史报告之间的提交边界。只使用临时模块库，数据库触发器模拟分段提交失败。
package practice

import (
	"bytes"
	"dashbord/modules/practice/domain"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
	"testing"
	"time"
)

// TestBatchCheckpoints 接收测试上下文 t，无返回值。模拟运行失败、重启、陈旧进度、跨身份控制与恢复，报告或进度单独提交时失败。
func TestBatchCheckpoints(t *testing.T) {
	wb, s := openTestPracticeStore(t)
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	start := batchCommand{Action: "start", ID: uuid.NewString(), Confirm: true, Kind: "daily", Total: 3, Anchor: domain.Day{Date: "2026-12-03", Zone: "UTC"}}
	for n := 1; n <= 2; n++ {
		if _, err := s.CreatePracticeAttempt(PracticeAttempt{Slug: "two-sum", Grade: "hard", FinishedAt: now.AddDate(0, 0, -n)}); err != nil {
			t.Fatal(err)
		}
	}
	// change 接收当前控制动作，返回重新读取的任务。重复创建、过期进度或错误身份可见时立即失败。
	change := func(cmd batchCommand) domain.ReportBatch {
		t.Helper()
		if err := s.changeBatch("a", cmd, now); err != nil {
			t.Fatal(err)
		}
		jobs, err := s.batchList("a")
		if err != nil || len(jobs) != 1 {
			t.Fatal(jobs, err)
		}
		return jobs[0]
	}
	original := change(start)
	if change(start) != original {
		t.Fatal("重复创建改变进度")
	}
	pause := batchCommand{ID: start.ID, Action: "pause", Control: 1}
	if s.changeBatch("b", pause, now) == nil {
		t.Fatal("跨身份控制任务")
	}
	paused := change(pause)
	if added, err := s.processBatch(t.Context(), original, now); err != nil || added {
		t.Fatal("暂停后陈旧任务写入", err)
	}
	if s.changeBatch("a", pause, now) == nil {
		t.Fatal("过期控制版本仍能写入")
	}
	current := change(batchCommand{ID: start.ID, Action: "resume", Control: paused.Control})
	if added, err := s.processBatch(t.Context(), current, now); err != nil || !added {
		t.Fatal(added, err)
	}
	// 重建仓储，丢弃全部内存状态。首段不得重跑，第二段的报告、进度和同步意图应共同回滚。
	s = NewStore(wb)
	next, ok, err := s.nextBatch()
	if err != nil || !ok || next.Done != 1 || next.Saved != 1 || next.State != "running" {
		t.Fatal(next, err)
	}
	if _, err = wb.DB().Exec(`CREATE TRIGGER fail_checkpoint BEFORE UPDATE ON practice_report_jobs BEGIN SELECT raise(ABORT,'checkpoint'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = s.processBatch(t.Context(), next, now); err == nil {
		t.Fatal("分段提交故障未返回")
	}
	if _, err = wb.DB().Exec("DROP TRIGGER fail_checkpoint"); err != nil {
		t.Fatal(err)
	}
	index, err := s.reportIndex(now, "UTC")
	if err != nil || len(index.Reports) != 1 {
		t.Fatal("第二期未与进度一同回滚", err, index)
	}
	if err = s.failBatch(next); err != nil {
		t.Fatal(err)
	}
	if _, ok, err = s.nextBatch(); err != nil || ok {
		t.Fatal("失败任务被盲重试", err)
	}
	current = change(batchCommand{ID: start.ID, Action: "resume", Control: next.Control})
	if current.Done != 1 {
		t.Fatal(current)
	}
	if saved, err := s.processBatch(t.Context(), current, now); err != nil || !saved {
		t.Fatal(err)
	}
	if saved, err := s.processBatch(t.Context(), current, now); err != nil || saved {
		t.Fatal("过期分段重复处理", err)
	}
	// 恢复前只归档正式报告，检查点既不能被复制也不能借恢复过程续写新的学习库。
	ad := NewPracticeAdapter(s)
	scope, err := ad.PrepareDeviceArchive(t.Context(), syncer.ExportOpts{}, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	records, err := ad.ExportAll(scope, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	reports := 0
	for _, rec := range records {
		if rec.EntityType == "report" {
			reports++
		}
		if bytes.Contains(rec.Payload, []byte(start.ID)) {
			t.Fatal("归档复制了任务")
		}
	}
	if reports != 2 {
		t.Fatal(reports)
	}
	if _, err = ad.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	jobs, err := s.batchList("a")
	if err != nil || len(jobs) != 1 || jobs[0].State != "cancelled" || jobs[0].Done != 2 {
		t.Fatal(jobs, err)
	}
}

// TestBatchCalendar 接收测试上下文 t，无返回值。按日历覆盖闰月、周一、跨夏令时与最后一个空分段，任何日期漂移均失败。
func TestBatchCalendar(t *testing.T) {
	for _, row := range [][4]string{{"monthly", "2024-03-31", "2024-02-01", "2024-02-29"}, {"weekly", "2026-03-09", "2026-03-02", "2026-03-08"}, {"daily", "2026-03-09", "2026-03-08", "2026-03-08"}} {
		anchor := domain.Day{Date: row[1], Zone: "America/New_York"}
		now, _, err := anchor.Bounds()
		if err != nil {
			t.Fatal(err)
		}
		b, err := domain.NewReportBatch(uuid.NewString(), anchor, row[0], 1, false, now)
		if err != nil {
			t.Fatal(err)
		}
		period, end, err := b.Next()
		if err != nil || period.Day.Date != row[2] || end != row[3] {
			t.Fatal(period, end, err)
		}
		b.Advance(false, false)
		if b.State != "done" || b.Saved != 0 || b.Done != 1 {
			t.Fatal(b)
		}
	}
}
