// 单条任务同步预算。固定任务身份、两个清单子项及变更内容，只增加同一项目内的无关记录。
package projects

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/board"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// taskSyncPair 的两个方向分别写入相同长度的新标题，避免循环从第二次开始只测同一摘要的跳过路径。
type taskSyncPair struct {
	base wbstore.SyncState
	next syncer.ChangeRecord
}

// prepareTaskSync 接收 t（测试上下文）和 size（任务总量），返回独立仓储和可交替使用的两份消息。
// 样本只在测试库的独占建库阶段插入，无并发和事件发布。任何写入、字段基线或载荷错误都终止本组。
func prepareTaskSync(t testing.TB, size int) (*Store, [2]taskSyncPair) {
	t.Helper()
	wb, st := openTestProjectsStore(t)
	p, _, err := st.createEmptyProject("00000069-0003-4000-8000-000000000001", "单条合入")
	if err != nil {
		t.Fatal(err)
	}
	if size > 1 {
		// 单条递归插入语句原子建立无关任务。只增加任务数，目标的编号、创建时间、检查项和项目标识保持不变。
		_, err = st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(2) UNION ALL SELECT n+1 FROM seq WHERE n<?)
 INSERT INTO projects_tasks(id,project_id,number,title,created_at,updated_at)
 SELECT 'task-'||n,?,n,'任务'||n,'2026-01-01 00:00:00','2026-01-01 00:00:00' FROM seq`, size, p.ID)
		if err != nil {
			t.Fatal(err)
		}
	}
	task := Task{ID: "task-1", ProjectID: p.ID, Number: 1, Title: "版本甲", Status: TaskTodo, CreatedAt: time.Unix(1767225600, 0).UTC(),
		Work: &board.Work{Checks: board.Checklist{
			"one": {Text: "核对版本", Revision: 1},
			"two": {Text: "保留归属", Position: 1, Done: true, Revision: 2},
		}}}
	if adjusted, err := st.SyncUpsertTask(task); err != nil || adjusted {
		t.Fatal("固定目标建库失败", err)
	}
	if err = wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	var pairs [2]taskSyncPair
	for i, title := range []string{"版本甲", "版本乙"} {
		task.Title = title
		rec, err := encodeProjectRecord("task", task.ID, toTaskPayload(task))
		if err != nil {
			t.Fatal(err)
		}
		if err = exportFields(&rec, nil, "remote"); err != nil {
			t.Fatal(err)
		}
		pairs[i].base = wbstore.SyncState{Module: SyncModProjects, EntityType: "task", EntityID: task.ID,
			BaseHash: rec.Hash, BaseHLC: "1800000000000-00001-local", FieldHLCs: rec.FieldHLCs}
		pairs[1-i].next = rec
	}
	for i := range pairs {
		pair := &pairs[i]
		pair.next.BaseHLC = pair.base.BaseHLC
		pair.next.HLC = "1800000001000-00001-remote"
		pair.next.DeviceID = "remote"
		if err = exportFields(&pair.next, &pair.base, "remote"); err != nil {
			t.Fatal(err)
		}
	}
	// 给单条导出提供真实账本。合入基线由内核调用方传入，基准不把内核提交游标所需的额外写入计入适配器。
	if err = wb.UpsertSyncState(pairs[0].base); err != nil {
		t.Fatal(err)
	}
	return st, pairs
}

// payloadObjects 接收 t（测试上下文）与 body（单条便携正文），返回实际编码到正文的 JSON 对象数量，非法编码立即失败。
// 按对象边界计数，包含子项和容器，不把字符串中的花括号算作对象，也不推断内部编码函数调用次数。
func payloadObjects(t testing.TB, body []byte) int {
	t.Helper()
	d := json.NewDecoder(bytes.NewReader(body))
	count := 0
	for {
		token, err := d.Token()
		if err == io.EOF {
			return count
		}
		if err != nil {
			t.Fatal(err)
		}
		if token == json.Delim('{') {
			count++
		}
	}
}

// applyTaskPair 接收 t（基准或测试）、a（被测适配器）和 pair（已有正文与下一版本），无返回值。
// 必须实际写入且不产生回推、冲突或额外记录。拒绝将去重、延迟处理和错误路径的耗时算作合入。
func applyTaskPair(t testing.TB, a *ProjectsAdapter, pair *taskSyncPair) {
	res, err := a.ApplyRemote(t.Context(), pair.next, &pair.base, syncer.ApplyOpts{LocalDeviceID: "local"})
	if err != nil || !res.Applied || !res.NotifyChange || res.Deferred || res.Conflict != nil || res.NeedsPush ||
		len(res.ExtraPush) != 0 || res.NewHash != pair.next.Hash {
		t.Fatal("未完成单条任务合入或出现额外回推", err)
	}
}

// measure 接收 t（测试上下文）、db（观测库）和 action（单次适配器操作），返回当前版本的查询成本。
// 按本版仓储的完整查询识别主键读取，拒绝表扫描和覆盖索引全扫。旧版没有这条按键查询，另做原始对照。
func (p *syncProbe) measure(t testing.TB, db *sql.DB, action func()) syncCost {
	t.Helper()
	cost := p.inspect(t, db, action)
	if cost.scans != 0 {
		t.Errorf("单条同步出现 %d 个非常量扫描节点", cost.scans)
	}
	for _, q := range p.queries {
		if strings.HasPrefix(q.sql, taskSelect(true)+" WHERE id=?") {
			cost.taskReads++
		}
	}
	return cost
}

// taskSyncBudget 接收 t（测试或基准）、st（独占样本库）和 pairs（交替版本），返回导出和合入的观测值。
// 先记录适配器实际执行的 SQL，再从原连接独立核对提交结果。复位在计时外完成，观测或回读不一致则终止。
func taskSyncBudget(t testing.TB, st *Store, pairs [2]taskSyncPair) (syncCost, syncCost) {
	t.Helper()
	observed, probe := observeSyncStore(t, st)
	// 观测连接也预先解析写保护路径，避免把仅首轮出现的路径查询计入每次合入。
	if err := observed.beginProjectWrite(); err != nil {
		t.Fatal(err)
	}
	observed.endProjectWrite()
	a := NewProjectsAdapter(observed)
	// 无参操作只导出指定任务，摘要不符或任何错误均终止本组，不把未找到算作导出成功。
	export := probe.measure(t, observed.db, func() {
		rec, err := a.ExportEntity(t.Context(), "task", "task-1", syncer.ExportOpts{DeviceID: "local"})
		if err != nil || rec == nil || rec.Hash != pairs[0].base.BaseHash || !bytes.Equal(rec.Payload, pairs[1].next.Payload) {
			t.Fatal("导出正文与固定样本不符", err)
		}
	})
	// 无参操作只执行一次实际写入，返回错误由合入检查直接报告。
	apply := probe.measure(t, observed.db, func() { applyTaskPair(t, a, &pairs[0]) })
	if export.taskReads != 1 || export.writes != 0 || apply.taskReads != 2 || apply.writes != 1 {
		t.Fatalf("单条任务读写范围异常，导出 %+v，合入 %+v", export, apply)
	}
	plain := NewProjectsAdapter(st)
	got, err := plain.ExportEntity(t.Context(), "task", "task-1", syncer.ExportOpts{})
	if err != nil || got == nil || !bytes.Equal(got.Payload, pairs[0].next.Payload) {
		t.Fatal("独立读取未得到完整任务与清单", err)
	}
	// 用新版本作为已确认基线重复投递。相同正文应当零写入，不能再次通知界面或生成同步回环。
	stable := pairs[1].base
	stable.BaseHLC = pairs[0].next.HLC
	replay := probe.measure(t, observed.db, func() {
		result, err := a.ApplyRemote(t.Context(), pairs[0].next, &stable, syncer.ApplyOpts{LocalDeviceID: "local"})
		if err != nil || result.Deferred || result.NeedsPush || result.NotifyChange || result.Conflict != nil || len(result.ExtraPush) != 0 {
			t.Fatal("同一版本重放产生额外同步动作", err)
		}
	})
	if replay.writes != 0 {
		t.Fatal("重复合入改写了数据库", replay)
	}
	applyTaskPair(t, plain, &pairs[1])
	checkSyncOutboxEmpty(t, st)
	return export, apply
}

// checkSyncOutboxEmpty 接收 t（测试上下文）与 st（项目仓储），无返回值。仅在事务关闭后读取本模块出站，读取失败或出现新记录立即失败。
func checkSyncOutboxEmpty(t testing.TB, st *Store) {
	t.Helper()
	entries, err := st.wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(entries) != 0 {
		t.Fatal("任务合入产生出站记录", len(entries), err)
	}
}

// TestTaskSyncQueryBudget 接收 t（测试上下文），无返回值。用两种规模核对相同调用路径，语句或返回行数随无关任务增加时失败。
func TestTaskSyncQueryBudget(t *testing.T) {
	small, pairs := prepareTaskSync(t, 1)
	firstExport, firstApply := taskSyncBudget(t, small, pairs)
	large, pairs := prepareTaskSync(t, 1000)
	nextExport, nextApply := taskSyncBudget(t, large, pairs)
	if firstExport != nextExport || firstApply != nextApply {
		t.Fatal("无关任务改变单条同步查询成本", firstExport, nextExport, firstApply, nextApply)
	}
}

// BenchmarkProjectTaskSync 接收 b（基准上下文），无返回值。按规模分别计时，排除建库和查询计划解释，回执异常时中止。
func BenchmarkProjectTaskSync(b *testing.B) {
	for _, size := range []int{1, 1000, 10000, 100000} {
		// 每个子基准持有独立的临时数据库。无并发访问，报告计时外观测的实际语句与写入范围。
		b.Run(fmt.Sprintf("tasks_%d", size), func(b *testing.B) {
			st, pairs := prepareTaskSync(b, size)
			export, apply := taskSyncBudget(b, st, pairs)
			a := NewProjectsAdapter(st)
			// 接收 b（子基准）与 cost（同一数据集的观测结果），无返回值。正文来自已独立核对的固定版本。
			report := func(b *testing.B, cost syncCost) {
				b.ReportMetric(float64(cost.statements), "sql/op")
				b.ReportMetric(float64(cost.rows), "returned-rows/op")
				b.ReportMetric(float64(cost.writes), "written-rows/op")
				b.ReportMetric(float64(payloadObjects(b, pairs[0].next.Payload)), "payload-objects/op")
				b.ReportMetric(float64(len(pairs[0].next.Payload)), "payload-B/op")
				checkSyncOutboxEmpty(b, st)
				b.ReportMetric(0, "outbox/op")
			}
			// 接收 b（单条导出基准），无返回值。持续核对目标摘要，缺项即失败。
			b.Run("Export", func(b *testing.B) {
				b.ReportAllocs()
				for b.Loop() {
					rec, err := a.ExportEntity(b.Context(), "task", "task-1", syncer.ExportOpts{DeviceID: "local"})
					if err != nil || rec == nil || rec.Hash != pairs[0].base.BaseHash {
						b.Fatal("单条任务导出失败", err)
					}
				}
				report(b, export)
			})
			// 接收 b（合入基准），无返回值。每次反转标题，稳定走真实更新路径，避免将重放耗时记为写入。
			b.Run("Apply", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; b.Loop(); i++ {
					applyTaskPair(b, a, &pairs[i%2])
				}
				report(b, apply)
			})
		})
	}
}

// TestTaskNumberOrderAcrossDevices 接收 t（测试上下文），无返回值。在两份独立数据库以相反顺序接收改号和占号。
// 两端需收敛到相同正文，重放旧编号不应再次改号、覆盖清单、恢复旧号解析或产生本机出站。
func TestTaskNumberOrderAcrossDevices(t *testing.T) {
	left, pairs := prepareTaskSync(t, 1)
	right, _ := prepareTaskSync(t, 1)
	first := NewProjectsAdapter(left)
	second := NewProjectsAdapter(right)
	task, err := right.taskRow("task-1")
	if err != nil {
		t.Fatal(err)
	}
	// 右端先发现离线重号。标识字典序更小的任务占用原号，既有任务迁到下一号，原号进入历史。
	winner := Task{ID: "other", ProjectID: task.ProjectID, Number: task.Number, Title: "另一个任务",
		Status: TaskTodo, CreatedAt: task.CreatedAt}
	if changed, err := right.SyncUpsertTask(winner); err != nil || changed {
		t.Fatal("未按稳定标识决定编号归属", err)
	}
	// 左端先接收旧任务的改号，再接收原号的占用者。每次从另一端真实导出，不能依赖共享内存中的任务对象。
	for i, id := range []string{task.ID, winner.ID} {
		rec, err := second.ExportEntity(t.Context(), "task", id, syncer.ExportOpts{DeviceID: "remote"})
		if err != nil || rec == nil {
			t.Fatal("缺少改号消息", err)
		}
		var base *wbstore.SyncState
		if id == task.ID {
			base = &pairs[0].base
			rec.BaseHLC = base.BaseHLC
		}
		rec.HLC = fmt.Sprintf("180000000100%d-00001-remote", i)
		rec.DeviceID = "remote"
		result, err := first.ApplyRemote(t.Context(), *rec, base, syncer.ApplyOpts{LocalDeviceID: "local"})
		if err != nil || !result.Applied || result.Deferred || result.NeedsPush || result.Conflict != nil {
			t.Fatal("反序接收未收敛", err)
		}
	}
	// 更早的备份只知道原号。第二次写入必须复用既有新号，且历史号码不应重复出现。
	for range 2 {
		if changed, err := left.SyncUpsertTask(*task); err != nil || !changed {
			t.Fatal("旧编号覆盖了现有编号", err)
		}
	}
	for _, id := range []string{task.ID, winner.ID} {
		a, err := first.ExportEntity(t.Context(), "task", id, syncer.ExportOpts{})
		if err != nil || a == nil {
			t.Fatal("左端没有完整任务", err)
		}
		b, err := second.ExportEntity(t.Context(), "task", id, syncer.ExportOpts{})
		if err != nil || b == nil || a.Hash != b.Hash || !bytes.Equal(a.Payload, b.Payload) {
			t.Fatal("设备间编号或清单不一致", err)
		}
	}
	for _, st := range []*Store{left, right} {
		current, err := st.taskRow(task.ID)
		if err != nil || current.Number != 2 || len(current.details().Checks) != 2 {
			t.Fatal("改号或子项异常", err)
		}
		history := current.details().PreviousNumbers
		if len(history) != 1 || history[0] != 1 {
			t.Fatal("原号历史未保留", history)
		}
		if _, err := st.GetTaskByNumber(task.ProjectID, 1); !errors.Is(err, ErrNotFound) {
			t.Fatal("仍可使用歧义编号", err)
		}
		checkSyncOutboxEmpty(t, st)
	}
}
