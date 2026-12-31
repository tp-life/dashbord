// 日程端对关联安排的移动、拆分和复制共享同一套占用检查。外部任务的身份和版本只取自已确认的原块。
package schedule

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"dashbord/modules/schedule/domain"
	"github.com/google/uuid"
)

// confirmReferenceEdit 接收 tx（*sql.Tx，写入所在事务）、start、end、now（time.Time，日界及当前时刻）、
// windows（[]domain.Interval，工作窗口）、policy（domain.SchedulePolicy，日程策略）、replace（string，被替换的块标识）
// 与 slots（[]domain.Interval，目标时段）。返回读取或规划错误。只读同一快照，不在事务中另借连接。
func confirmReferenceEdit(tx *sql.Tx, start, end, now time.Time, windows []domain.Interval, policy domain.SchedulePolicy, replace string, slots []domain.Interval) error {
	events, err := listLiveEvents(tx)
	if err != nil {
		return err
	}
	blocks, err := liveBlocksBetween(tx, start, end)
	if err != nil {
		return err
	}
	// 移动和拆分释放原时段，再按全部新时段重算预算。复制不会释放原块，须继续避让它和缓冲区。
	var others []domain.ExistingBlock
	for _, b := range blocks {
		if b.ID != replace {
			others = append(others, domain.ExistingBlock{ID: b.ID, Start: b.StartAt, End: b.EndAt})
		}
	}
	minutes := 0
	for _, slot := range slots {
		minutes += slot.Minutes()
	}
	day := domain.PlanReference(start, end, now, time.Time{}, time.Time{}, windows, eventBusyIntervals(events, start, end), others, policy, minutes, false)
	_, err = day.Confirm(slots)
	return err
}

// deriveReferenceBlock 接收 ctx（context.Context，请求周期）、old（TimeBlock，原块快照）、firstEnd（time.Time，
// 拆分点，零值表示复制）和 slot（domain.Interval，新增时段），返回原块的保存结果、新块或冲突及存储错误。
// 同一事务重读原块、确认目标时段并保存。拆分的第二段写入失败时第一段也回滚，禁止用陈旧数据覆盖释放或移动。
func (m *Module) deriveReferenceBlock(ctx context.Context, old TimeBlock, firstEnd time.Time, slot domain.Interval) (TimeBlock, TimeBlock, error) {
	split := !firstEnd.IsZero()
	date := slot.Start.In(m.effectivePlanningLocation()).Format(time.DateOnly)
	start, end, windows, policy, err := m.dayWindowPolicy(date)
	if err != nil {
		return old, TimeBlock{}, err
	}
	tx, err := m.st.db().BeginTx(ctx, nil)
	if err != nil {
		return old, TimeBlock{}, err
	}
	defer tx.Rollback()
	current, err := scanTimeBlock(tx.QueryRowContext(ctx, "SELECT "+timeBlockCols+" FROM schedule_time_blocks WHERE id=?", old.ID))
	if err != nil {
		return old, TimeBlock{}, err
	}
	// 状态和时间也要核对，防止同一时刻落库的释放或移动与旧块具有相同的 updated_at。
	if current.DeletedAt != nil || current.Status != "planned" || current.ExternalSource == "" || current.ExternalRef == "" ||
		current.ExternalSource != old.ExternalSource || current.ExternalRef != old.ExternalRef || !sameTime(current.ExternalVersion, old.ExternalVersion) ||
		!current.UpdatedAt.Equal(old.UpdatedAt) || !current.StartAt.Equal(old.StartAt) || !current.EndAt.Equal(old.EndAt) {
		return old, TimeBlock{}, errors.New("关联时间块已变化，请刷新后重试")
	}
	now := m.now().UTC()
	replace := ""
	slots := []domain.Interval{slot}
	if split {
		// 拆分只能在原区间内留出间隔，不能挪动已经开始的部分，也不能绕过锁定。
		if current.Locked || !current.StartAt.After(now) || !firstEnd.After(current.StartAt) ||
			firstEnd.After(slot.Start) || !slot.End.Equal(current.EndAt) {
			return old, TimeBlock{}, errors.New("请解锁尚未开始的关联时间块，并核对拆分时段")
		}
		replace = current.ID
		slots = append(slots, domain.Interval{Start: current.StartAt, End: firstEnd})
	}
	if err = confirmReferenceEdit(tx, start, end, now, windows, policy, replace, slots); err != nil {
		return old, TimeBlock{}, err
	}
	// 除起止时刻和新块自身的元数据外，保留原来源和确认版本。拆分不改原块的身份及创建时间。
	child := current
	// 新标识不属于原确认批次。只继承来源版本用于提前释放，不给副本伪造原批次成员身份。
	child.ExternalBatchSize = 0
	child.ID, child.PlanDate = uuid.NewString(), date
	child.StartAt, child.EndAt = slot.Start.UTC(), slot.End.UTC()
	child.Locked, child.ManagedMode = false, "manual"
	child.CreatedAt, child.UpdatedAt = now, now
	if err = validateTimeBlock(&child); err != nil {
		return old, TimeBlock{}, err
	}
	if split {
		current.EndAt, current.UpdatedAt = firstEnd.UTC(), now
		if err = syncUpsertTimeBlockExec(tx, current); err != nil {
			return old, TimeBlock{}, err
		}
	}
	if err = syncUpsertTimeBlockExec(tx, child); err != nil {
		return old, TimeBlock{}, err
	}
	if err = tx.Commit(); err != nil {
		return old, TimeBlock{}, err
	}
	// 释放事务连接后，按实际变动的块标识登记日程出站。纯复制不应让原块变脏。
	if split {
		m.st.recordSync(SyncModSchedule, "time_block", current.ID, false)
	}
	m.st.recordSync(SyncModSchedule, "time_block", child.ID, false)
	return current, child, nil
}
