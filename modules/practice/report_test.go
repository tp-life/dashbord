// 报告接口与任务的独立验证，使用临时数据库，不连接模型、笔记服务或真实用户资料。
package practice

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
)

// TestReportAuto 接收测试上下文 t，无返回值。核对授权起始日、暂停、同周期去重和回收安全，任何多余写入均失败。
func TestReportAuto(t *testing.T) {
	_, s := openTestPracticeStore(t)
	m := Module{Store: s}
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	day := domain.Day{Date: "2026-12-01", Zone: "UTC"}
	tomorrow := now.AddDate(0, 0, 1)
	// check 接收检查时间、模块启用状态和预期新增标志，无返回值。失败时输出任务实际结果。
	check := func(at time.Time, enabled, want bool) {
		t.Helper()
		// 无参回调返回当前模拟的模块开关，无错误或外部依赖。
		created, err := m.generateDueReport(at, func() bool { return enabled })
		if err != nil || created != want {
			t.Fatal(at, created, err)
		}
	}
	if _, err := s.CreatePracticeAttempt(PracticeAttempt{Slug: "two-sum", Grade: "hard", FinishedAt: now, Code: "私有代码"}); err != nil {
		t.Fatal(err)
	}
	check(tomorrow, true, false)
	// edit 接收一次报告修改，无返回值。事务提交失败时终止，避免后续步骤错误使用未提交数据。
	edit := func(v domain.ReportEdit) {
		// 接收当前事务仓储并返回持久化错误，无额外锁或嵌套事务。
		if err := s.write(func(u *Store) error { _, err := u.editReport(v, now); return err }); err != nil {
			t.Fatal(err)
		}
	}
	edit(domain.ReportEdit{Field: "schedule", Since: &day, Value: "daily"})
	check(now, true, false)
	check(tomorrow, false, false)
	check(tomorrow, true, true)
	check(tomorrow, true, false)
	index, err := s.reportIndex(tomorrow, "UTC")
	if err != nil || len(index.Reports) != 1 {
		t.Fatal(index, err)
	}
	id := index.Reports[0].ID
	r, err := s.storedReport(id, false)
	if err != nil || r.Stats.Weak != 1 || strings.Contains(reportMarkdown(r), "私有代码") {
		t.Fatal(r, err)
	}
	edit(domain.ReportEdit{Field: "visibility", Report: id, Value: "trash"})
	check(tomorrow, true, false)
	check(tomorrow.AddDate(0, 0, 1), true, false)
}

// TestReportTicket 接收测试上下文 t，无返回值。票据须同时绑定身份、内容和报告，两个并发确认只能有一个成功。
func TestReportTicket(t *testing.T) {
	var gate noteGate
	token, err := gate.token("", "a", "r", "body")
	if err != nil || token == "" {
		t.Fatal(token, err)
	}
	for _, v := range [][3]string{{"b", "r", "body"}, {"a", "other", "body"}, {"a", "r", "new"}} {
		if _, err = gate.token(token, v[0], v[1], v[2]); err == nil {
			t.Fatal("错误授权", v)
		}
	}
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		// 无参并发确认，不返回结果。计数使用原子操作，避免测试自身引入数据竞争。
		go func() {
			defer wg.Done()
			if _, err := gate.token(token, "a", "r", "body"); err == nil {
				passed.Add(1)
			}
		}()
	}
	wg.Wait()
	if passed.Load() != 1 {
		t.Fatal(passed.Load())
	}
}
