// 外部任务预约适配器。日程模块独占时间块，外部业务只提供不透明引用、期望时长和用户确认的时间，不参与日历表读写。
package schedule

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/modules/schedule/domain"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// 预览和写入分属两个版本化能力。只读授权不具备创建时间块的入口。
const (
	previewRefV1 = "schedule.preview_ref.v1"
	planRefV1    = "schedule.plan_ref.v1"
)

// scheduleQueryer 同时支持连接与事务，复查所有忙闲来源时不再借用第二个数据库连接。
type scheduleQueryer interface {
	Query(string, ...any) (*sql.Rows, error)
}

// referenceRequest 中的来源由能力总线认证，任何请求字段都不能冒充其他模块。
type referenceRequest struct {
	Ref     string    `json:"ref"`
	From    time.Time `json:"from"`
	To      time.Time `json:"to"`
	Minutes int       `json:"minutes"`
	Start   time.Time `json:"start,omitempty"`
	Title   string    `json:"title,omitempty"`
}

// referenceReply 只向原调用方返回本任务的标识和时间，其他事件的内容不暴露。
type referenceReply struct {
	Ref     string            `json:"ref"`
	State   string            `json:"state"`
	Slots   []domain.Interval `json:"slots"`
	BlockID string            `json:"block_id,omitempty"`
}

// referenceDay 保存一次请求内使用的规划窗口。此投影可随时重算，不参与同步或备份。
type referenceDay struct {
	start, end time.Time
	windows    []domain.Interval
	policy     domain.SchedulePolicy
}

// previewReference 接收上下文、已认证调用方和原始消息，返回空档及已登记时间或授权、读取错误。预览始终只读。
func (m *Module) previewReference(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	return m.reserveReference(ctx, caller, raw, false)
}

// confirmReference 接收上下文、已认证调用方和用户确认的消息，返回原时间块、创建结果或冲突后的新空档。无效请求不会写入。
func (m *Module) confirmReference(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	return m.reserveReference(ctx, caller, raw, true)
}

// reserveReference 接收总线上下文、调用方、请求体及写入许可，返回受限消息或授权、校验、事务错误。
// 来源日界可能跨越两个日程规划日，先按日程时区拆分，再与原始请求的时间范围取交集。
func (m *Module) reserveReference(ctx context.Context, caller broker.Caller, raw json.RawMessage, confirm bool) (referenceReply, error) {
	var req referenceRequest
	out := referenceReply{State: "available", Slots: []domain.Interval{}}
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID == "" {
		return out, broker.ErrCapabilityDenied
	}
	if m.st == nil || m.st.wb == nil {
		return out, broker.ErrCapabilityUnavailable
	}
	if json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.Ref) == "" || len(req.Ref) > 256 || req.From.IsZero() || !req.To.After(req.From) || req.To.Sub(req.From) > 26*time.Hour || req.Minutes < 1 || req.Minutes > 1440 {
		return out, errors.New("任务引用、规划范围或时长无效")
	}
	if confirm && (req.Start.IsZero() || strings.TrimSpace(req.Title) == "" || len(req.Title) > 1024) {
		return out, errors.New("缺少确认时间或标题过长")
	}
	out.Ref = req.Ref
	id := syncUUID5("schedule", "time_block", "external", caller.ID, req.Ref)
	loc := m.effectivePlanningLocation()
	local := req.From.In(loc)
	first := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	var days []referenceDay
	for date := first; date.Before(req.To); date = date.AddDate(0, 0, 1) {
		start, end, windows, policy, err := m.dayWindowPolicy(date.Format(time.DateOnly))
		if err != nil {
			return out, err
		}
		days = append(days, referenceDay{start, end, windows, policy})
	}
	// 读取、复核、插入共用 SQLite 快照。竞争写入引起忙锁时交给调用端重新预览，不使用覆盖式写入抢占已有时间。
	tx, err := m.st.db().BeginTx(ctx, nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	existing, err := scanTimeBlock(tx.QueryRowContext(ctx, "SELECT "+timeBlockCols+" FROM schedule_time_blocks WHERE id=?", id))
	if err == nil {
		if existing.ExternalSource != caller.ID || existing.ExternalRef != req.Ref {
			return out, errors.New("时间块引用已失效")
		}
		out.State = "existing"
		out.BlockID = id
		if existing.DeletedAt != nil || existing.Status == "released" {
			out.State = "released"
			return out, nil
		}
		out.Slots = []domain.Interval{{Start: existing.StartAt, End: existing.EndAt}}
		return out, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return out, err
	}
	events, err := listLiveEvents(tx)
	if err != nil {
		return out, err
	}
	now := m.now()
	var chosen *TimeBlock
	for _, day := range days {
		blocks, err := liveBlocksBetween(tx, day.start, day.end)
		if err != nil {
			return out, err
		}
		occupied := make([]domain.ExistingBlock, 0, len(blocks))
		for _, b := range blocks {
			occupied = append(occupied, domain.ExistingBlock{ID: b.ID, Start: b.StartAt, End: b.EndAt})
		}
		busy := eventBusyIntervals(events, day.start, day.end)
		availability := domain.ComputeAvailability(day.start, day.end, now, day.windows, busy, occupied, day.policy)
		for _, slot := range domain.ReferenceSlots(availability, req.From, req.To, req.Minutes, day.policy.SnapMinutes) {
			if slot.Start.Before(now) {
				continue
			}
			out.Slots = append(out.Slots, slot)
			if confirm && slot.Start.Equal(req.Start) {
				chosen = &TimeBlock{ID: id, PlanDate: day.start.Format(time.DateOnly), StartAt: slot.Start, EndAt: slot.End, Title: req.Title, ExternalSource: caller.ID, ExternalRef: req.Ref, ManagedMode: "manual", Busy: true, Locked: true, Status: "planned", CreatedAt: now.UTC(), UpdatedAt: now.UTC()}
			}
		}
	}
	if !confirm {
		return out, nil
	}
	if chosen == nil {
		out.State = "conflict"
		return out, nil
	}
	if err = validateTimeBlock(chosen); err != nil {
		return out, err
	}
	if err = syncUpsertTimeBlockExec(tx, *chosen); err != nil {
		return out, err
	}
	if err = tx.Commit(); err != nil {
		return out, err
	}
	// 与手动日程共用同一实体键。提交后登记和发布，避免单连接宿主死锁或订阅方读到尚未提交的时间块。
	m.st.recordSync(SyncModSchedule, "time_block", id, false)
	m.changed("已安排执行时间块")
	out.State = "created"
	out.BlockID = id
	out.Slots = []domain.Interval{{Start: chosen.StartAt, End: chosen.EndAt}}
	return out, nil
}
