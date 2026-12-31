// 日程仓储独占时间块、计划和提醒记录，外部事项仅保存授权能力提供的弱引用与确认版本。
package schedule

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/schedule/domain"
)

// TodoStatus 定义个人待办五种执行状态（Q8 / Q5 C：in_progress 仅为状态，不启动任何计时器）。
const (
	TodoStatusTodo       = "todo"
	TodoStatusInProgress = "in_progress"
	TodoStatusWaiting    = "waiting"
	TodoStatusDone       = "done"
	TodoStatusAbandoned  = "abandoned"
)

var validTodoStatus = map[string]bool{
	TodoStatusTodo:       true,
	TodoStatusInProgress: true,
	TodoStatusWaiting:    true,
	TodoStatusDone:       true,
	TodoStatusAbandoned:  true,
}

// ReminderRule 定义事项的单条提醒规则（Q47：支持多提前量、普通/重要/紧急级别）。
type ReminderRule struct {
	ID            string `json:"id,omitempty"`
	OffsetMinutes int    `json:"offset_minutes"`
	Level         string `json:"level,omitempty"` // normal | important | urgent
}

// TimeBlock 表示为任务、子任务或获授权外部事项预留的独立执行时间块（Q3 / Q10–Q15）。
// 严禁包含实测耗时、计时状态或工时记录字段（Q5 C）。
type TimeBlock struct {
	ID             string     `json:"id"`
	TodoID         string     `json:"todo_id,omitempty"`
	SubtaskID      string     `json:"subtask_id,omitempty"`
	ExternalSource string     `json:"external_source,omitempty"`
	ExternalRef    string     `json:"external_ref,omitempty"`
	PlanDate       string     `json:"plan_date"`
	Title          string     `json:"title"`
	StartAt        time.Time  `json:"start_at"`
	EndAt          time.Time  `json:"end_at"`
	Locked         bool       `json:"locked"`
	ManagedMode    string     `json:"managed_mode"` // manual | suggested | auto
	Busy           bool       `json:"busy"`
	Status         string     `json:"status"` // planned | completed | released
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
	DeleteBatchID  string     `json:"delete_batch_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`

	// 来源版本不是表单字段，普通 HTTP 请求不能指定或改写。同步与恢复通过独立载荷保留原值。
	ExternalVersion *time.Time `json:"-"`
	// 原始确认的时间块总数不随移动、拆分或删除重算。仅由确认入口和同步适配器赋值。
	ExternalBatchSize int `json:"-"`
}

// GlobalSnooze 表示跨端生效的全设备稍后提醒指令（Q57，同步归属 schedule 模块）。
type GlobalSnooze struct {
	ID            string    `json:"id"`
	EntityType    string    `json:"entity_type"` // event | todo | external
	EntityID      string    `json:"entity_id"`
	OccurrenceKey string    `json:"occurrence_key,omitempty"`
	RuleID        string    `json:"rule_id,omitempty"`
	FireAt        time.Time `json:"fire_at"`
	Version       int       `json:"version"`
	Dismissed     bool      `json:"dismissed"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// IntraDayChange 记录日计划首次确认后的增量变更（Q26）。
type IntraDayChange struct {
	OpID   string    `json:"op_id"`
	Kind   string    `json:"kind"` // adopt | remove | reschedule | add_adhoc | complete | undo | focus_change
	ItemID string    `json:"item_id,omitempty"`
	TodoID string    `json:"todo_id,omitempty"`
	Title  string    `json:"title,omitempty"`
	Note   string    `json:"note,omitempty"`
	At     time.Time `json:"at"`
}

// DailyReviewRecord 保存每日收工复盘与反思草稿（Q25–Q26，不含实测耗时）。
type DailyReviewRecord struct {
	Status         string    `json:"status,omitempty"` // draft | completed | skipped
	TopAchievement string    `json:"top_achievement,omitempty"`
	ImpactFactors  []string  `json:"impact_factors,omitempty"`
	Reflection     string    `json:"reflection,omitempty"`
	TomorrowFocus  []string  `json:"tomorrow_focus,omitempty"`
	ExportedNoteID string    `json:"exported_note_id,omitempty"`
	UpdatedAt      time.Time `json:"updated_at,omitempty"`
}

// WeeklyWindow 描述一天内的一个可安排时间窗口（分钟偏移 0..1440）。
type WeeklyWindow struct {
	StartMinute int `json:"start_minute"`
	EndMinute   int `json:"end_minute"`
}

// DayScheduleOverride 允许对某具体日期覆盖工作日类型、时间窗口或任务预算（Q13）。
type DayScheduleOverride struct {
	DayType       string         `json:"day_type,omitempty"` // workday | off | custom
	Windows       []WeeklyWindow `json:"windows,omitempty"`
	BudgetMinutes *int           `json:"budget_minutes,omitempty"`
	Note          string         `json:"note,omitempty"`
}

// SavedFilter 表示跨端同步的自定义筛选视图（Q42）。
type SavedFilter struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Icon      string   `json:"icon,omitempty"`
	Pinned    bool     `json:"pinned,omitempty"`
	SortOrder int      `json:"sort_order,omitempty"`
	Statuses  []string `json:"statuses,omitempty"`
	Priority  *int     `json:"priority,omitempty"`
	DueWithin *int     `json:"due_within_days,omitempty"`
	WaitingGt *int     `json:"waiting_gt_days,omitempty"`
	GoalID    string   `json:"goal_id,omitempty"`
	ListID    string   `json:"list_id,omitempty"`
	Tags      []string `json:"tags,omitempty"`
	Unplanned bool     `json:"unplanned_only,omitempty"`
	GroupBy   string   `json:"group_by,omitempty"`
	SortBy    string   `json:"sort_by,omitempty"`
}

// MemoryEntry 表示可编辑、可删、可禁学的结构化个人记忆条目（Q32）。
type MemoryEntry struct {
	ID          string     `json:"id"`
	Category    string     `json:"category"` // fixed_pref | long_term | habit_pattern | recent_context | temp_state
	Content     string     `json:"content"`
	Source      string     `json:"source"` // user | notes | schedule | review | ai_inferred
	Evidence    string     `json:"evidence,omitempty"`
	Sensitivity string     `json:"sensitivity,omitempty"` // public | personal | restricted
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	Pinned      bool       `json:"pinned,omitempty"`
	NoLearn     bool       `json:"no_learn,omitempty"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

// SourceGrant 定义单个数据源的分级授权策略（Q33 / Q61）。
type SourceGrant struct {
	Source         string     `json:"source"`
	Level          string     `json:"level"` // disabled | local_only | summary_only | full_content | ask_each_time
	AllowLocked    bool       `json:"allow_locked,omitempty"`
	ModelDest      string     `json:"model_dest,omitempty"`
	ConfirmedModel string     `json:"confirmed_model,omitempty"`
	GrantVersion   int        `json:"grant_version"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// RecycleBinItem 汇总回收站中的待办、日程、目标与时间块（Q46，默认保留 30 天）。
type RecycleBinItem struct {
	EntityType    string    `json:"entity_type"` // todo | event | goal | time_block
	EntityID      string    `json:"entity_id"`
	Title         string    `json:"title"`
	DeleteBatchID string    `json:"delete_batch_id,omitempty"`
	DeletedAt     time.Time `json:"deleted_at"`
	ExpiresAt     time.Time `json:"expires_at"`
	DaysLeft      int       `json:"days_left"`
}

const RecycleBinRetentionDays = 30

// GlobalSnoozeID 派生跨端稍后指令的确定性标识（Q57）。
func GlobalSnoozeID(entityType, entityID, occurrenceKey, ruleID string) string {
	return syncUUID5("global-snooze", entityType, entityID, occurrenceKey, ruleID)
}

// ---------------------------------------------------------------- TimeBlocks CRUD (`schedule_time_blocks`)

const timeBlockCols = `id, todo_id, subtask_id, external_source, external_ref, plan_date, title, start_at, end_at, locked, managed_mode, busy, status, deleted_at, delete_batch_id, created_at, updated_at, external_version, external_batch_size`

// scanTimeBlock 接收 r（rowScanner，单行或事务游标），返回时间块或扫描错误。
// 只消费调用方同一查询的快照，不额外加锁。旧库的空版本与明确的来源时刻必须区分。
func scanTimeBlock(r rowScanner) (TimeBlock, error) {
	var b TimeBlock
	var delAt, sourceVersion sql.NullTime
	if err := r.Scan(
		&b.ID, &b.TodoID, &b.SubtaskID, &b.ExternalSource, &b.ExternalRef,
		&b.PlanDate, &b.Title, &b.StartAt, &b.EndAt,
		&b.Locked, &b.ManagedMode, &b.Busy, &b.Status,
		&delAt, &b.DeleteBatchID, &b.CreatedAt, &b.UpdatedAt, &sourceVersion, &b.ExternalBatchSize,
	); err != nil {
		return b, err
	}
	b.DeletedAt = sqlNullTime(delAt)
	b.ExternalVersion = sqlNullTime(sourceVersion)
	if b.ManagedMode == "" {
		b.ManagedMode = "manual"
	}
	if b.Status == "" {
		b.Status = "planned"
	}
	return b, nil
}

func validateTimeBlock(b *TimeBlock) error {
	b.Title = strings.TrimSpace(b.Title)
	if b.Title == "" {
		return errors.New("时间块标题不能为空")
	}
	if b.StartAt.IsZero() || !b.EndAt.After(b.StartAt) {
		return errors.New("时间块结束时间必须晚于开始时间")
	}
	if b.ManagedMode == "" {
		b.ManagedMode = "manual"
	}
	if b.Status == "" {
		b.Status = "planned"
	}
	if b.PlanDate == "" {
		b.PlanDate = b.StartAt.UTC().Format("2006-01-02")
	}
	b.StartAt = b.StartAt.UTC()
	b.EndAt = b.EndAt.UTC()
	return nil
}

func (s *scheduleStore) CreateTimeBlock(b TimeBlock) (*TimeBlock, error) {
	if err := validateTimeBlock(&b); err != nil {
		return nil, err
	}
	if strings.TrimSpace(b.ID) == "" {
		b.ID = uuid.NewString()
	}
	now := time.Now().UTC()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	b.UpdatedAt = now
	if err := syncUpsertTimeBlockExec(s.db(), b); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "time_block", b.ID, false)
	return s.GetTimeBlock(b.ID)
}

func (s *scheduleStore) GetTimeBlock(id string) (*TimeBlock, error) {
	b, err := scanTimeBlock(s.db().QueryRow(`SELECT `+timeBlockCols+` FROM schedule_time_blocks WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

func (s *scheduleStore) ListTimeBlocksByDate(planDate string) ([]TimeBlock, error) {
	rows, err := s.db().Query(`SELECT `+timeBlockCols+` FROM schedule_time_blocks WHERE plan_date=? AND deleted_at IS NULL ORDER BY start_at ASC, id ASC`, planDate)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimeBlock{}
	for rows.Next() {
		b, err := scanTimeBlock(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

// ListTimeBlocksInRange 接收起止时间，返回相交的有效时间块或查询错误。只读取单次快照。
func (s *scheduleStore) ListTimeBlocksInRange(from, to time.Time) ([]TimeBlock, error) {
	return liveBlocksBetween(s.db(), from, to)
}

// liveBlocksBetween 接收连接或事务及时间范围，返回重叠时间块或读取错误。使用半开区间避免首尾相接时误判。
func liveBlocksBetween(db scheduleQueryer, from, to time.Time) ([]TimeBlock, error) {
	rows, err := db.Query(`SELECT `+timeBlockCols+` FROM schedule_time_blocks WHERE deleted_at IS NULL AND status != 'released' AND start_at < ? AND end_at > ? ORDER BY start_at ASC, id ASC`, to.UTC(), from.UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimeBlock{}
	for rows.Next() {
		b, err := scanTimeBlock(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *scheduleStore) ListTimeBlocksForTodo(todoID string) ([]TimeBlock, error) {
	rows, err := s.db().Query(`SELECT `+timeBlockCols+` FROM schedule_time_blocks WHERE todo_id=? AND deleted_at IS NULL ORDER BY start_at ASC, id ASC`, todoID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimeBlock{}
	for rows.Next() {
		b, err := scanTimeBlock(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *scheduleStore) ListAllTimeBlocksForSync() ([]TimeBlock, error) {
	rows, err := s.db().Query(`SELECT ` + timeBlockCols + ` FROM schedule_time_blocks ORDER BY start_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TimeBlock{}
	for rows.Next() {
		b, err := scanTimeBlock(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *scheduleStore) UpdateTimeBlock(id string, b TimeBlock) (*TimeBlock, error) {
	old, err := s.GetTimeBlock(id)
	if err != nil {
		return nil, err
	}
	b.ID = old.ID
	b.CreatedAt = old.CreatedAt
	if err := validateTimeBlock(&b); err != nil {
		return nil, err
	}
	b.UpdatedAt = time.Now().UTC()
	if err := syncUpsertTimeBlockExec(s.db(), b); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "time_block", b.ID, false)
	return s.GetTimeBlock(b.ID)
}

// deleteDisplayedTimeBlock 接收 id（string，时间块标识）和 expected（*time.Time，页面所见行版本）。
// 返回是否移除及数据库错误。关联块必须携带版本，旧版个人待办的撤销请求仍可仅凭标识移除。
func (s *scheduleStore) deleteDisplayedTimeBlock(id string, expected *time.Time) (bool, error) {
	// 在同一条语句中核对来源、状态和版本，不给并发移动、锁定或释放留出检查后的写入间隙。
	// 单条删除原子执行，无需额外事务。仅删除成功登记墓碑，防止过期窗口把对端新版本也删掉。
	stamp := timeArg(expected)
	res, err := s.db().Exec(`DELETE FROM schedule_time_blocks WHERE id=?
 AND (external_source='' OR (status='planned' AND deleted_at IS NULL))
 AND ((? IS NULL AND external_source='') OR updated_at=?)`, id, stamp, stamp)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return false, err
	}
	if n == 0 {
		// 只为区分记录缺失与版本冲突再读一次。即使并发写入改变了结果，也绝不据此重试删除。
		_, err := s.GetTimeBlock(id)
		return false, err
	}
	s.recordSync(SyncModSchedule, "time_block", id, true)
	return true, nil
}

// DeleteTimeBlock 接收 id（string，内部操作已选定的时间块），返回数据库或记录缺失错误。
// 单条语句移除后登记墓碑，页面操作另经带版本的条件删除，不能沿用此入口。
func (s *scheduleStore) DeleteTimeBlock(id string) error {
	res, err := s.db().Exec(`DELETE FROM schedule_time_blocks WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.recordSync(SyncModSchedule, "time_block", id, true)
	return nil
}

// ReleaseFutureBlocksForTodo 在任务提前完成时释放尚未开始的未来执行时间块（Q12），
// 保留已完成或过去的时间块作为计划历史，并登记同步变更。返回被释放的块 ID 列表。
func (s *scheduleStore) ReleaseFutureBlocksForTodo(todoID string, now time.Time) ([]string, error) {
	if strings.TrimSpace(todoID) == "" {
		return nil, nil
	}
	rows, err := s.db().Query(`SELECT id FROM schedule_time_blocks WHERE todo_id=? AND deleted_at IS NULL AND status='planned' AND start_at > ?`, todoID, now.UTC())
	if err != nil {
		return nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	if len(ids) == 0 {
		return nil, nil
	}
	nowUTC := now.UTC()
	tx, err := s.db().Begin()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	for _, id := range ids {
		if _, err := tx.Exec(`UPDATE schedule_time_blocks SET status='released', updated_at=? WHERE id=?`, nowUTC, id); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	for _, id := range ids {
		s.recordSync(SyncModSchedule, "time_block", id, false)
	}
	return ids, nil
}

// RestoreReleasedBlocksForTodo 在撤销提前完成时尝试恢复之前释放的未来块，并返回与当前日程/块的冲突列表（Q12）。
func (s *scheduleStore) RestoreReleasedBlocksForTodo(todoID string, now time.Time) ([]TimeBlock, []TimeBlock, error) {
	rows, err := s.db().Query(`SELECT `+timeBlockCols+` FROM schedule_time_blocks WHERE todo_id=? AND deleted_at IS NULL AND status='released' AND start_at > ? ORDER BY start_at ASC`, todoID, now.UTC())
	if err != nil {
		return nil, nil, err
	}
	var released []TimeBlock
	for rows.Next() {
		b, err := scanTimeBlock(rows)
		if err == nil {
			released = append(released, b)
		}
	}
	_ = rows.Close()
	if len(released) == 0 {
		return nil, nil, nil
	}
	var restored, conflicted []TimeBlock
	nowUTC := now.UTC()
	for _, blk := range released {
		// 检查是否与已有活跃块重叠。
		otherBlocks, _ := s.ListTimeBlocksInRange(blk.StartAt, blk.EndAt)
		hasConflict := false
		for _, ob := range otherBlocks {
			if ob.ID != blk.ID && (domain.Interval{Start: ob.StartAt, End: ob.EndAt}).Overlaps(domain.Interval{Start: blk.StartAt, End: blk.EndAt}) {
				hasConflict = true
				break
			}
		}
		if hasConflict {
			conflicted = append(conflicted, blk)
			continue
		}
		if _, err := s.db().Exec(`UPDATE schedule_time_blocks SET status='planned', updated_at=? WHERE id=?`, nowUTC, blk.ID); err != nil {
			return restored, conflicted, err
		}
		s.recordSync(SyncModSchedule, "time_block", blk.ID, false)
		blk.Status = "planned"
		restored = append(restored, blk)
	}
	return restored, conflicted, nil
}

func (s *scheduleStore) SyncUpsertTimeBlock(b TimeBlock) error {
	return syncUpsertTimeBlockExec(s.db(), b)
}

// validateReference 接收 b（TimeBlock，待合入时间块），返回来源凭据缺失或批次数量越界错误。
// 与确认入口的整分钟上限保持一致。单块旧协议及旧快照不携带批次数量，零值继续允许往返。
func (b TimeBlock) validateReference() error {
	if b.ExternalVersion != nil && (b.ExternalVersion.IsZero() || b.ExternalRef == "" || b.ExternalSource == "") {
		return errors.New("时间块来源版本缺少有效引用或时刻")
	}
	if b.ExternalBatchSize < 0 || b.ExternalBatchSize > 1440 || (b.ExternalBatchSize > 0 && (b.ExternalSource == "" || b.ExternalRef == "")) {
		return errors.New("时间块原始批次数量或来源无效")
	}
	return nil
}

// syncUpsertTimeBlockExec 接收 db（rowExecer，数据库或外层批量事务）、b（完整 TimeBlock），返回写入错误。
// 单条语句按块标识原子替换，版本和数量与来源同写，恢复旧快照时不继承本机其他版本。本函数不重复登记出站。
func syncUpsertTimeBlockExec(db rowExecer, b TimeBlock) error {
	if err := b.validateReference(); err != nil {
		return err
	}
	now := time.Now().UTC()
	if b.CreatedAt.IsZero() {
		b.CreatedAt = now
	}
	if b.UpdatedAt.IsZero() {
		b.UpdatedAt = now
	}
	if b.ManagedMode == "" {
		b.ManagedMode = "manual"
	}
	if b.Status == "" {
		b.Status = "planned"
	}
	// 常规编辑由调用方沿用原创建时刻。恢复旧快照或接收重用确定性标识的新安排时，创建时刻
	// 必须和来源一起替换，否则下一次同步会把另一批次误认作本机原块，且导出摘要与输入不符。
	_, err := db.Exec(`
		INSERT INTO schedule_time_blocks (`+timeBlockCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			todo_id=excluded.todo_id, subtask_id=excluded.subtask_id,
			external_source=excluded.external_source, external_ref=excluded.external_ref, external_version=excluded.external_version,
			external_batch_size=excluded.external_batch_size, created_at=excluded.created_at,
			plan_date=excluded.plan_date, title=excluded.title,
			start_at=excluded.start_at, end_at=excluded.end_at,
			locked=excluded.locked, managed_mode=excluded.managed_mode,
			busy=excluded.busy, status=excluded.status,
			deleted_at=excluded.deleted_at, delete_batch_id=excluded.delete_batch_id,
			updated_at=excluded.updated_at
	`, b.ID, b.TodoID, b.SubtaskID, b.ExternalSource, b.ExternalRef,
		b.PlanDate, b.Title, b.StartAt.UTC(), b.EndAt.UTC(),
		b.Locked, b.ManagedMode, b.Busy, b.Status,
		timeArg(b.DeletedAt), b.DeleteBatchID, b.CreatedAt.UTC(), b.UpdatedAt.UTC(), timeArg(b.ExternalVersion), b.ExternalBatchSize)
	return err
}

func (s *scheduleStore) SyncDeleteTimeBlock(id string) error {
	return syncDeleteTimeBlockExec(s.db(), id)
}

func syncDeleteTimeBlockExec(db rowExecer, id string) error {
	_, err := db.Exec(`DELETE FROM schedule_time_blocks WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Global Snoozes (`schedule_global_snoozes`)

const globalSnoozeCols = `id, entity_type, entity_id, occurrence_key, rule_id, fire_at, version, dismissed, updated_at`

func scanGlobalSnooze(r rowScanner) (GlobalSnooze, error) {
	var g GlobalSnooze
	err := r.Scan(&g.ID, &g.EntityType, &g.EntityID, &g.OccurrenceKey, &g.RuleID, &g.FireAt, &g.Version, &g.Dismissed, &g.UpdatedAt)
	return g, err
}

func (s *scheduleStore) SaveGlobalSnooze(g GlobalSnooze) (*GlobalSnooze, error) {
	if strings.TrimSpace(g.EntityType) == "" || strings.TrimSpace(g.EntityID) == "" {
		return nil, errors.New("缺少跨端稍后目标")
	}
	if strings.TrimSpace(g.ID) == "" {
		g.ID = GlobalSnoozeID(g.EntityType, g.EntityID, g.OccurrenceKey, g.RuleID)
	}
	if g.Version <= 0 {
		g.Version = 1
	}
	if old, err := s.GetGlobalSnooze(g.ID); err == nil && old != nil && g.Version <= old.Version {
		g.Version = old.Version + 1
	}
	g.UpdatedAt = time.Now().UTC()
	if err := syncUpsertGlobalSnoozeExec(s.db(), g); err != nil {
		return nil, err
	}
	s.recordSync(SyncModSchedule, "global_snooze", g.ID, false)
	return s.GetGlobalSnooze(g.ID)
}

func (s *scheduleStore) GetGlobalSnooze(id string) (*GlobalSnooze, error) {
	g, err := scanGlobalSnooze(s.db().QueryRow(`SELECT `+globalSnoozeCols+` FROM schedule_global_snoozes WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func (s *scheduleStore) ListAllGlobalSnoozesForSync() ([]GlobalSnooze, error) {
	rows, err := s.db().Query(`SELECT ` + globalSnoozeCols + ` FROM schedule_global_snoozes ORDER BY fire_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []GlobalSnooze{}
	for rows.Next() {
		g, err := scanGlobalSnooze(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

func (s *scheduleStore) SyncUpsertGlobalSnooze(g GlobalSnooze) error {
	return syncUpsertGlobalSnoozeExec(s.db(), g)
}

func syncUpsertGlobalSnoozeExec(db rowExecer, g GlobalSnooze) error {
	if g.UpdatedAt.IsZero() {
		g.UpdatedAt = time.Now().UTC()
	}
	if g.Version <= 0 {
		g.Version = 1
	}
	_, err := db.Exec(`
		INSERT INTO schedule_global_snoozes (`+globalSnoozeCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			entity_type=excluded.entity_type, entity_id=excluded.entity_id,
			occurrence_key=excluded.occurrence_key, rule_id=excluded.rule_id,
			fire_at=excluded.fire_at, version=excluded.version,
			dismissed=excluded.dismissed, updated_at=excluded.updated_at
	`, g.ID, g.EntityType, g.EntityID, g.OccurrenceKey, g.RuleID, g.FireAt.UTC(), g.Version, g.Dismissed, g.UpdatedAt.UTC())
	return err
}

func (s *scheduleStore) SyncDeleteGlobalSnooze(id string) error {
	return syncDeleteGlobalSnoozeExec(s.db(), id)
}

func syncDeleteGlobalSnoozeExec(db rowExecer, id string) error {
	_, err := db.Exec(`DELETE FROM schedule_global_snoozes WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- Recycle Bin (30-day synced soft delete, Q46)

// SoftDeleteTodos 将一组待办移入 30 天同步回收站（同步更新实体，不发彻底删除墓碑），同时标记关联未来时间块入回收站。
func (s *scheduleStore) SoftDeleteTodos(ids []string, now time.Time) (string, int, error) {
	if len(ids) == 0 {
		return "", 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	batchID := uuid.NewString()
	tx, err := s.db().Begin()
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var affectedTodos, affectedBlocks []string
	for _, id := range ids {
		res, err := tx.Exec(`UPDATE schedule_todos SET deleted_at=?, delete_batch_id=?, updated_at=? WHERE id=? AND deleted_at IS NULL`, nowUTC, batchID, nowUTC, id)
		if err != nil {
			return "", 0, err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			affectedTodos = append(affectedTodos, id)
			rows, rerr := tx.Query(`SELECT id FROM schedule_time_blocks WHERE todo_id=? AND deleted_at IS NULL`, id)
			if rerr == nil {
				for rows.Next() {
					var bid string
					if rows.Scan(&bid) == nil {
						affectedBlocks = append(affectedBlocks, bid)
					}
				}
				_ = rows.Close()
			}
		}
	}
	for _, bid := range affectedBlocks {
		if _, err := tx.Exec(`UPDATE schedule_time_blocks SET deleted_at=?, delete_batch_id=?, updated_at=? WHERE id=?`, nowUTC, batchID, nowUTC, bid); err != nil {
			return "", 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	for _, id := range affectedTodos {
		s.recordSync(SyncModSchedule, "todo", id, false)
	}
	for _, bid := range affectedBlocks {
		s.recordSync(SyncModSchedule, "time_block", bid, false)
	}
	return batchID, len(affectedTodos), nil
}

// SoftDeleteEvent 将单个日程事件移入回收站。
func (s *scheduleStore) SoftDeleteEvent(id string, now time.Time) (string, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	batchID := uuid.NewString()
	res, err := s.db().Exec(`UPDATE schedule_events SET deleted_at=?, delete_batch_id=?, updated_at=? WHERE id=? AND deleted_at IS NULL`, nowUTC, batchID, nowUTC, id)
	if err != nil {
		return "", err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return "", ErrNotFound
	}
	s.recordSync(SyncModSchedule, "event", id, false)
	return batchID, nil
}

// ListRecycleBin 列出回收站内所有软删除实体及剩余保留天数（默认 30 天）。
func (s *scheduleStore) ListRecycleBin(now time.Time) ([]RecycleBinItem, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	nowUTC := now.UTC()
	var out []RecycleBinItem
	queries := []struct {
		entityType string
		sql        string
	}{
		{"todo", `SELECT id, title, deleted_at, delete_batch_id FROM schedule_todos WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC`},
		{"event", `SELECT id, title, deleted_at, delete_batch_id FROM schedule_events WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC`},
		{"goal", `SELECT id, title, deleted_at, delete_batch_id FROM schedule_goals WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC`},
		{"time_block", `SELECT id, title, deleted_at, delete_batch_id FROM schedule_time_blocks WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC`},
	}
	for _, q := range queries {
		rows, err := s.db().Query(q.sql)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, title, batchID string
			var delAt time.Time
			if err := rows.Scan(&id, &title, &delAt, &batchID); err != nil {
				_ = rows.Close()
				return nil, err
			}
			exp := delAt.UTC().AddDate(0, 0, RecycleBinRetentionDays)
			daysLeft := int(exp.Sub(nowUTC).Hours() / 24)
			if daysLeft < 0 {
				daysLeft = 0
			}
			out = append(out, RecycleBinItem{
				EntityType:    q.entityType,
				EntityID:      id,
				Title:         title,
				DeleteBatchID: batchID,
				DeletedAt:     delAt.UTC(),
				ExpiresAt:     exp,
				DaysLeft:      daysLeft,
			})
		}
		_ = rows.Close()
	}
	return out, nil
}

// RestoreRecycleBinItem 从回收站恢复单个实体或整批软删除记录（恢复不等于重新打开已完成任务）。
func (s *scheduleStore) RestoreRecycleBinItem(entityType, entityID, batchID string) (int, error) {
	nowUTC := time.Now().UTC()
	restored := 0
	if batchID != "" {
		tables := []struct{ etype, table string }{
			{"todo", "schedule_todos"},
			{"event", "schedule_events"},
			{"goal", "schedule_goals"},
			{"time_block", "schedule_time_blocks"},
		}
		for _, tb := range tables {
			rows, err := s.db().Query(`SELECT id FROM `+tb.table+` WHERE delete_batch_id=? AND deleted_at IS NOT NULL`, batchID)
			if err != nil {
				return restored, err
			}
			var ids []string
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil {
					ids = append(ids, id)
				}
			}
			_ = rows.Close()
			for _, id := range ids {
				if _, err := s.db().Exec(`UPDATE `+tb.table+` SET deleted_at=NULL, delete_batch_id='', updated_at=? WHERE id=?`, nowUTC, id); err != nil {
					return restored, err
				}
				s.recordSync(SyncModSchedule, tb.etype, id, false)
				restored++
			}
		}
		return restored, nil
	}
	table, err := recycleTableForType(entityType)
	if err != nil {
		return 0, err
	}
	res, err := s.db().Exec(`UPDATE `+table+` SET deleted_at=NULL, delete_batch_id='', updated_at=? WHERE id=? AND deleted_at IS NOT NULL`, nowUTC, entityID)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		s.recordSync(SyncModSchedule, entityType, entityID, false)
		restored = 1
	}
	return restored, nil
}

// PurgeRecycleBinItem 彻底删除回收站中的实体并发送同步墓碑（仅此处发 deleted=true）。
func (s *scheduleStore) PurgeRecycleBinItem(entityType, entityID string) error {
	table, err := recycleTableForType(entityType)
	if err != nil {
		return err
	}
	res, err := s.db().Exec(`DELETE FROM `+table+` WHERE id=? AND deleted_at IS NOT NULL`, entityID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.recordSync(SyncModSchedule, entityType, entityID, true)
	return nil
}

// PurgeExpiredRecycleBin 清理超过 retentionDays（默认 30 天）的软删除记录并发出同步墓碑。
func (s *scheduleStore) PurgeExpiredRecycleBin(now time.Time, retentionDays int) (int, error) {
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if retentionDays <= 0 {
		retentionDays = RecycleBinRetentionDays
	}
	cutoff := now.UTC().AddDate(0, 0, -retentionDays)
	tables := []struct{ etype, table string }{
		{"time_block", "schedule_time_blocks"},
		{"todo", "schedule_todos"},
		{"event", "schedule_events"},
		{"goal", "schedule_goals"},
	}
	purged := 0
	for _, tb := range tables {
		rows, err := s.db().Query(`SELECT id FROM `+tb.table+` WHERE deleted_at IS NOT NULL AND deleted_at <= ?`, cutoff)
		if err != nil {
			return purged, err
		}
		var ids []string
		for rows.Next() {
			var id string
			if rows.Scan(&id) == nil {
				ids = append(ids, id)
			}
		}
		_ = rows.Close()
		for _, id := range ids {
			if _, err := s.db().Exec(`DELETE FROM `+tb.table+` WHERE id=?`, id); err != nil {
				return purged, err
			}
			s.recordSync(SyncModSchedule, tb.etype, id, true)
			purged++
		}
	}
	return purged, nil
}

func recycleTableForType(entityType string) (string, error) {
	switch entityType {
	case "todo":
		return "schedule_todos", nil
	case "event":
		return "schedule_events", nil
	case "goal":
		return "schedule_goals", nil
	case "time_block":
		return "schedule_time_blocks", nil
	default:
		return "", fmt.Errorf("不支持的回收站实体类型: %s", entityType)
	}
}

func marshalRemindersJSON(rules []ReminderRule) string {
	if len(rules) == 0 {
		return "[]"
	}
	b, err := json.Marshal(rules)
	if err != nil {
		return "[]"
	}
	return string(b)
}

func unmarshalRemindersJSON(raw string) []ReminderRule {
	if strings.TrimSpace(raw) == "" || raw == "[]" {
		return nil
	}
	var out []ReminderRule
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil
	}
	return out
}
