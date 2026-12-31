// 日程拥有外部任务的执行时间块。预览、原子确认和提前释放仅传递认证来源自己的引用与时间，绝不读取来源业务表。
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/schedule/domain"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// 第二版扩展多块安排，保留第一版单块协议。只读授权不允许确认或释放时间块。
const (
	previewBatch = "schedule.preview_ref.v2"
	planBatch    = "schedule.plan_ref.v2"
	pendingRefs  = "schedule.pending_refs.v1"
	releaseRefs  = "schedule.release_refs.v1"
)

// batchRequest 不接受调用者自报来源。DueDay 表示规划时区中的截止日期，Due 表示精确时刻。
type batchRequest struct {
	Ref       string            `json:"ref"`
	Title     string            `json:"title"`
	Minutes   int               `json:"minutes"`
	Earliest  time.Time         `json:"earliest"`
	Due       time.Time         `json:"due"`
	DueDay    string            `json:"due_day"`
	Auto      bool              `json:"auto"`
	Operation string            `json:"operation"`
	Selected  []domain.Interval `json:"selected"`

	// 可选的来源版本只记录在新块上。旧调用方未提供时不猜测，重复确认也不能刷新原块的版本。
	SourceVersion *time.Time `json:"source_version,omitempty"`
}

// refSlot 是对来源可见的已占用时间，不含日历中其他事件标题或正文。
type refSlot struct {
	ID    string    `json:"id"`
	Start time.Time `json:"start"`
	End   time.Time `json:"end"`
}

// batchReply 将已存在安排与待确认建议分开，重复预览不把未提交建议算入执行历史。
type batchReply struct {
	domain.ReferenceDay
	Ref       string    `json:"ref"`
	Date      string    `json:"date"`
	Zone      string    `json:"zone"`
	Operation string    `json:"operation"`
	Existing  []refSlot `json:"existing"`
	Saved     bool      `json:"saved"`
}

// authorizeBlocks 接收 caller（总线认证身份），返回授权或能力缺失错误。仅允许宿主内置模块使用此协议。
func (m *Module) authorizeBlocks(caller broker.Caller) error {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID == "" {
		return broker.ErrCapabilityDenied
	}
	if m.st == nil || m.st.wb == nil {
		return broker.ErrCapabilityUnavailable
	}
	return nil
}

// previewBatchRefs 接收 ctx（请求上下文）、caller（认证身份）、raw（任务约束），返回当日只读建议或校验、读取错误。
func (m *Module) previewBatchRefs(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	return m.arrangeBatch(ctx, caller, raw, false)
}

// confirmBatchRefs 接收 ctx（请求上下文）、caller（认证身份）、raw（用户选择），返回实际时间块或整批冲突错误。
func (m *Module) confirmBatchRefs(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	return m.arrangeBatch(ctx, caller, raw, true)
}

// arrangeBatch 接收 ctx（上下文）、caller（来源）、raw（版本化输入）及 write（写授权），返回规划结果或授权、容量、并发错误。
// 先读取规划时区和偏好，避免占用单连接事务时重入设置仓储。所有真实占用、同源去重与写入共享同一个数据库快照。
func (m *Module) arrangeBatch(ctx context.Context, caller broker.Caller, raw json.RawMessage, write bool) (batchReply, error) {
	var req batchRequest
	out := batchReply{Existing: []refSlot{}}
	if err := m.authorizeBlocks(caller); err != nil {
		return out, err
	}
	if json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.Ref) == "" || len(req.Ref) > 256 || req.Minutes < 0 || req.Minutes > 1000000 || len(req.Selected) > 1440 {
		return out, errors.New("任务引用或估算分钟无效")
	}
	if write && (strings.TrimSpace(req.Title) == "" || len(req.Title) > 4096 || len(req.Operation) != 36 || len(req.Selected) == 0) {
		return out, errors.New("缺少本次预览或确认时段")
	}
	if req.SourceVersion != nil && req.SourceVersion.IsZero() {
		return out, errors.New("来源版本无效")
	}
	loc := m.effectivePlanningLocation()
	out.Ref, out.Date, out.Zone = req.Ref, m.now().In(loc).Format(time.DateOnly), loc.String()
	start, end, windows, policy, err := m.dayWindowPolicy(out.Date)
	if err != nil {
		return out, err
	}
	// 未估时任务只借用本次日程默认值，不能把它写回项目字段。
	if req.Minutes == 0 {
		req.Minutes = policy.DefaultEstMin
		if req.Minutes <= 0 {
			req.Minutes = 30
		}
	}
	if req.DueDay != "" {
		date, err := time.ParseInLocation(time.DateOnly, req.DueDay, loc)
		if err != nil || !req.Due.IsZero() {
			return out, errors.New("请核对截止日期")
		}
		req.Due = date.AddDate(0, 0, 1)
	}
	tx, err := m.st.db().BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	// 操作号由规划日与该引用的全部历史标识决定，跨日移动也不能让旧操作号复用。已释放及已删除的身份也保留在代次内，重开不得复用历史块。
	rows, err := tx.QueryContext(ctx, "SELECT "+timeBlockCols+" FROM schedule_time_blocks WHERE external_source=? AND external_ref=? ORDER BY id", caller.ID, req.Ref)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	var generation []string
	seen := map[string]TimeBlock{}
	booked := 0
	for rows.Next() {
		b, err := scanTimeBlock(rows)
		if err != nil {
			return out, err
		}
		generation = append(generation, b.ID)
		if b.PlanDate != out.Date || b.DeletedAt != nil || b.Status == "released" {
			continue
		}
		seen[b.ID] = b
		booked += int(b.EndAt.Sub(b.StartAt) / time.Minute)
		out.Existing = append(out.Existing, refSlot{b.ID, b.StartAt, b.EndAt})
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	digest, err := syncer.CanonicalHash([]any{caller.ID, req.Ref, out.Date, generation})
	if err != nil {
		return out, err
	}
	out.Operation = syncUUID5("schedule", "ref_batch", digest)
	// blockID 接收 i（按开始时间排序后的整数序号），返回确定性块标识，无错误。不同设备对同一批次不会重复添加占用。
	blockID := func(i int) string {
		return syncUUID5("schedule", "ref_block", caller.ID, req.Ref, req.Operation, strconv.Itoa(i))
	}
	if write {
		// 统一确认和重试的序号。接收两个时段并返回开始时间比较值，不修改时刻或抛出错误。
		slices.SortFunc(req.Selected, func(a, b domain.Interval) int { return a.Start.Compare(b.Start) })
	}
	if write && req.Operation != out.Operation {
		// 响应丢失时，仅原操作对应的全部时段还存在且完全相同时补发回执。摘要变化不可覆盖用户后续移动。
		for i, slot := range req.Selected {
			b, ok := seen[blockID(i)]
			if !ok || !b.StartAt.Equal(slot.Start) || !b.EndAt.Equal(slot.End) {
				return out, errors.New("当日安排已变化，请重新预览")
			}
			// 删除末块后，其标识可能已从本机和同步快照中消失。剩余原块上的数量仍能识别不完整的重试。
			if b.ExternalBatchSize != 0 && b.ExternalBatchSize != len(req.Selected) {
				return out, errors.New("原安排的时间块数量已变化")
			}
			// 同一任务重开后可能选择相同时段。即使操作号和时段相同，旧块也不能替新版本确认。
			// 缺少任一版本时沿用旧协议的标识与时段核对，避免升级中途丢失原批次的回执。
			if req.SourceVersion != nil && b.ExternalVersion != nil && !sameTime(req.SourceVersion, b.ExternalVersion) {
				return out, errors.New("安排对应的任务版本已变化，请重新预览")
			}
		}
		// 兼容未记录原数量的历史批次。标识按主键升序读取，包含已释放、软删除或移到其他日期的尾块。
		// 原批次按连续序号生成，若下一序号仍有记录，当前请求就只重发了前缀，不能补发整批成功回执。
		if _, more := slices.BinarySearch(generation, blockID(len(req.Selected))); more {
			return out, errors.New("原安排的时间块数量已变化")
		}
		out.Saved = true
		out.Remaining = max(0, req.Minutes-booked)
		return out, nil
	}
	fixed, err := listLiveEvents(tx)
	if err != nil {
		return out, err
	}
	blocks, err := liveBlocksBetween(tx, start, end)
	if err != nil {
		return out, err
	}
	occupied := make([]domain.ExistingBlock, 0, len(blocks))
	for _, b := range blocks {
		occupied = append(occupied, domain.ExistingBlock{ID: b.ID, Start: b.StartAt, End: b.EndAt})
	}
	now := m.now()
	if !now.Before(end) || now.Before(start) {
		return out, errors.New("规划日已切换，请重新打开")
	}
	out.ReferenceDay = domain.PlanReference(start, end, now, req.Earliest, req.Due, windows, eventBusyIntervals(fixed, start, end), occupied, policy, req.Minutes-booked, req.Auto)
	if !write {
		return out, nil
	}
	selected, err := out.Confirm(req.Selected)
	if err != nil {
		return out, err
	}
	mode := "manual"
	if req.Auto {
		mode = "suggested"
	}
	var ids []string
	for i, slot := range selected {
		b := TimeBlock{
			ID: blockID(i), PlanDate: out.Date, Title: req.Title,
			ExternalSource: caller.ID, ExternalRef: req.Ref, ExternalVersion: req.SourceVersion, ExternalBatchSize: len(selected),
			StartAt: slot.Start, EndAt: slot.End, Status: "planned", ManagedMode: mode,
			Locked: true, Busy: true, CreatedAt: now.UTC(), UpdatedAt: now.UTC(),
		}
		if err = validateTimeBlock(&b); err != nil {
			return out, err
		}
		// 移到其他日期的旧块依然占用原身份，不得借更新语句把它覆盖回今天。
		var used bool
		if err = tx.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM schedule_time_blocks WHERE id=?)", b.ID).Scan(&used); err != nil {
			return out, err
		}
		if used {
			return out, errors.New("原时间块已移动，请核对日程")
		}
		if err = syncUpsertTimeBlockExec(tx, b); err != nil {
			return out, err
		}
		ids = append(ids, b.ID)
		out.Existing = append(out.Existing, refSlot{b.ID, b.StartAt, b.EndAt})
		out.Remaining -= slot.Minutes()
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	// 先提交再按日程原有身份登记，避免持业务连接时访问宿主账本。远端恢复和重复回执不进入此路径。
	for _, id := range ids {
		m.st.recordSync(SyncModSchedule, "time_block", id, false)
	}
	m.changed("确认今日执行时间块")
	out.Saved = true
	out.Suggested = nil
	return out, nil
}

// updateReferenceBlock 接收 ctx（请求上下文）、old（读到的时间块）与 in（手动调整），返回新块或锁定、冲突、事务错误。
// 日程只调整尚未开始的占用，不改变来源、原始时长或执行历史。解锁与移动分两次确认，不能用一次更新绕开锁定。
func (m *Module) updateReferenceBlock(ctx context.Context, old, in TimeBlock) (TimeBlock, error) {
	moved := !old.StartAt.Equal(in.StartAt) || !old.EndAt.Equal(in.EndAt)
	if old.DeletedAt != nil || old.Status != "planned" || !old.UpdatedAt.Equal(in.UpdatedAt) || in.DeletedAt != nil || in.TodoID != "" || in.SubtaskID != "" || !in.Busy {
		return old, errors.New("关联时间块已变化或不可编辑")
	}
	if in.Status != "planned" && in.Status != "completed" && in.Status != "released" {
		return old, errors.New("无效的执行状态")
	}
	if moved && (old.Locked || in.Status != "planned" || old.EndAt.Sub(old.StartAt) != in.EndAt.Sub(in.StartAt)) {
		return old, errors.New("请先解锁，并保持原时间块时长")
	}
	date := in.StartAt.In(m.effectivePlanningLocation()).Format(time.DateOnly)
	start, end, windows, policy, err := m.dayWindowPolicy(date)
	if err != nil {
		return old, err
	}
	// 先取设置，再用事务读取固定事件和其他占用。下方条件更新兼顾事务开始前已发生的释放或移动。
	tx, err := m.st.db().BeginTx(ctx, nil)
	if err != nil {
		return old, err
	}
	defer tx.Rollback()
	now := m.now().UTC()
	if (moved || in.Status == "released") && !old.StartAt.After(now) {
		return old, errors.New("已开始的执行时间块不能移动或释放")
	}
	if moved {
		slot := domain.Interval{Start: in.StartAt, End: in.EndAt}
		if err = confirmReferenceEdit(tx, start, end, now, windows, policy, old.ID, []domain.Interval{slot}); err != nil {
			return old, err
		}
		old.PlanDate, old.StartAt, old.EndAt = date, in.StartAt.UTC(), in.EndAt.UTC()
	}
	old.Status, old.Locked = in.Status, in.Locked
	res, err := tx.ExecContext(ctx, `UPDATE schedule_time_blocks SET plan_date=?,start_at=?,end_at=?,locked=?,status=?,updated_at=?
 WHERE id=? AND updated_at=? AND status='planned' AND deleted_at IS NULL`, old.PlanDate, old.StartAt.UTC(), old.EndAt.UTC(), old.Locked, old.Status, now, old.ID, old.UpdatedAt.UTC())
	if err != nil {
		return old, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return old, err
	}
	if n != 1 {
		return old, errors.New("请刷新后再调整关联时间块")
	}
	if err = tx.Commit(); err != nil {
		return old, err
	}
	old.UpdatedAt = now
	m.st.recordSync(SyncModSchedule, "time_block", old.ID, false)
	return old, nil
}
