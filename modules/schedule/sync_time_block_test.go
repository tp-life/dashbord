// 时间块的旧格式写回、用户选择与快照恢复各有不同语义，使用独立日程库核对合入边界。
package schedule

import (
	"testing"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// TestTimeBlockConfirmationMerge 接收 t（*testing.T，独立日程库），无返回值。
// 核对升级后本机离线改动胜出时的字段补全、冲突选择的出站次数和历史恢复，任一结果不符即失败。
func TestTimeBlockConfirmationMerge(t *testing.T) {
	ctx := t.Context()
	wb, st := openTestScheduleStore(t)
	ad := NewSyncAdapter(st)
	version := time.Date(2026, 12, 8, 8, 0, 0, 999999999, time.UTC)
	start := version.Truncate(time.Hour).Add(time.Hour)
	local := TimeBlock{
		ID: "block", ExternalSource: "fixture", ExternalRef: "task", Title: "本机离线调整",
		CreatedAt: version, UpdatedAt: start, PlanDate: "2026-12-08", StartAt: start, EndAt: start.Add(time.Hour), Busy: true,
	}
	// 用静默写入模拟升级前已保存的本机块。基线单独构造，避免依赖宿主当前时间和设备编号。
	if err := st.SyncUpsertTimeBlock(local); err != nil {
		t.Fatal(err)
	}
	legacy := toTimeBlockPayload(local)
	legacy.Title = "调整前"
	oldRaw, oldHash := marshalAndHash(legacy)
	full := legacy
	full.ExternalVersion, full.ExternalBatchSize = &version, 3
	fullRaw, fullHash := marshalAndHash(full)
	base := &wbstore.SyncState{
		BaseHash: oldHash, BaseHLC: "1800000000000-000000-a",
		LocalDirty: true, LocalHLC: "1800000000002-000000-a",
	}
	record := syncer.ChangeRecord{
		EntityType: "time_block", EntityID: local.ID, Hash: fullHash, Payload: fullRaw,
		BaseHLC: base.BaseHLC, HLC: "1800000000001-000000-b",
	}
	result, err := ad.ApplyRemote(ctx, record, base, syncer.ApplyOpts{})
	if err != nil || !result.Applied || !result.NeedsPush || !result.NotifyChange || result.NewHash != fullHash ||
		result.Conflict == nil || result.Conflict.Winner != "local" {
		t.Fatal("本机离线编辑没有以远端摘要为基线继续推送", result, err)
	}
	got, err := st.GetTimeBlock(local.ID)
	if err != nil || got.Title != local.Title || !got.UpdatedAt.Equal(local.UpdatedAt) ||
		!sameTime(got.ExternalVersion, &version) || got.ExternalBatchSize != 3 {
		t.Fatal("本机编辑丢失或未补回确认信息", err)
	}
	if out, err := wb.ListSyncOutbox(SyncModSchedule); err != nil || len(out) != 0 {
		t.Fatal("远端合入重复登记了用户出站", err)
	}

	// 用户主动选中旧格式内容时保留确认信息，但按块标识登记一次本地操作。
	if err := ad.ApplyConflictPayload(ctx, "time_block", local.ID, oldRaw, false, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	got, err = st.GetTimeBlock(local.ID)
	if err != nil || got.Title != legacy.Title || !sameTime(got.ExternalVersion, &version) || got.ExternalBatchSize != 3 {
		t.Fatal("选择旧端标题清除了确认信息", err)
	}
	if out, err := wb.ListSyncOutbox(SyncModSchedule); err != nil || len(out) != 1 || out[0].EntityID != local.ID || out[0].Deleted {
		t.Fatal("冲突选择未按原块登记唯一出站", err)
	}

	// 同标识的旧快照必须精确回到当时内容，即便创建时间不同，也不能混入当前确认信息。
	legacy.CreatedAt = legacy.CreatedAt.Add(-time.Hour)
	record.Payload, record.Hash = marshalAndHash(legacy)
	if _, err := ad.RestoreSnapshot(ctx, []syncer.ChangeRecord{record}, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	restored, err := ad.ExportEntity(ctx, "time_block", local.ID, syncer.ExportOpts{})
	if err != nil || restored == nil || restored.Hash != record.Hash {
		t.Fatal("恢复旧快照后仍混有当前版本的字段或创建时间", err)
	}
}

// TestTimeBlockConfirmationReplay 接收 t（*testing.T，独立日程库），无返回值。
// 模拟空设备一次收到多代日志。核对完整补发、旧端连续编辑及删除，离线编辑仍要保留较新时钟。
func TestTimeBlockConfirmationReplay(t *testing.T) {
	_, st := openTestScheduleStore(t)
	ad := NewSyncAdapter(st)
	version := time.Date(2026, 12, 8, 8, 0, 0, 987654321, time.UTC)
	start := version.Truncate(time.Hour).Add(time.Hour)
	block := TimeBlock{
		ID: "replay", Title: "待确认", PlanDate: "2026-12-08", Busy: true,
		StartAt: start, EndAt: start.Add(time.Hour), CreatedAt: version, UpdatedAt: start,
		ExternalSource: "fixture", ExternalRef: "work", ExternalVersion: &version, ExternalBatchSize: 2,
	}
	if err := st.SyncUpsertTimeBlock(block); err != nil {
		t.Fatal(err)
	}
	full := toTimeBlockPayload(block)
	raw, hash := marshalAndHash(full)
	rec := syncer.ChangeRecord{
		EntityType: "time_block", EntityID: block.ID, Payload: raw, Hash: hash,
		BaseHLC: "1800000000001-000000-b", HLC: "1800000000002-000000-a",
	}
	legacy := full
	legacy.ExternalBatchSize = 0
	_, v5 := marshalAndHash(legacy)
	legacy.ExternalVersion = nil
	_, v4 := marshalAndHash(legacy)
	legacy.Locked = true
	lockedRaw, edited := marshalAndHash(legacy)
	const temporary = "1800000000099-000000-c"
	for _, sample := range []struct{ name, digest, parent, want string }{
		{"旧端无版本", v4, rec.BaseHLC, rec.HLC},
		{"旧端只缺段数", v5, rec.BaseHLC, rec.HLC},
		{"本机另改锁定状态", edited, rec.BaseHLC, temporary},
		{"其他分支内容相同", v4, "1800000000000-000000-a", temporary},
		{"日志早于基线", v5, "1800000000003-000000-b", temporary},
	} {
		base := &wbstore.SyncState{BaseHash: sample.digest, BaseHLC: sample.parent, LocalDirty: true, LocalHLC: temporary}
		result, err := ad.ApplyRemote(t.Context(), rec, base, syncer.ApplyOpts{})
		if err != nil || !result.Applied || result.NewHLC != sample.want || result.NewHash != hash ||
			result.NotifyChange || result.NeedsPush || result.Conflict != nil || !base.LocalDirty || base.LocalHLC != temporary {
			t.Fatal(sample.name, result, err)
		}
	}

	// 补发前原设备又锁定了同一块。合入后应以这次锁定为基线，仍保留待补发的确认字段。
	base := &wbstore.SyncState{BaseHash: v4, BaseHLC: rec.BaseHLC, LocalDirty: true, LocalHLC: temporary}
	rec.DeviceID, rec.HLC, rec.Payload, rec.Hash = "b", "1800000000002-000000-b", lockedRaw, edited
	result, err := ad.ApplyRemote(t.Context(), rec, base, syncer.ApplyOpts{})
	if err != nil || !result.Applied || !result.NeedsPush || !result.NotifyChange || result.Conflict != nil || result.NewHash != edited {
		t.Fatal("旧端连续锁定被当成离线竞争", result, err)
	}
	got, err := st.GetTimeBlock(block.ID)
	if err != nil || !got.Locked || !sameTime(got.ExternalVersion, &version) || got.ExternalBatchSize != 2 {
		t.Fatal("连续编辑未保留锁定或确认字段", err)
	}

	// 删除必须直接承接同一设备的上一条日志。另一台设备的墓碑以及本机真实改锁后的
	// 墓碑均按编辑优先保留冲突。最后再送入合法墓碑，确认没有补发或复活时间块。
	rec.BaseHLC, rec.Hash, rec.Payload, rec.Deleted = rec.HLC, "deleted", nil, true
	base.BaseHLC = rec.BaseHLC
	for _, sample := range []struct{ name, device, digest string }{
		{"异端移除", "a", edited},
		{"本机已另改锁定状态", "b", v4},
	} {
		rec.DeviceID, rec.HLC = sample.device, "1800000000003-000000-"+sample.device
		base.BaseHash = sample.digest
		result, err = ad.ApplyRemote(t.Context(), rec, base, syncer.ApplyOpts{})
		if err != nil || result.Applied || !result.NeedsPush || result.Conflict == nil || result.Conflict.Kind != "delete_vs_edit" {
			t.Fatal(sample.name, result, err)
		}
	}
	base.BaseHash = edited
	rec.DeviceID, rec.HLC = "b", "1800000000003-000000-b"
	result, err = ad.ApplyRemote(t.Context(), rec, base, syncer.ApplyOpts{})
	if err != nil || !result.Applied || result.NeedsPush || !result.NotifyChange || result.Conflict != nil || result.NewHash != "deleted" {
		t.Fatal("旧端按顺序移除时间块产生了冲突或回传", result, err)
	}
	if _, err := st.GetTimeBlock(block.ID); err != ErrNotFound {
		t.Fatal("旧端已移除的时间块仍然存在", err)
	}
}

// TestTimeBlockConfirmationIdentity 接收 t（*testing.T），无返回值。核对弱引用、创建时间、版本和总数，
// 不允许把重用标识或来自另一批次的字段拼入当前安排。旧库只认识版本时允许补回一致来源的数量。
func TestTimeBlockConfirmationIdentity(t *testing.T) {
	version := time.Date(2026, 12, 8, 8, 0, 0, 125, time.UTC)
	other := version.Add(time.Nanosecond)
	full := TimeBlock{ID: "same", ExternalSource: "fixture", ExternalRef: "task", ExternalVersion: &version, ExternalBatchSize: 2, CreatedAt: version}
	old := full
	old.CreatedAt, old.ExternalBatchSize = version.Truncate(time.Second), 0
	if !old.retainConfirmation(full) || old.ExternalBatchSize != 2 {
		t.Fatal("旧格式的整秒创建时间应能识别同一确认")
	}
	old.ExternalVersion, old.ExternalBatchSize = nil, 0
	for _, key := range []string{"id", "source", "ref", "created", "version", "size"} {
		candidate := old
		switch key {
		case "id":
			candidate.ID = "another"
		case "source":
			candidate.ExternalSource = "another"
		case "ref":
			candidate.ExternalRef = "another"
		case "created":
			candidate.CreatedAt = version.Add(time.Second)
		case "version":
			candidate.ExternalVersion = &other
		case "size":
			candidate.ExternalBatchSize = 3
		}
		before := candidate
		if candidate.retainConfirmation(full) || candidate != before {
			t.Fatal("不同确认之间错误地借用了字段", key)
		}
	}
}
