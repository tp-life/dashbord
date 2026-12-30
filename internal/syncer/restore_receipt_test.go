// 恢复回执测试使用隔离的宿主账本和本地端口替身，无需业务模块、对象存储或网络。
package syncer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"testing"

	"dashbord/internal/store"
	wbstore "github.com/tp-life/workbench/store"
	wb "github.com/tp-life/workbench/syncer"
)

// receiptOwner 只允许读取标识和确认账本。未提供的业务入口在本用例中不应被调用。
type receiptOwner struct {
	recoveryParticipant
	finished bool
}

// Module 无参数，返回测试分区标识，无错误。
func (*receiptOwner) Module() string { return "a" }

// FinishRestoreV1 接收 ctx（请求上下文）与 local（本机恢复标志），记录是否收到远端完成通知，返回请求取消错误。
func (p *receiptOwner) FinishRestoreV1(ctx context.Context, local bool) error {
	p.finished = !local
	return ctx.Err()
}

// TestRestoreLedgerReceipt 用 t（*testing.T）管理独立账本，无返回值。缺失设备、旧出站、异常日志被放行或新编辑被误删时失败。
func TestRestoreLedgerReceipt(t *testing.T) {
	st, dir := openSyncTestStore(t)
	e := New(st, dir)
	be := wb.NewMemoryBackend()
	e.UseDatasetBackend(be)
	p := &receiptOwner{}
	e.Register(p)
	if err := st.SyncTables.RecordSyncChange("a", "task", "old", true); err != nil {
		t.Fatal(err)
	}
	q, err := st.RestoreQueueFor(t.Context(), "a")
	if err != nil || q.Count != 1 {
		t.Fatal("缺少旧队列", err)
	}
	g := &restoreGuard{key: "backup", device: "self", checkpoint: "guard", targets: []wb.Adapter{p}, heads: map[string]map[string]int64{}, outbox: map[string]restoreQueue{"a": q}}
	ctx := context.WithValue(t.Context(), restoreIntent{}, g)
	const prefix = "sync/a/logs/"
	// put 接收文件名（string），在隔离内存后端追加一条日志，无返回值，写入错误使测试失败。
	put := func(name string) {
		t.Helper()
		if err := be.Put(ctx, prefix+name, []byte("log"), "application/octet-stream"); err != nil {
			t.Fatal(err)
		}
	}
	// 模拟本机已上传的日志全被压缩。恢复清单中缺少自身文件时，下一次发送仍要从 18 开始。
	if err := st.UpsertSyncCursor(wbstore.SyncCursor{Module: "a", RemoteDeviceID: "self", LastSeq: 17}); err != nil {
		t.Fatal(err)
	}
	put("peer/9.enc")
	put("peer/4.enc")
	if err := e.prepareRestoreLogs(ctx, g); err != nil {
		t.Fatal(err)
	}
	if g.heads["a"]["self"] != 17 {
		t.Fatal("已压缩的本机发送序号被重置")
	}
	put("peer/10.enc")
	if rows, err := e.BackendOverride.List(ctx, prefix); err != nil || len(rows) != 2 {
		t.Fatal("迟到日志混入恢复游标", err)
	}
	if rows, err := e.BackendOverride.List(t.Context(), prefix); err != nil || len(rows) != 3 {
		t.Fatal("普通同步复用了恢复清单", err)
	}
	// check 接收 want（是否允许解除暂停），无返回值。每次独立核对错误和所有者回调，避免只拦截了响应。
	check := func(want bool) {
		t.Helper()
		p.finished = false
		if err := e.finishRemote(ctx, "a"); (err == nil) != want || p.finished != want {
			t.Fatal("回执与放行结果不符", want, err)
		}
	}
	// 隔离库无并发，单条删除不需额外事务。保留旧出站，模拟内核逐表清理的一次失败。
	if _, err := st.DB().Exec("DELETE FROM sync_state WHERE module=?", "a"); err != nil {
		t.Fatal(err)
	}
	for _, c := range []wbstore.SyncCursor{{Module: "a", RemoteDeviceID: "self", LastSeq: 17, LastSnapshot: g.key}, {Module: "a", RemoteDeviceID: "peer", LastSeq: 9, LastSnapshot: g.key}} {
		if err := st.UpsertSyncCursor(c); err != nil {
			t.Fatal(err)
		}
		check(false)
	}
	if err := st.ClearSyncOutboxUpTo("a", q.Last); err != nil {
		t.Fatal(err)
	}
	if err := st.SyncTables.RecordSyncChange("a", "task", "new", false); err != nil {
		t.Fatal(err)
	}
	check(true)
	if rows, err := st.ListSyncOutbox("a"); err != nil || len(rows) != 1 || rows[0].EntityID != "new" {
		t.Fatal("新编辑未保留", err)
	}
	g.rememberHeads(prefix, []wb.ObjectInfo{{Key: prefix + "peer/invalid.enc"}})
	check(false)
}

// TestAtomicRestoreLedger 接收 t（*testing.T）管理独立宿主数据库，无返回值。
// 在每一步分别注入异常或静默跳过，任一失败保留部分新账本、丢失已有出站或影响其他模块时失败。
func TestAtomicRestoreLedger(t *testing.T) {
	st, _ := openSyncTestStore(t)
	ctx := t.Context()
	for _, id := range []string{"a", "b"} {
		if err := st.SyncTables.RecordSyncChange(id, "item", "old", true); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertSyncCursor(wbstore.SyncCursor{Module: id, RemoteDeviceID: "prior", LastSeq: 7, LastSnapshot: "previous"}); err != nil {
			t.Fatal(err)
		}
	}
	before, err := st.RestoreQueueFor(ctx, "a")
	if err != nil || before.Count != 1 {
		t.Fatal("缺少测试出站", err)
	}
	heads := map[string]int64{"self": 0, "peer": 9}
	// intact 以 id（模块标识）和 count（应保留的出站行数）读取提交后的三张表。无返回值，部分变化时中止。
	intact := func(id string, count int) {
		t.Helper()
		out, err := st.ListSyncOutbox(id)
		if err != nil || len(out) != count || out[0].EntityID != "old" || !out[0].Deleted {
			t.Fatal("旧出站丢失", id, err)
		}
		state, err := st.GetSyncState(id, "item", "old")
		if err != nil || state == nil || !state.LocalDirty || !state.Deleted || state.LocalHLC != out[0].HLC {
			t.Fatal("旧基线内容变化", id, err)
		}
		cursors, err := st.ListSyncCursors(id)
		if err != nil || len(cursors) != 1 || cursors[0].RemoteDeviceID != "prior" || cursors[0].LastSeq != 7 || cursors[0].LastSnapshot != "previous" {
			t.Fatal("旧游标丢失或混入新设备", id, err)
		}
	}
	cfg, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	origin := store.RestoreOriginFor(cfg, false)
	// 业务提交后、清理旧出站前切换存储桶。即使设备、队列和日志位置完全相同，事务也必须拒绝旧来源。
	moved := cfg
	moved.Bucket += "other"
	if _, err := st.SaveSyncSettings(moved); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceRestoreLedger(ctx, "a", "restore", heads, before, origin); !errors.Is(err, store.ErrRestoreLedgerRolledBack) {
		t.Fatal("切换存储桶后仍提交了旧账本", err)
	}
	intact("a", 1)
	if _, err := st.SaveSyncSettings(cfg); err != nil {
		t.Fatal(err)
	}
	// 模拟另一进程在核对后推进了游标，但没有留下新的出站行。拒绝倒退时三张表必须一起保留。
	if err := st.ReplaceRestoreLedger(ctx, "a", "restore", map[string]int64{"prior": 6}, before, origin); !errors.Is(err, store.ErrRestoreLedgerRolledBack) {
		t.Fatal("接受了已落后的游标", err)
	}
	intact("a", 1)
	// 每次只创建一个临时库内的故障触发器，DDL 不与被测事务共用提交边界，避免回滚同时移除故障条件。
	for _, stmt := range []string{
		"BEFORE DELETE ON sync_state BEGIN SELECT RAISE(ABORT,'state'); END",
		"BEFORE DELETE ON sync_cursors BEGIN SELECT RAISE(ABORT,'cursor'); END",
		"BEFORE DELETE ON sync_outbox BEGIN SELECT RAISE(IGNORE); END",
		"BEFORE INSERT ON sync_cursors WHEN NEW.remote_device_id='peer' BEGIN SELECT RAISE(IGNORE); END",
		"AFTER INSERT ON sync_cursors BEGIN UPDATE sync_cursors SET last_seq=99 WHERE module='a'; END",
	} {
		if _, err := st.DB().Exec("CREATE TRIGGER fail_ledger " + stmt); err != nil {
			t.Fatal(err)
		}
		if err := st.ReplaceRestoreLedger(ctx, "a", "restore", heads, before, origin); !errors.Is(err, store.ErrRestoreLedgerRolledBack) {
			t.Fatal("未能证明整笔事务已回滚", stmt, err)
		}
		if _, err := st.DB().Exec("DROP TRIGGER fail_ledger"); err != nil {
			t.Fatal(err)
		}
		intact("a", 1)
		intact("b", 1)
	}
	// 预览后出现新编辑，旧确认不能用于清理新的出站。刷新边界后才能重试。
	if err := st.SyncTables.RecordSyncChange("a", "item", "fresh", false); err != nil {
		t.Fatal(err)
	}
	if err := st.ReplaceRestoreLedger(ctx, "a", "restore", heads, before, origin); !errors.Is(err, store.ErrRestoreLedgerRolledBack) {
		t.Fatal("旧确认覆盖了本机编辑", err)
	}
	intact("a", 2)
	fresh, err := st.RestoreQueueFor(ctx, "a")
	if err != nil || fresh.Last <= before.Last {
		t.Fatal("未读到新编辑", err)
	}
	if err := st.ReplaceRestoreLedger(ctx, "a", "restore", heads, fresh, origin); err != nil {
		t.Fatal(err)
	}
	if states, err := st.ListSyncStates("a"); err != nil || len(states) != 0 {
		t.Fatal("旧基线未全部清理", err)
	}
	if out, err := st.ListSyncOutbox("a"); err != nil || len(out) != 0 {
		t.Fatal("旧出站未全部清理", err)
	}
	if rows, err := st.ListSyncCursors("a"); err != nil || len(rows) != len(heads) {
		t.Fatal("恢复缺少游标", err)
	}
	for id, seq := range heads {
		cursor, err := st.GetSyncCursor("a", id)
		if err != nil || cursor.LastSeq != seq || cursor.LastSnapshot != "restore" {
			t.Fatal("游标与确认清单不符", id, err)
		}
	}
	intact("b", 1)
}

// TestMixedRestoreFailureReport 使用 t（*testing.T）核对混合模块中断报告，无返回值。
// 内部诊断丢失、摘要泄露、已完成与待核对项混淆或未执行的模块被误报成功时失败。
func TestMixedRestoreFailureReport(t *testing.T) {
	st, dir := openSyncTestStore(t)
	e := New(st, dir)
	g := &restoreGuard{}
	for _, id := range []string{"first", "warning", "failed", "last"} {
		g.targets = append(g.targets, &memAdapter{mod: id})
	}
	results := map[string]wb.RestoreResult{
		"first":   {Restored: 1},
		"warning": {Restored: 2, Warnings: []string{"private-warning"}},
	}
	cause := errors.New("private-message")
	for _, stage := range []restoreStage{restoreModuleWrite, restoreLedgerWrite} {
		err := e.remoteFailure(g, results, 2, stage, cause)
		w := httptest.NewRecorder()
		if !errors.Is(err, cause) || !writeRemoteFailure(w, err) || w.Code != 400 || bytes.Contains(w.Body.Bytes(), []byte("private-")) {
			t.Fatal("内部诊断丢失或响应未脱敏")
		}
		var report remoteRestoreFailure
		if json.Unmarshal(w.Body.Bytes(), &report) != nil || report.Code != "restore_incomplete" || report.Stage != stage ||
			len(report.Completed) != 1 || report.Completed[0] != "first" ||
			len(report.Warnings) != 1 || report.Warnings[0] != "warning" ||
			report.Failed != "failed" || len(report.Remaining) != 1 || report.Remaining[0] != "last" {
			t.Fatal("混合恢复报告范围错误")
		}
	}
	// 当前模块尚未收到写入请求，必须和后续模块一起列入未执行范围。
	var stopped *remoteRestoreFailure
	if !errors.As(e.remoteFailure(g, results, 2, restoreBeforeWrite, errReviewChanged), &stopped) ||
		stopped.Failed != "" || len(stopped.Remaining) != 2 || stopped.Remaining[0] != "failed" {
		t.Fatal("预检中断被误报为已开始写入")
	}
}
