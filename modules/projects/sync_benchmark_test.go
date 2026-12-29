// 本文件固定目标任务和载荷，测量无关记录增长对单条同步导出的影响。
package projects

import (
	"fmt"
	"testing"

	"github.com/tp-life/workbench/syncer"
)

// BenchmarkProjectTaskExport 用 b（*testing.B）控制采样和内存统计，无返回值。
// 夹具建库、导出失败或找不到目标时立即失败，避免错误路径被误记为性能提升。
func BenchmarkProjectTaskExport(b *testing.B) {
	for _, size := range []int{1, 1000, 10000, 100000} {
		// 每个 b（*testing.B）使用独立库并报告单条载荷大小，无返回值，错误由子基准报告。
		b.Run(fmt.Sprintf("tasks_%d", size), func(b *testing.B) {
			_, st := openTestProjectsStore(b)
			p, err := st.CreateProject(Project{Name: "基准"})
			if err != nil {
				b.Fatal(err)
			}
			// 递归生成固定编号和日期，一次语句原子写入。无并发和出站，建库耗时不计入采样。
			_, err = st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<?)
				INSERT INTO projects_tasks(id,project_id,number,title,created_at,updated_at)
				SELECT 'task-'||n, ?, n, '任务'||n, '2026-01-01 00:00:00', '2026-01-01 00:00:00' FROM seq`, size, p.ID)
			if err != nil {
				b.Fatal(err)
			}
			a := NewProjectsAdapter(st)
			b.ReportAllocs()
			var payloadSize int
			for b.Loop() {
				rec, err := a.ExportEntity(b.Context(), "task", "task-1", syncer.ExportOpts{})
				if err != nil || rec == nil {
					b.Fatalf("任务导出失败 %v", err)
				}
				payloadSize = len(rec.Payload)
			}
			b.ReportMetric(float64(payloadSize), "payload-B")
		})
	}
}

// BenchmarkBoardMove 用 b（*testing.B）测量不同列长下单次定位与出站登记，无返回值。
// 预留位置间隙以测量常规拖动，数据准备、查询基线和核对出站不计时，回执或行数异常时失败。
func BenchmarkBoardMove(b *testing.B) {
	for _, size := range []int{10, 1000, 10000} {
		// 子基准使用独立库。参数 b 为 *testing.B，读写失败终止本组，无返回值。
		b.Run(fmt.Sprintf("column_%d", size), func(b *testing.B) {
			wb, st := openTestProjectsStore(b)
			p, err := st.CreateProject(Project{Name: "排序基准"})
			if err != nil {
				b.Fatal(err)
			}
			// 夹具单语句原子写入，不并发也不生成出站。每次在列首和列尾之间移动同一任务。
			_, err = st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<?)
    INSERT INTO projects_tasks(id,project_id,number,title,sort_order,created_at,updated_at)
    SELECT 'task-'||n, ?, n, '任务'||n, n*1024, '2026-01-01 00:00:00', '2026-01-01 00:00:00' FROM seq`, size, p.ID)
			if err != nil {
				b.Fatal(err)
			}
			if err := wb.ClearOutbox(SyncModProjects); err != nil {
				b.Fatal(err)
			}
			anchor, err := st.taskRow("task-2")
			if err != nil {
				b.Fatal(err)
			}
			b.ReportAllocs()
			for i := 0; b.Loop(); i++ {
				b.StopTimer()
				moving, err := st.taskRow("task-1")
				if err != nil {
					b.Fatal(err)
				}
				req := taskPositionRequest{ID: moving.ID, UpdatedAt: moving.UpdatedAt, From: TaskTodo, To: TaskTodo}
				if i%2 == 1 {
					req.AnchorID = anchor.ID
					req.AnchorVersion = anchor.UpdatedAt
				}
				b.StartTimer()
				n, err := st.positionTask(b.Context(), p.ID, req)
				if err != nil || n != 1 {
					b.Fatal(n, err)
				}
				b.StopTimer()
				rows, err := wb.ListSyncOutbox(SyncModProjects)
				if err != nil || len(rows) != 1 || rows[0].EntityID != moving.ID {
					b.Fatal(rows, err)
				}
				if err := wb.ClearOutbox(SyncModProjects); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
			b.ReportMetric(1, "task-writes/op")
			b.ReportMetric(1, "outbox/op")
		})
	}
}
