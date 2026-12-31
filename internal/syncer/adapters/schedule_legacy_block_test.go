// 日程旧端仅保留旧格式可表示的字段。双设备共用内存后端，实际走同步引擎的拉取、基线更新和上传。
package adapters_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	"dashbord/internal/store"
	modschedule "dashbord/modules/schedule"
)

// legacyBlockAdapter 模拟只认识外部任务引用的旧日程设备，其他实体和同步行为由原适配器处理。
type legacyBlockAdapter struct {
	*modschedule.SyncAdapter
}

// ApplyRemote 接收 ctx（context.Context，轮次）、rec（syncer.ChangeRecord，远端消息）、
// base（*wbstore.SyncState，旧基线）与 opts（syncer.ApplyOpts，合入选项）。返回合入结果或转换、存储错误。
func (a legacyBlockAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType == "time_block" && !rec.Deleted {
		// 旧端解码时丢弃未知字段，账本却仍然记住完整输入的摘要。保留原哈希才能观察后续旧格式写回。
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(rec.Payload, &fields); err != nil {
			return syncer.ApplyResult{}, err
		}
		delete(fields, "external_version")
		delete(fields, "external_batch_size")
		raw, err := json.Marshal(fields)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		rec.Payload = raw
	}
	return a.SyncAdapter.ApplyRemote(ctx, rec, base, opts)
}

// TestScheduleLegacyBlockRoundTrip 接收 t（*testing.T，两个独立工作台），无返回值。
// 旧端必须能改标题，新端须保留确认信息。仅格式不同的回传不改变编辑时间，收敛后不能重复上传。
func TestScheduleLegacyBlockRoundTrip(t *testing.T) {
	backend := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModSchedule: true}
	current := newTestDevice(t, backend, "新端", mods)
	legacy := newTestDevice(t, backend, "旧端", mods)
	legacy.eng.Register(legacyBlockAdapter{newTestScheduleAdapter(t, legacy.st)})

	version := time.Date(2026, 12, 8, 8, 0, 0, 123456789, time.UTC)
	start := version.Truncate(time.Second).Add(time.Hour)
	block, err := current.st.ScheduleStore().CreateTimeBlock(modschedule.TimeBlock{
		ExternalSource: "fixture", ExternalRef: "work", ExternalVersion: &version, ExternalBatchSize: 2,
		Title: "原安排", PlanDate: "2026-12-08", StartAt: start, EndAt: start.Add(time.Hour), Busy: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	runSync(t, current, legacy, current)
	before, err := current.st.ScheduleStore().GetTimeBlock(block.ID)
	if err != nil || !before.UpdatedAt.Equal(block.UpdatedAt) || before.ExternalBatchSize != 2 ||
		before.ExternalVersion == nil || !before.ExternalVersion.Equal(version) {
		t.Fatal("旧格式原样回传改变了原块", err)
	}
	old, err := legacy.st.ScheduleStore().GetTimeBlock(block.ID)
	if err != nil || old.ExternalBatchSize != 0 || old.ExternalVersion != nil {
		t.Fatal("样本没有经过旧格式", err)
	}
	old.Title = "旧端改过标题"
	if _, err := legacy.st.ScheduleStore().UpdateTimeBlock(old.ID, *old); err != nil {
		t.Fatal(err)
	}
	// 旧端的真实修改需要传播。新端补发一次完整块，随后旧格式回传只能推进基线。
	runSync(t, legacy, current, legacy, current)
	edited, err := current.st.ScheduleStore().GetTimeBlock(block.ID)
	if err != nil || edited.Title != old.Title || edited.ExternalBatchSize != 2 ||
		edited.ExternalVersion == nil || !edited.ExternalVersion.Equal(version) {
		t.Fatal("旧端编辑丢失或覆盖确认信息", err)
	}
	backend.ResetStats()
	runSync(t, legacy, current, legacy, current)
	if backend.UploadedBytes != 0 {
		t.Fatal("新旧端因缺省字段反复上传", backend.UploadedBytes)
	}
}
