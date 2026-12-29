package notes

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

// CaptureItem 表示收件箱中的一条待整理或已整理记录（不存第二份原文，仅指向页面或段落锚点）。
type CaptureItem struct {
	RequestHash  string    `json:"-"`
	ID           string    `json:"id"`
	NoteID       string    `json:"note_id"`
	AnchorID     string    `json:"anchor_id,omitempty"`
	CapturedDate string    `json:"captured_date,omitempty"`
	Source       string    `json:"source"`
	SourceURL    string    `json:"source_url,omitempty"`
	SourceTitle  string    `json:"source_title,omitempty"`
	Status       string    `json:"status"` // pending | done | archived
	ReopenEpoch  int64     `json:"reopen_epoch"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
	// 以下字段由查询时动态投影，不落库也不入同步载荷。
	SourceUpdatedAt *time.Time      `json:"source_updated_at,omitempty"`
	ReferenceStatus string          `json:"reference_status,omitempty"`
	AIExcluded      bool            `json:"ai_excluded,omitempty"`
	NoteTitle       string          `json:"note_title,omitempty"`
	Snippet         string          `json:"snippet,omitempty"`
	Locked          bool            `json:"locked,omitempty"`
	Actions         []CaptureAction `json:"actions,omitempty"`
}

// CaptureAction 记录一次针对收件箱条目的整理动作与产物关联（确定性 ID 支持离线收敛）。
type CaptureAction struct {
	ID             string    `json:"id"`
	CaptureID      string    `json:"capture_id"`
	ReopenEpoch    int64     `json:"reopen_epoch"`
	ActionKind     string    `json:"action_kind"` // extract | move | append | archive | done | reopen | quote_ref
	TargetNoteID   string    `json:"target_note_id,omitempty"`
	TargetAnchorID string    `json:"target_anchor_id,omitempty"`
	ResultSummary  string    `json:"result_summary,omitempty"`
	Undone         bool      `json:"undone"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// CaptureReq 描述统一捕获输入（闪记、快速笔记或手动加入收件箱）。
type CaptureReq struct {
	Selection       string     `json:"selection,omitempty"`
	SourceUpdatedAt *time.Time `json:"source_updated_at,omitempty"`
	CaptureID       string     `json:"capture_id,omitempty"`
	Mode            string     `json:"mode,omitempty"` // flash | quick_note | manual
	CapturedDate    string     `json:"captured_date,omitempty"`
	Source          string     `json:"source,omitempty"`
	SourceURL       string     `json:"source_url,omitempty"`
	SourceTitle     string     `json:"source_title,omitempty"`
	Title           string     `json:"title,omitempty"`
	Content         string     `json:"content,omitempty"`
	// 手动加入收件箱时指定已有笔记或锚点。
	NoteID   string `json:"note_id,omitempty"`
	AnchorID string `json:"anchor_id,omitempty"`
}

// OrganizeReq 描述对收件箱条目执行整理动作的请求。
type OrganizeReq struct {
	Tags            []string   `json:"tags,omitempty"`
	SourceUpdatedAt *time.Time `json:"source_updated_at,omitempty"`
	TargetUpdatedAt *time.Time `json:"target_updated_at,omitempty"`
	ReopenEpoch     *int64     `json:"reopen_epoch,omitempty"`
	ActionKind      string     `json:"action_kind"` // extract | move | append | done | archive | reopen
	TargetNoteID    string     `json:"target_note_id,omitempty"`
	TargetTitle     string     `json:"target_title,omitempty"`
	ParentID        string     `json:"parent_id,omitempty"`
	// Append 时可选：仅追加默认保持 pending，传 Complete=true 则“追加并完成整理”。
	Complete bool `json:"complete,omitempty"`
}

// OrganizeRes 返回整理动作结果与可选新建/更新的目标笔记 ID。
type OrganizeRes struct {
	Versions     map[string]time.Time `json:"versions,omitempty"`
	Capture      CaptureItem          `json:"capture"`
	Action       CaptureAction        `json:"action"`
	TargetNoteID string               `json:"target_note_id,omitempty"`
}

// ResolvedReference 描述按锚点或页面解析出的实时引用状态（逐跳核权、防循环）。
type ResolvedReference struct {
	UpdatedAt      *time.Time `json:"updated_at,omitempty"`
	AIExcluded     bool       `json:"ai_excluded,omitempty"`
	Status         string     `json:"status"` // ok | locked | deleted | missing | cycle | pending_sync
	NoteID         string     `json:"note_id,omitempty"`
	NoteTitle      string     `json:"note_title,omitempty"`
	AnchorID       string     `json:"anchor_id,omitempty"`
	ParagraphIndex int        `json:"paragraph_index,omitempty"`
	Content        string     `json:"content,omitempty"`
}

// 收件箱条目与整理动作的本地仓储。

// GetCapture 接收字符串标识，返回条目或不存在、查询错误。单条读取无需额外锁。
func (s *Store) GetCapture(id string) (*CaptureItem, error) {
	var c CaptureItem
	err := s.db.QueryRow(`
		SELECT id, request_hash, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at
		FROM notes_captures WHERE id=?`, id).
		Scan(&c.ID, &c.RequestHash, &c.NoteID, &c.AnchorID, &c.CapturedDate, &c.Source, &c.SourceURL, &c.SourceTitle, &c.Status, &c.ReopenEpoch, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableErr(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	c.CreatedAt = c.CreatedAt.UTC()
	c.UpdatedAt = c.UpdatedAt.UTC()
	return &c, nil
}

// ListAllCapturesForSync 无参数，按稳定顺序返回同步条目或查询错误。只读，不包含预览。
func (s *Store) ListAllCapturesForSync() ([]CaptureItem, error) {
	rows, err := s.db.Query(`
		SELECT id, request_hash, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at
		FROM notes_captures ORDER BY created_at ASC, id ASC`)
	if isMissingTableErr(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaptureItem
	for rows.Next() {
		var c CaptureItem
		if err := rows.Scan(&c.ID, &c.RequestHash, &c.NoteID, &c.AnchorID, &c.CapturedDate, &c.Source, &c.SourceURL, &c.SourceTitle, &c.Status, &c.ReopenEpoch, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.CreatedAt = c.CreatedAt.UTC()
		c.UpdatedAt = c.UpdatedAt.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

// ListCaptures 接收状态、来源字符串与整数上限，返回关联预览列表及查询错误。独立只读，无需写锁。
func (s *Store) ListCaptures(statusFilter, sourceFilter string, limit int) ([]CaptureItem, error) {
	return s.listCaptures(statusFilter, sourceFilter, "", limit, 0)
}

// listCaptures 接收状态、来源和采集日期字符串及整数分页参数，先筛选再翻页，返回可见条目或数据库错误。
func (s *Store) listCaptures(statusFilter, sourceFilter, date string, limit, offset int) ([]CaptureItem, error) {
	if limit <= 0 {
		limit = 100
	}
	where := `1=1`
	var args []any
	if statusFilter != "" && statusFilter != "all" {
		where += ` AND status=?`
		args = append(args, statusFilter)
	}
	if sourceFilter != "" && sourceFilter != "all" {
		where += ` AND source=?`
		args = append(args, sourceFilter)
	}
	if date != "" {
		where += " AND captured_date=?"
		args = append(args, date)
	}
	args = append(args, limit, offset)
	rows, err := s.db.Query(`
		SELECT id, request_hash, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at
		FROM notes_captures WHERE `+where+` ORDER BY captured_date DESC, created_at DESC, id DESC LIMIT ? OFFSET ?`, args...)
	if isMissingTableErr(err) {
		return []CaptureItem{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CaptureItem{}
	for rows.Next() {
		var c CaptureItem
		if err := rows.Scan(&c.ID, &c.RequestHash, &c.NoteID, &c.AnchorID, &c.CapturedDate, &c.Source, &c.SourceURL, &c.SourceTitle, &c.Status, &c.ReopenEpoch, &c.CreatedAt, &c.UpdatedAt); err != nil {
			_ = rows.Close()
			return nil, err
		}
		c.CreatedAt = c.CreatedAt.UTC()
		c.UpdatedAt = c.UpdatedAt.UTC()
		out = append(out, c)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	// 先关闭主结果集再查询关联笔记与动作，避免 SQLite 单连接池下嵌套查询死锁。
	for i := range out {
		c := &out[i]
		// 仅解析明确指向的内容，锚点被删时绝不回退到每日笔记内其他闪记。
		ref := s.ResolveReference(context.Background(), c.AnchorID, c.NoteID, nil)
		c.ReferenceStatus = ref.Status
		if ref.Status != "ok" {
			c.Locked = ref.Status == "locked"
			c.SourceTitle, c.SourceURL = "", ""
			continue
		}
		c.NoteID, c.NoteTitle, c.SourceUpdatedAt, c.AIExcluded = ref.NoteID, ref.NoteTitle, ref.UpdatedAt, ref.AIExcluded
		c.Snippet = truncateRunes(plainMarkdown(StripAnchors(ref.Content)), 160)
		if acts, aerr := s.ListCaptureActions(c.ID); aerr == nil {
			c.Actions = acts
		}
	}
	return out, nil
}

// InsertCapture 接收条目值，返回已保存条目或唯一键错误。在调用者事务中记录同步变更。
func (s *Store) InsertCapture(c CaptureItem) (*CaptureItem, error) {
	now := time.Now().UTC()
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.Status == "" {
		c.Status = "pending"
	}
	if c.Source == "" {
		c.Source = "manual"
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	_, err := s.db.Exec(`
		INSERT INTO notes_captures (id, request_hash, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.RequestHash, c.NoteID, c.AnchorID, c.CapturedDate, c.Source, c.SourceURL, c.SourceTitle, c.Status, c.ReopenEpoch, c.CreatedAt, c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "capture", c.ID, false)
	return &c, nil
}

// UpdateCaptureStatus 接收条目标识、状态和整数代次，返回更新条目或写入错误，调用者持有捕获事务。
func (s *Store) UpdateCaptureStatus(id, status string, reopenEpoch int64) (*CaptureItem, error) {
	cur, err := s.GetCapture(id)
	if err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	cur.Status = status
	cur.ReopenEpoch = reopenEpoch
	cur.UpdatedAt = now
	if _, err := s.db.Exec(`UPDATE notes_captures SET status=?, reopen_epoch=?, updated_at=? WHERE id=?`, status, reopenEpoch, now, id); err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "capture", id, false)
	return cur, nil
}

// SyncUpsertCapture 合入远端收件箱条目：高 reopen_epoch 优先；同代次下已完成状态优先于待整理。
// 严禁调用 RecordSyncChange。
func (s *Store) SyncUpsertCapture(c CaptureItem) error {
	if cur, err := s.GetCapture(c.ID); err == nil && cur != nil {
		if c.ReopenEpoch < cur.ReopenEpoch {
			return nil
		}
		if c.ReopenEpoch == cur.ReopenEpoch && cur.Status != "pending" && c.Status == "pending" {
			c.Status = cur.Status
		}
	}
	_, err := s.remoteExec(`
		INSERT INTO notes_captures (id, request_hash, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			request_hash=COALESCE(NULLIF(excluded.request_hash, ''), notes_captures.request_hash),
			note_id=excluded.note_id, anchor_id=excluded.anchor_id, captured_date=excluded.captured_date,
			source=excluded.source, source_url=excluded.source_url, source_title=excluded.source_title,
			status=excluded.status, reopen_epoch=excluded.reopen_epoch, updated_at=excluded.updated_at`,
		c.ID, c.RequestHash, c.NoteID, c.AnchorID, c.CapturedDate, c.Source, c.SourceURL, c.SourceTitle, c.Status, c.ReopenEpoch, c.CreatedAt.UTC(), c.UpdatedAt.UTC(),
	)
	return err
}

// SyncDeleteCapture 按字符串标识应用远端删除，返回写入错误。单条语句原子执行且不回发。
func (s *Store) SyncDeleteCapture(id string) error {
	_, err := s.remoteExec(`DELETE FROM notes_captures WHERE id=?`, id)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

// ListCaptureActions 按条目标识字符串读取动作，返回结果与查询错误，无需额外锁。
func (s *Store) ListCaptureActions(captureID string) ([]CaptureAction, error) {
	rows, err := s.db.Query(`
		SELECT id, capture_id, reopen_epoch, action_kind, target_note_id, target_anchor_id, result_summary, undone, created_at, updated_at
		FROM notes_actions WHERE capture_id=? ORDER BY created_at DESC, id ASC`, captureID)
	if isMissingTableErr(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaptureAction
	for rows.Next() {
		var a CaptureAction
		var undone int
		if err := rows.Scan(&a.ID, &a.CaptureID, &a.ReopenEpoch, &a.ActionKind, &a.TargetNoteID, &a.TargetAnchorID, &a.ResultSummary, &undone, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Undone = undone != 0
		a.CreatedAt = a.CreatedAt.UTC()
		a.UpdatedAt = a.UpdatedAt.UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

// ListAllCaptureActionsForSync 无参数，返回全部动作或查询错误，只读不加写锁。
func (s *Store) ListAllCaptureActionsForSync() ([]CaptureAction, error) {
	rows, err := s.db.Query(`
		SELECT id, capture_id, reopen_epoch, action_kind, target_note_id, target_anchor_id, result_summary, undone, created_at, updated_at
		FROM notes_actions ORDER BY created_at ASC, id ASC`)
	if isMissingTableErr(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CaptureAction
	for rows.Next() {
		var a CaptureAction
		var undone int
		if err := rows.Scan(&a.ID, &a.CaptureID, &a.ReopenEpoch, &a.ActionKind, &a.TargetNoteID, &a.TargetAnchorID, &a.ResultSummary, &undone, &a.CreatedAt, &a.UpdatedAt); err != nil {
			return nil, err
		}
		a.Undone = undone != 0
		a.CreatedAt = a.CreatedAt.UTC()
		a.UpdatedAt = a.UpdatedAt.UTC()
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetCaptureActionForSync 按字符串标识查询动作，返回动作或不存在、查询错误。重放时复用外层事务。
func (s *Store) GetCaptureActionForSync(id string) (*CaptureAction, error) {
	var a CaptureAction
	var undone int
	err := s.db.QueryRow(`
		SELECT id, capture_id, reopen_epoch, action_kind, target_note_id, target_anchor_id, result_summary, undone, created_at, updated_at
		FROM notes_actions WHERE id=?`, id).
		Scan(&a.ID, &a.CaptureID, &a.ReopenEpoch, &a.ActionKind, &a.TargetNoteID, &a.TargetAnchorID, &a.ResultSummary, &undone, &a.CreatedAt, &a.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableErr(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	a.Undone = undone != 0
	a.CreatedAt = a.CreatedAt.UTC()
	a.UpdatedAt = a.UpdatedAt.UTC()
	return &a, nil
}

// SaveCaptureAction 接收整理动作值，按确定性键保存，返回动作或写入错误，与正文共用外层事务。
func (s *Store) SaveCaptureAction(a CaptureAction) (*CaptureAction, error) {
	now := time.Now().UTC()
	if a.CreatedAt.IsZero() {
		a.CreatedAt = now
	}
	a.UpdatedAt = now
	_, err := s.db.Exec(`
		INSERT INTO notes_actions (id, capture_id, reopen_epoch, action_kind, target_note_id, target_anchor_id, result_summary, undone, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			target_note_id=excluded.target_note_id, target_anchor_id=excluded.target_anchor_id,
			result_summary=excluded.result_summary, undone=excluded.undone, updated_at=excluded.updated_at`,
		a.ID, a.CaptureID, a.ReopenEpoch, a.ActionKind, a.TargetNoteID, a.TargetAnchorID, a.ResultSummary, boolToInt(a.Undone), a.CreatedAt, a.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "capture_action", a.ID, false)
	return &a, nil
}

// SyncUpsertCaptureAction 严禁调用 RecordSyncChange。
func (s *Store) SyncUpsertCaptureAction(a CaptureAction) error {
	_, err := s.remoteExec(`
		INSERT INTO notes_actions (id, capture_id, reopen_epoch, action_kind, target_note_id, target_anchor_id, result_summary, undone, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			capture_id=excluded.capture_id, reopen_epoch=excluded.reopen_epoch, action_kind=excluded.action_kind,
			target_note_id=excluded.target_note_id, target_anchor_id=excluded.target_anchor_id,
			result_summary=excluded.result_summary, undone=excluded.undone, updated_at=excluded.updated_at`,
		a.ID, a.CaptureID, a.ReopenEpoch, a.ActionKind, a.TargetNoteID, a.TargetAnchorID, a.ResultSummary, boolToInt(a.Undone), a.CreatedAt.UTC(), a.UpdatedAt.UTC(),
	)
	return err
}

// SyncDeleteCaptureAction 按标识字符串移除远端动作，返回写入错误，单语句原子且不回发。
func (s *Store) SyncDeleteCaptureAction(id string) error {
	_, err := s.remoteExec(`DELETE FROM notes_actions WHERE id=?`, id)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

// 收件箱 HTTP 入口。

// handleListCaptures 接收响应写入器和查询请求，输出分页 JSON，读取失败返回服务器错误。
func (m *Module) handleListCaptures(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	source := r.URL.Query().Get("source")
	offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
	list, err := m.st.listCaptures(status, source, r.URL.Query().Get("date"), 100, max(0, offset))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
}

// handleCreateCapture 接收响应写入器与捕获请求，返回条目 JSON，参数或事务失败返回错误响应。
func (m *Module) handleCreateCapture(w http.ResponseWriter, r *http.Request) {
	var req CaptureReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if req.CaptureID == "" {
		req.CaptureID = r.Header.Get("Idempotency-Key")
	}
	item, err := m.capture(r, req, "")
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, item)
}

// handleOrganizeCapture 接收响应写入器及整理请求，输出动作 JSON，条目失效或校验失败返回错误响应。
func (m *Module) handleOrganizeCapture(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var req OrganizeReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := m.OrganizeCapture(id, req)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

// handleResolveReference 接收响应写入器及定位请求，输出一跳解析结果，失效或受限仅返回状态。
func (m *Module) handleResolveReference(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var visited []string
	if raw := strings.TrimSpace(q.Get("visited")); raw != "" {
		visited = strings.Split(raw, ",")
	}
	res := m.st.ResolveReference(r.Context(), q.Get("anchor_id"), q.Get("note_id"), visited)
	httpx.WriteJSON(w, http.StatusOK, res)
}
