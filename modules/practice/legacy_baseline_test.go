// 直接加载冻结的旧版 SQL 与脱敏协议样本，避免用当前代码同时生成期望值与实际值而漏掉兼容性回归。
package practice

import (
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// legacyFixture 接收测试上下文 t 和文件名 name（string），返回合成样本字节。文件缺失时立即终止测试。
func legacyFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", "legacy", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestPracticeLegacyBaseline 接收测试上下文 t，无返回值。旧库变更、未回滚的半次升级或兼容协议漂移时失败。
// 仅在隔离目录内打开新库。故障只注入本次调用的迁移副本，不修改任何已发布的迁移。
func TestPracticeLegacyBaseline(t *testing.T) {
	var sample struct {
		Module, Event string
		Reading       struct {
			Capabilities []string
			Request      markQuery
			Response     markResult
		}
		Version int
		Keys    []string
		SM2     struct {
			Ordered  []string
			Expected ScheduleState
		}
		Cap []struct {
			Requested, Expected string
			Hints               int
			Answer              bool
		} `json:"grade_cap"`
		Unknown struct {
			Kind string `json:"entity_type"`
			ID   string `json:"entity_id"`
		}
	}
	if err := json.Unmarshal(legacyFixture(t, "baseline.json"), &sample); err != nil {
		t.Fatal(err)
	}
	if sample.Module != SyncModPractice || sample.Version != 1 || len(sample.Keys) == 0 {
		t.Fatal("基线模块、版本或稳定键缺失")
	}
	// 本地消息与静态协议样本比对，不能依赖提供模块的类型或测试包。
	if !slices.Equal(sample.Reading.Capabilities, []string{bookMarks.ID, articleMarks.ID, collectMarks.ID}) ||
		sample.Reading.Request != (markQuery{Action: "find", Query: "空结果"}) || sample.Reading.Response.Items == nil || len(sample.Reading.Response.Items) != 0 {
		t.Fatal("阅读标记协议与金样不符")
	}
	events := (&Module{}).SyncRefreshEvents()
	if len(events) != 1 || events[0].Type != sample.Event {
		t.Fatal("刷新事件与旧版不一致", events)
	}
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "legacy.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	// 无独立缓存库时由内核在主库建缓存表。旧数据包含时间相同、插入顺序相反的评分和面试消息。
	migrations := Migrations()
	migrations[0].UpSQL = string(legacyFixture(t, "main.sql"))
	migrations[0].CacheUpSQL = string(legacyFixture(t, "cache.sql"))
	if err = wb.MigrateModule(sample.Module, migrations[:1]); err != nil {
		t.Fatal(err)
	}
	if _, err = wb.DB().Exec(string(legacyFixture(t, "records.sql"))); err != nil {
		t.Fatal(err)
	}
	// 在版本提交之前制造写入中断，禁止推进版本号。下一次启动须能直接执行正式升级，重复执行也不丢记录。
	stop := errors.New("模拟提交前中断")
	// 注入回调接收迁移事务（*sql.Tx），不额外写表，返回固定错误使内核回滚已执行的建表语句。
	migrations[1].UpFunc = func(*sql.Tx) error { return stop }
	if err = wb.MigrateModule(sample.Module, migrations[:2]); !errors.Is(err, stop) {
		t.Fatal("未到达预定中断点", err)
	}
	if version, err := wb.ModuleSchemaVersion(sample.Module); err != nil || version != sample.Version {
		t.Fatal("失败后版本被推进", version, err)
	}
	for range 2 {
		if err = wb.MigrateModule(sample.Module, Migrations()); err != nil {
			t.Fatal(err)
		}
	}
	st := NewStore(wb)
	if d, err := st.GetPracticeDraft("two-sum"); err != nil || d.Code != "旧版未提交草稿" {
		t.Fatal("旧草稿丢失", err)
	}
	messages, err := st.ListInterviewMessages("legacy-interview")
	if err != nil || len(messages) != 2 || messages[0].ID != "m1" || messages[1].ID != "m2" {
		t.Fatal("同秒面试消息错序", err)
	}
	reviews, err := st.ListPracticeCardReviews("legacy-card")
	if err != nil {
		t.Fatal(err)
	}
	var replay []ReviewEvent
	var order []string
	for _, r := range reviews {
		order = append(order, r.ID)
		replay = append(replay, ReviewEvent{ID: r.ID, At: r.ReviewedAt, Grade: r.Grade})
	}
	// 只比对旧协议公开字段，跳过仅用于临时重练的内部标识。浮点减法可能有舍入误差。
	got, want := ReplaySM2(replay), sample.SM2.Expected
	if !slices.Equal(order, sample.SM2.Ordered) || got.LastAt == nil || got.DueAt == nil || want.LastAt == nil || want.DueAt == nil ||
		!got.LastAt.Equal(*want.LastAt) || !got.DueAt.Equal(*want.DueAt) || got.Reps != want.Reps || got.Lapses != want.Lapses ||
		got.Interval != want.Interval || math.Abs(got.Ease-want.Ease) > 1e-9 || got.LastGrade != want.LastGrade || got.TotalCount != want.TotalCount {
		t.Fatal("同秒评分重放与金样不符", order, got)
	}
	for _, c := range sample.Cap {
		if EnforceGradeCap(c.Requested, c.Hints, c.Answer) != c.Expected {
			t.Fatal("辅助上限与金样不符", c)
		}
	}
	ad := NewPracticeAdapter(st)
	ctx, err := ad.PrepareDeviceArchive(t.Context(), syncer.ExportOpts{}, "pre_restore_guard")
	if err != nil {
		t.Fatal(err)
	}
	rows, err := ad.ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, r := range rows {
		if legacySyncEntity(r.EntityType) {
			keys = append(keys, r.EntityType+"/"+r.EntityID)
		}
	}
	slices.Sort(keys)
	slices.Sort(sample.Keys)
	if !slices.Equal(keys, sample.Keys) {
		t.Fatal("旧版可见的同步键变化", keys)
	}
	// 正反两次使用同一凭据，避免把完全无法校验的失效实现误报成成功保护。
	m := Module{Store: st}
	cache := PracticeContentCache{Slug: "baseline", HTML: "示例", SamplesJSON: "[]", MetaJSON: "{}"}
	if err = st.SavePracticeContentCache(cache); err != nil {
		t.Fatal(err)
	}
	proof := m.issueRun(runDigest(cache.Slug, "原解法", nil, false), problemVersion(&cache, cache.MetaJSON), 1, &RunResult{Supported: true, CompileOK: true, TotalCount: 1, PassedCount: 1, PassedAll: true})
	if m.verifiedRun(proof, cache.Slug, "原解法", nil) == nil || m.verifiedRun(proof, cache.Slug, "修改后的解法", nil) != nil {
		t.Fatal("运行结果未绑定实际代码")
	}
	unknown := makeRec(sample.Unknown.Kind, sample.Unknown.ID, struct{}{})
	if _, err = ad.ApplyRemote(t.Context(), unknown, nil, syncer.ApplyOpts{}); err == nil {
		t.Fatal("不能吞掉不认识的消息")
	}
	if r, err := ad.ExportEntity(t.Context(), unknown.EntityType, unknown.EntityID, syncer.ExportOpts{}); err == nil || r != nil {
		t.Fatal("未知类型不能视为已删除")
	}
}
