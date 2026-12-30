// 本文件固定目标任务和载荷，测量无关记录增长对单条同步导出的影响。
package projects

import (
	"encoding/json"
	"fmt"
	"strings"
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

// prepareBoardMove 接收 t（testing.TB）和 size（列长），返回独立仓储和项目标识。
// 位置保留间隙，以便隔离常规移动的成本。初始化失败或无法清空建库出站时终止本组。
func prepareBoardMove(t testing.TB, size int) (*Store, string) {
	t.Helper()
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "排序基准"})
	if err != nil {
		t.Fatal(err)
	}
	// 夹具单语句原子写入，不并发也不生成出站。每次在列首和列尾之间移动同一任务。
	_, err = st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<?)
    INSERT INTO projects_tasks(id,project_id,number,title,sort_order,created_at,updated_at)
    SELECT 'task-'||n, ?, n, '任务'||n, n*1024, '2026-01-01 00:00:00', '2026-01-01 00:00:00' FROM seq`, size, p.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	return st, p.ID
}

// TestBoardIndexUpgrade 接收 t（*testing.T），无返回值。验证已有任务的 v37 库只增加定位索引。
// 使用同一临时库串行执行迁移。任何时间戳、正文、同步摘要变化或新增出站均为失败。
func TestBoardIndexUpgrade(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:37])
	project, err := st.CreateProject(Project{Name: "原有看板"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: project.ID, Title: "保留位置"})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	a := NewProjectsAdapter(st)
	before, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
	if err != nil || before == nil {
		t.Fatal("未取得原有任务", err)
	}
	if err := wb.MigrateModule(SyncModProjects, migrations); err != nil {
		t.Fatal(err)
	}
	after, err := a.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{})
	if err != nil || after == nil || after.Hash != before.Hash {
		t.Fatal("迁移改变了卡片正文", err)
	}
	got, err := st.taskRow(task.ID)
	if err != nil || !got.UpdatedAt.Equal(task.UpdatedAt) {
		t.Fatal("迁移改变了卡片版本", err)
	}
	checkSyncOutboxEmpty(t, st)
}

// TestBoardMoveQueryBudget 接收 t（*testing.T），无返回值。比较同列移到末尾和锚点之前的实际 SQL 成本。
// 分开核对业务写入数、含登记的数据库总变更、出站身份和按出站导出的任务。无关行增加导致范围扩大时失败。
func TestBoardMoveQueryBudget(t *testing.T) {
	var first [2]syncCost
	for _, size := range []int{10, 1000, 10000} {
		// 子测试接收 t（*testing.T），使用同一文件的两条连接串行核对提交结果，无返回值，失败保留计划日志。
		t.Run(fmt.Sprintf("column_%d", size), func(t *testing.T) {
			st, project := prepareBoardMove(t, size)
			observed, probe := observeSyncStore(t, st)
			// 首次定位本机写保护路径不属于移动操作，先独立完成。计量时包含移动事务和提交后的登记。
			if err := observed.beginProjectWrite(); err != nil {
				t.Fatal(err)
			}
			observed.endProjectWrite()
			anchor, err := st.taskRow("task-2")
			if err != nil {
				t.Fatal(err)
			}
			for direction, label := range []string{"列尾", "锚点前"} {
				moving, err := st.taskRow("task-1")
				if err != nil {
					t.Fatal(err)
				}
				req := taskPositionRequest{ID: moving.ID, UpdatedAt: moving.UpdatedAt, From: TaskTodo, To: TaskTodo}
				if direction == 1 {
					req.AnchorID, req.AnchorVersion = anchor.ID, anchor.UpdatedAt
				}
				// 无参回调只执行一次移动，未命中真实写入或错误均立即中止。独立核对放在回调外以免多计查询。
				cost := probe.inspect(t, observed.db, func() {
					if n, err := observed.positionTask(t.Context(), project, req); err != nil || n != 1 {
						t.Fatal("意外的任务写入数", n, err)
					}
				})
				// 列配置由参数中的短数组给出。只允许遍历这些固定参数，禁止全表读取或为定位邻居重排整列。
				for _, query := range probe.queries {
					for _, node := range query.plan {
						if strings.HasPrefix(node, "SCAN json_each VIRTUAL TABLE") && strings.Contains(query.sql, columnFilter) {
							continue
						}
						if (strings.HasPrefix(node, "SCAN ") && node != "SCAN CONSTANT ROW") || strings.Contains(node, "TEMP B-TREE FOR") {
							t.Errorf("%s定位出现全扫或临时排序 %s", label, node)
						}
					}
				}
				if size == 10 {
					first[direction] = cost
				} else if cost != first[direction] {
					t.Fatal("无关卡片改变移动成本", label, first[direction], cost)
				}
				items, err := st.wb.ListSyncOutbox(SyncModProjects)
				if err != nil || len(items) != 1 || items[0].EntityType != "task" || items[0].EntityID != moving.ID || items[0].Deleted {
					t.Fatal("移动未登记唯一的任务更新", err)
				}
				// 模拟按出站键单独取件。只统计实际交给传输层的正文，不能由移动返回的写入数推断对象数。
				row, err := NewProjectsAdapter(st).ExportEntity(t.Context(), items[0].EntityType, items[0].EntityID, syncer.ExportOpts{})
				if err != nil || row == nil || row.EntityID != moving.ID || row.Deleted {
					t.Fatal("无法导出移动后的任务", err)
				}
				var saved projectTaskPayload
				if err := json.Unmarshal(row.Payload, &saved); err != nil || saved.ProjectID != project ||
					(direction == 0 && saved.SortOrder <= size*1024) || (direction == 1 && saved.SortOrder >= anchor.SortOrder) {
					t.Fatal("导出未反映目标位置", label, err)
				}
				t.Logf("%s sql=%d rows=%d writes=%d outbox=%d objects=%d bytes=%d", label, cost.statements,
					cost.rows, cost.writes, len(items), payloadObjects(t, row.Payload), len(row.Payload))
				if err := st.wb.ClearOutbox(SyncModProjects); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkBoardMove 用 b（*testing.B）测量不同列长下单次定位与出站登记，无返回值。
// 预留位置间隙以测量常规拖动，数据准备、查询基线和核对出站不计时，回执或行数异常时失败。
func BenchmarkBoardMove(b *testing.B) {
	for _, size := range []int{10, 1000, 10000} {
		// 子基准使用独立库。参数 b 为 *testing.B，读写失败终止本组，无返回值。
		b.Run(fmt.Sprintf("column_%d", size), func(b *testing.B) {
			st, project := prepareBoardMove(b, size)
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
				n, err := st.positionTask(b.Context(), project, req)
				if err != nil || n != 1 {
					b.Fatal(n, err)
				}
				b.StopTimer()
				rows, err := st.wb.ListSyncOutbox(SyncModProjects)
				if err != nil || len(rows) != 1 || rows[0].EntityID != moving.ID {
					b.Fatal(rows, err)
				}
				if err := st.wb.ClearOutbox(SyncModProjects); err != nil {
					b.Fatal(err)
				}
				b.StartTimer()
			}
			b.ReportMetric(1, "task-writes/op")
			b.ReportMetric(1, "outbox/op")
		})
	}
}
