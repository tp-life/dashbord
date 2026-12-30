// 原版与当前版共用的单任务同步采样。只调用两个版本都支持的项目仓储和工作台协议。
// 合成数据和时长仅留在测试临时库与本机报告中，不进入用户同步或备份。
package projects

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"testing"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// comparisonRecords 接收 t（*testing.T）、st（临时项目仓储）和 size（任务总数），返回两个可交替写入的版本。
// 独占样本库先生成两份真实消息，再扩大无关任务量，避免把准备阶段的全量扫描算入样本。身份、编号变化或建库失败立即中止。
func comparisonRecords(t *testing.T, st *Store, size int) [2]syncer.ChangeRecord {
	t.Helper()
	fixed := time.Unix(1767225600, 0).UTC()
	project := ProjectSyncRow{ID: "00000069-0003-4000-8000-000000000001", Name: "单任务对照", Slug: "sync-cost", CreatedAt: fixed}
	if adjusted, err := st.SyncUpsertProject(project, false); err != nil || adjusted {
		t.Fatal("无法建立固定项目", err)
	}
	adapter := NewProjectsAdapter(st)
	var versions [2]syncer.ChangeRecord
	task := Task{ID: "task-1", ProjectID: project.ID, Number: 1, Status: TaskTodo, CreatedAt: fixed}
	for i, title := range []string{"版本甲", "版本乙"} {
		task.Title = title
		if adjusted, err := st.SyncUpsertTask(task); err != nil || adjusted {
			t.Fatal("无法建立固定任务", err)
		}
		row, err := adapter.ExportEntity(t.Context(), "task", task.ID, syncer.ExportOpts{DeviceID: "remote"})
		if err != nil || row == nil || row.Hash == "" || row.EntityID != task.ID {
			t.Fatal("无法取得对照正文", err)
		}
		versions[i] = *row
	}
	if versions[0].Hash == versions[1].Hash || len(versions[0].Payload) != len(versions[1].Payload) {
		t.Fatal("两个版本应有等长但不同的正文")
	}
	if size > 1 {
		// 单语句内原子生成无关行。主键和编号都从 2 开始，不能碰到固定目标，也不生成本机出站。
		_, err := st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(2) UNION ALL SELECT n+1 FROM seq WHERE n<?)
 INSERT INTO projects_tasks(id,project_id,number,title,created_at,updated_at)
 SELECT 'task-'||n,?,n,'任务'||n,'2026-01-01 00:00:00','2026-01-01 00:00:00' FROM seq`, size, project.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	var count int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM projects_tasks WHERE project_id=?", project.ID).Scan(&count); err != nil || count != size {
		t.Fatal("对照任务数量不符", count, err)
	}
	return versions
}

// logComparison 接收 t（*testing.T）、op（操作名）、cost（独立观测结果）及 ns（连续一百轮的纳秒数）。
// 保留原顺序并在副本上计算最近秩分位数，无返回值。样本不完整时拒绝给出性能结论。
func logComparison(t *testing.T, op string, cost syncCost, ns []int64) {
	t.Helper()
	if len(ns) != 100 {
		t.Fatal("对照样本不足", op)
	}
	sorted := slices.Clone(ns)
	slices.Sort(sorted)
	t.Logf("%s sql=%d rows=%d writes=%d scans=%d p50_ns=%d p95_ns=%d max_ns=%d raw_ns=%v",
		op, cost.statements, cost.rows, cost.writes, cost.scans, sorted[49], sorted[94], sorted[99], ns)
}

// sampleTaskComparison 接收 t（*testing.T）、size（任务总数）和 baseline（是否运行原版），返回导出与合入的查询成本。
// 两个连接串行使用。观测、预热、逐次核验及内核账本更新均在计时外，任一回执异常均终止整组。
func sampleTaskComparison(t *testing.T, size int, baseline bool) [2]syncCost {
	t.Helper()
	wb, st := openTestProjectsStore(t)
	versions := comparisonRecords(t, st, size)
	if (len(versions[0].FieldHLCs) == 0) != baseline {
		t.Fatal("当前程序的字段协议与要求的对照版本不符")
	}
	var sqlite string
	if err := st.db.QueryRow("SELECT sqlite_version()").Scan(&sqlite); err != nil {
		t.Fatal(err)
	}
	t.Logf("tasks=%d sqlite=%s payload_B=%d hashes=%s,%s", size, sqlite, len(versions[0].Payload), versions[0].Hash, versions[1].Hash)
	observed, probe := observeSyncStore(t, st)
	normal := NewProjectsAdapter(st)
	instrumented := NewProjectsAdapter(observed)
	var costs [2]syncCost
	var exports, applies []int64
	// 第 0 轮预热观测连接，第 1 轮采集执行计划。再预热三轮正式连接，只统计随后一百轮。
	for i := 0; i < 105; i++ {
		a := normal
		if i < 2 {
			a = instrumented
		}
		current, next := versions[1-i%2], versions[i%2]
		next.DeviceID = "remote"
		next.BaseHLC = fmt.Sprintf("1800000000000-%06d-remote", i+1)
		next.HLC = fmt.Sprintf("1800000000000-%06d-remote", i+2)
		base := wbstore.SyncState{Module: SyncModProjects, EntityType: "task", EntityID: current.EntityID,
			BaseHash: current.Hash, BaseHLC: next.BaseHLC, FieldHLCs: current.FieldHLCs}
		// 每次都从前一轮实际写入的正文开始，账本单独提交，不能把游标保存算成适配器写放大。
		if err := wb.UpsertSyncState(base); err != nil {
			t.Fatal(err)
		}
		var exportNS, applyNS int64
		// 无参导出操作只计适配器调用。返回值在计时后逐字节核验，失败直接报告给本轮测试。
		export := func() {
			start := time.Now()
			got, err := a.ExportEntity(t.Context(), "task", current.EntityID, syncer.ExportOpts{DeviceID: "local"})
			exportNS = time.Since(start).Nanoseconds()
			if err != nil || got == nil || got.Hash != current.Hash || !bytes.Equal(got.Payload, current.Payload) {
				t.Fatal("导出与上一轮实际写入不符", i, err)
			}
		}
		// 无参合入操作每轮切换标题，无返回值。拒绝跳过、延迟、冲突、回推及额外实体。
		apply := func() {
			start := time.Now()
			res, err := a.ApplyRemote(t.Context(), next, &base, syncer.ApplyOpts{LocalDeviceID: "local"})
			applyNS = time.Since(start).Nanoseconds()
			if err != nil || !res.Applied || !res.NotifyChange || res.Deferred || res.NeedsPush ||
				res.Conflict != nil || len(res.ExtraPush) != 0 || res.NewHash != next.Hash {
				t.Fatal("本轮没有完成预期写入", i, err)
			}
		}
		if i == 1 {
			costs[0] = probe.inspect(t, observed.db, export)
			costs[1] = probe.inspect(t, observed.db, apply)
			if costs[0].writes != 0 || costs[1].writes != 1 || (!baseline && (costs[0].scans != 0 || costs[1].scans != 0)) {
				t.Fatal("对照读写范围异常", costs)
			}
		} else {
			export()
			apply()
		}
		if i >= 5 {
			exports = append(exports, exportNS)
			applies = append(applies, applyNS)
		}
	}
	// 最后一轮没有后续导出，独立回读并检查本模块出站。单线程临时库没有后台发送者，不存在出站被消费的窗口。
	last, err := st.GetTask(versions[0].EntityID)
	if err != nil || last == nil || last.Title != "版本甲" || last.Number != 1 {
		t.Fatal("最终任务未正确保存", err)
	}
	if entries, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(entries) != 0 {
		t.Fatal("生成意外出站记录", len(entries), err)
	}
	logComparison(t, "export", costs[0], exports)
	logComparison(t, "apply", costs[1], applies)
	return costs
}

// TestTaskSyncComparison 接收 t（*testing.T），无返回值。仅显式要求时运行较慢的原版全扫描。
// 新版在所有规模下应有相同查询范围，原版必须观测到真实的全量读取，配置错误或漏采均失败。
func TestTaskSyncComparison(t *testing.T) {
	mode := os.Getenv("PROJECTS_SYNC_COMPARE")
	if mode == "" {
		t.Skip("按需执行跨版本对照")
	}
	if mode != "baseline" && mode != "current" {
		t.Fatal("PROJECTS_SYNC_COMPARE 仅接受 baseline 或 current")
	}
	var first [2]syncCost
	for _, size := range []int{1, 1000, 10000, 100000} {
		// 子测试接收 t（*testing.T），独立关闭每个规模的测试库。失败时停止后续规模，无返回值。
		if !t.Run(fmt.Sprintf("tasks_%d", size), func(t *testing.T) {
			costs := sampleTaskComparison(t, size, mode == "baseline")
			if size == 1 {
				first = costs
			} else if mode == "current" && costs != first {
				t.Fatal("当前版读写范围随任务数增长", first, costs)
			} else if mode == "baseline" && (costs[0].rows < size || costs[1].rows < size) {
				t.Fatal("没有观察到原版的全量读取", costs)
			}
		}) {
			return
		}
	}
}
