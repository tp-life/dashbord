package notes

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

// CaptureItem 表示收件箱中的一条待整理或已整理记录（不存第二份原文，仅指向页面或段落锚点）。
type CaptureItem struct {
	ID           string          `json:"id"`
	NoteID       string          `json:"note_id"`
	AnchorID     string          `json:"anchor_id,omitempty"`
	CapturedDate string          `json:"captured_date,omitempty"`
	Source       string          `json:"source"`
	SourceURL    string          `json:"source_url,omitempty"`
	SourceTitle  string          `json:"source_title,omitempty"`
	Status       string          `json:"status"` // pending | done | archived
	ReopenEpoch  int64           `json:"reopen_epoch"`
	CreatedAt    time.Time       `json:"created_at"`
	UpdatedAt    time.Time       `json:"updated_at"`
	// 以下字段由查询时动态投影，不落库也不入同步载荷。
	NoteTitle string          `json:"note_title,omitempty"`
	Snippet   string          `json:"snippet,omitempty"`
	Locked    bool            `json:"locked,omitempty"`
	Actions   []CaptureAction `json:"actions,omitempty"`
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
	CaptureID    string `json:"capture_id,omitempty"`
	Mode         string `json:"mode,omitempty"` // flash | quick_note | manual
	CapturedDate string `json:"captured_date,omitempty"`
	Source       string `json:"source,omitempty"`
	SourceURL    string `json:"source_url,omitempty"`
	SourceTitle  string `json:"source_title,omitempty"`
	Title        string `json:"title,omitempty"`
	Content      string `json:"content,omitempty"`
	// 手动加入收件箱时指定已有笔记或锚点。
	NoteID   string `json:"note_id,omitempty"`
	AnchorID string `json:"anchor_id,omitempty"`
}

// OrganizeReq 描述对收件箱条目执行整理动作的请求。
type OrganizeReq struct {
	ActionKind   string `json:"action_kind"` // extract | move | append | done | archive | reopen
	TargetNoteID string `json:"target_note_id,omitempty"`
	TargetTitle  string `json:"target_title,omitempty"`
	ParentID     string `json:"parent_id,omitempty"`
	// Append 时可选：仅追加默认保持 pending，传 Complete=true 则“追加并完成整理”。
	Complete bool `json:"complete,omitempty"`
}

// OrganizeRes 返回整理动作结果与可选新建/更新的目标笔记 ID。
type OrganizeRes struct {
	Capture      CaptureItem   `json:"capture"`
	Action       CaptureAction `json:"action"`
	TargetNoteID string        `json:"target_note_id,omitempty"`
}

// ResolvedReference 描述按锚点或页面解析出的实时引用状态（逐跳核权、防循环）。
type ResolvedReference struct {
	Status         string `json:"status"` // ok | locked | deleted | missing | cycle | pending_sync
	NoteID         string `json:"note_id,omitempty"`
	NoteTitle      string `json:"note_title,omitempty"`
	AnchorID       string `json:"anchor_id,omitempty"`
	ParagraphIndex int    `json:"paragraph_index,omitempty"`
	Content        string `json:"content,omitempty"`
}

// ---------------------------------------------------------------- Store methods for captures & actions

func (s *Store) GetCapture(id string) (*CaptureItem, error) {
	var c CaptureItem
	err := s.db.QueryRow(`
		SELECT id, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at
		FROM notes_captures WHERE id=?`, id).
		Scan(&c.ID, &c.NoteID, &c.AnchorID, &c.CapturedDate, &c.Source, &c.SourceURL, &c.SourceTitle, &c.Status, &c.ReopenEpoch, &c.CreatedAt, &c.UpdatedAt)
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

func (s *Store) ListAllCapturesForSync() ([]CaptureItem, error) {
	rows, err := s.db.Query(`
		SELECT id, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at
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
		if err := rows.Scan(&c.ID, &c.NoteID, &c.AnchorID, &c.CapturedDate, &c.Source, &c.SourceURL, &c.SourceTitle, &c.Status, &c.ReopenEpoch, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		c.CreatedAt = c.CreatedAt.UTC()
		c.UpdatedAt = c.UpdatedAt.UTC()
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Store) ListCaptures(statusFilter, sourceFilter string, limit int) ([]CaptureItem, error) {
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
	args = append(args, limit)
	rows, err := s.db.Query(`
		SELECT id, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at
		FROM notes_captures WHERE `+where+` ORDER BY captured_date DESC, created_at DESC LIMIT ?`, args...)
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
		if err := rows.Scan(&c.ID, &c.NoteID, &c.AnchorID, &c.CapturedDate, &c.Source, &c.SourceURL, &c.SourceTitle, &c.Status, &c.ReopenEpoch, &c.CreatedAt, &c.UpdatedAt); err != nil {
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
		if n, nerr := s.GetNote(c.NoteID); nerr == nil && n != nil {
			c.NoteTitle = n.Title
			c.Locked = n.Locked
			if !n.Locked {
				if c.AnchorID != "" {
					if sp, ok := ExtractAnchoredBlock(n.Content, c.AnchorID); ok {
						c.Snippet = truncateRunes(plainMarkdown(sp.Text), 160)
					}
				}
				if c.Snippet == "" {
					c.Snippet = NoteExcerpt(n.Content)
				}
			}
		}
		if acts, aerr := s.ListCaptureActions(c.ID); aerr == nil {
			c.Actions = acts
		}
	}
	return out, nil
}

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
		INSERT INTO notes_captures (id, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.NoteID, c.AnchorID, c.CapturedDate, c.Source, c.SourceURL, c.SourceTitle, c.Status, c.ReopenEpoch, c.CreatedAt, c.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "capture", c.ID, false)
	return &c, nil
}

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
	_, err := s.db.Exec(`
		INSERT INTO notes_captures (id, note_id, anchor_id, captured_date, source, source_url, source_title, status, reopen_epoch, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			note_id=excluded.note_id, anchor_id=excluded.anchor_id, captured_date=excluded.captured_date,
			source=excluded.source, source_url=excluded.source_url, source_title=excluded.source_title,
			status=excluded.status, reopen_epoch=excluded.reopen_epoch, updated_at=excluded.updated_at`,
		c.ID, c.NoteID, c.AnchorID, c.CapturedDate, c.Source, c.SourceURL, c.SourceTitle, c.Status, c.ReopenEpoch, c.CreatedAt.UTC(), c.UpdatedAt.UTC(),
	)
	return err
}

func (s *Store) SyncDeleteCapture(id string) error {
	_, err := s.db.Exec(`DELETE FROM notes_captures WHERE id=?`, id)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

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
	_, err := s.db.Exec(`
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

func (s *Store) SyncDeleteCaptureAction(id string) error {
	_, err := s.db.Exec(`DELETE FROM notes_actions WHERE id=?`, id)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

// ---------------------------------------------------------------- Use cases: Capture / Organize / ResolveReference

// Capture 创建可重放的闪记、快速笔记或手动收件箱条目：
// - 相同 capture_id 重复发送幂等返回原条目；
// - 闪记模式按 captured_date 写入当日每日笔记并附加受控段落锚点，同日多条闪记可独立整理。
func (m *Module) Capture(req CaptureReq) (*CaptureItem, error) {
	capID := strings.TrimSpace(req.CaptureID)
	if capID == "" {
		capID = uuid.NewString()
	}
	if existing, err := m.st.GetCapture(capID); err == nil && existing != nil {
		return existing, nil
	}

	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		mode = "flash"
	}
	dateStr := strings.TrimSpace(req.CapturedDate)
	if dateStr == "" {
		dateStr = time.Now().Format("2006-01-02")
	}
	source := strings.TrimSpace(req.Source)
	if source == "" {
		source = mode
	}

	switch mode {
	case "manual":
		noteID := strings.TrimSpace(req.NoteID)
		if noteID == "" {
			return nil, errors.New("手动加入收件箱必须提供 note_id")
		}
		if _, err := m.st.GetNote(noteID); err != nil {
			return nil, err
		}
		return m.st.InsertCapture(CaptureItem{
			ID:           capID,
			NoteID:       noteID,
			AnchorID:     strings.TrimSpace(req.AnchorID),
			CapturedDate: dateStr,
			Source:       "manual",
			SourceURL:    strings.TrimSpace(req.SourceURL),
			SourceTitle:  strings.TrimSpace(req.SourceTitle),
			Status:       "pending",
		})
	case "quick_note":
		title := strings.TrimSpace(req.Title)
		if title == "" {
			title = "快速笔记"
		}
		created, err := m.st.CreateNote(Note{
			Title:   title,
			Icon:    "📝",
			Content: req.Content,
		})
		if err != nil {
			return nil, err
		}
		item, err := m.st.InsertCapture(CaptureItem{
			ID:           capID,
			NoteID:       created.ID,
			CapturedDate: dateStr,
			Source:       source,
			SourceURL:    strings.TrimSpace(req.SourceURL),
			SourceTitle:  title,
			Status:       "pending",
		})
		if err != nil {
			return nil, err
		}
		m.changed(created.ID)
		return item, nil
	default: // flash -> 追加到采集当天的每日笔记，附带受控段落锚点
		body := strings.TrimSpace(req.Content)
		if body == "" {
			return nil, errors.New("闪记内容不能为空")
		}
		anchorID := SyncDeterministicUUID5("note-capture-anchor", capID)
		anchorID = "anc_" + strings.ReplaceAll(anchorID, "-", "")[:16]
		marked := FormatAnchorMarker(anchorID) + "\n" + body
		f := FlashNote{
			Date:     dateStr,
			Title:    strings.TrimSpace(req.SourceTitle),
			URL:      strings.TrimSpace(req.SourceURL),
			Markdown: marked,
		}
		dailyNote, err := m.AppendFlashNote(nil, &f)
		if err != nil {
			return nil, err
		}
		item, err := m.st.InsertCapture(CaptureItem{
			ID:           capID,
			NoteID:       dailyNote.ID,
			AnchorID:     anchorID,
			CapturedDate: dateStr,
			Source:       source,
			SourceURL:    strings.TrimSpace(req.SourceURL),
			SourceTitle:  strings.TrimSpace(req.SourceTitle),
			Status:       "pending",
		})
		if err != nil {
			return nil, err
		}
		m.changed(dailyNote.ID)
		return item, nil
	}
}

// OrganizeCapture 对收件箱条目执行提取、移动、追加、完成、归档或重新入箱操作。
func (m *Module) OrganizeCapture(captureID string, req OrganizeReq) (*OrganizeRes, error) {
	capItem, err := m.st.GetCapture(captureID)
	if err != nil {
		return nil, err
	}
	kind := strings.ToLower(strings.TrimSpace(req.ActionKind))
	if kind == "" {
		return nil, errors.New("缺少 action_kind")
	}

	// reopen：撤销整理并推进 reopen_epoch，保留既有产物与来源。
	if kind == "reopen" {
		nextEpoch := capItem.ReopenEpoch + 1
		updated, err := m.st.UpdateCaptureStatus(capItem.ID, "pending", nextEpoch)
		if err != nil {
			return nil, err
		}
		actID := CaptureActionEntityID(capItem.ID, nextEpoch, "reopen", "")
		act, err := m.st.SaveCaptureAction(CaptureAction{
			ID:            actID,
			CaptureID:     capItem.ID,
			ReopenEpoch:   nextEpoch,
			ActionKind:    "reopen",
			ResultSummary: "重新放入收件箱",
		})
		if err != nil {
			return nil, err
		}
		m.changed(capItem.NoteID)
		return &OrganizeRes{Capture: *updated, Action: *act}, nil
	}

	if kind == "done" || kind == "archive" {
		status := "done"
		summary := "标记为已整理"
		if kind == "archive" {
			status = "archived"
			summary = "已归档"
		}
		updated, err := m.st.UpdateCaptureStatus(capItem.ID, status, capItem.ReopenEpoch)
		if err != nil {
			return nil, err
		}
		actID := CaptureActionEntityID(capItem.ID, capItem.ReopenEpoch, kind, "")
		act, err := m.st.SaveCaptureAction(CaptureAction{
			ID:            actID,
			CaptureID:     capItem.ID,
			ReopenEpoch:   capItem.ReopenEpoch,
			ActionKind:    kind,
			ResultSummary: summary,
		})
		if err != nil {
			return nil, err
		}
		m.changed(capItem.NoteID)
		return &OrganizeRes{Capture: *updated, Action: *act}, nil
	}

	// 以下动作（extract / move / append）需要读取来源笔记正文并校验保护边界。
	srcNote, err := m.st.GetNote(capItem.NoteID)
	if err != nil {
		return nil, err
	}
	srcProt, _ := m.st.NoteProtection(srcNote.ID)
	if srcProt.EffectiveLocked {
		return nil, errors.New("受保护（已加锁）来源禁止直接向未加密目标提取或移动")
	}

	excerptText := srcNote.Content
	if capItem.AnchorID != "" {
		sp, ok := ExtractAnchoredBlock(srcNote.Content, capItem.AnchorID)
		if !ok {
			return nil, errors.New("未找到对应的闪记段落锚点，可能已被手动删除")
		}
		excerptText = sp.Text
	}
	cleanText := StripAnchors(excerptText)

	switch kind {
	case "extract":
		// 默认提取保留原文；目标页面 ID 确定性派生，确保双端同目标提取收敛为同一篇。
		targetTitle := strings.TrimSpace(req.TargetTitle)
		if targetTitle == "" {
			targetTitle = capItem.SourceTitle
		}
		if targetTitle == "" {
			targetTitle = "整理自收件箱"
		}
		intent := strings.TrimSpace(req.ParentID) + "|" + targetTitle
		targetID := DeterministicExtractNoteID(capItem.ID, capItem.ReopenEpoch, intent)
		newAnchor := NewAnchorID()
		sourceRef := fmt.Sprintf("> 出处：[[%s]]", srcNote.ID)
		targetBody := fmt.Sprintf("%s\n\n%s\n%s\n", sourceRef, FormatAnchorMarker(newAnchor), cleanText)

		if _, gerr := m.st.GetNote(targetID); gerr != nil {
			// 使用确定性 ID 建篇（继承来源 AI 排除策略）。
			created, cerr := m.st.CreateNoteWithID(Note{
				ID:        targetID,
				ParentID:  strings.TrimSpace(req.ParentID),
				Title:     targetTitle,
				Content:   targetBody,
				AIExclude: srcProt.EffectiveAIExclude,
			})
			if cerr != nil {
				return nil, cerr
			}
			targetID = created.ID
		}
		updated, err := m.st.UpdateCaptureStatus(capItem.ID, "done", capItem.ReopenEpoch)
		if err != nil {
			return nil, err
		}
		actID := CaptureActionEntityID(capItem.ID, capItem.ReopenEpoch, "extract", targetID)
		act, err := m.st.SaveCaptureAction(CaptureAction{
			ID:             actID,
			CaptureID:      capItem.ID,
			ReopenEpoch:    capItem.ReopenEpoch,
			ActionKind:     "extract",
			TargetNoteID:   targetID,
			TargetAnchorID: newAnchor,
			ResultSummary:  "已提取为新笔记：" + targetTitle,
		})
		if err != nil {
			return nil, err
		}
		m.changed(targetID)
		return &OrganizeRes{Capture: *updated, Action: *act, TargetNoteID: targetID}, nil

	case "move":
		// 显式移动：新篇保留原段落锚点（跨篇移动保留身份），原位替换为指向新篇的链接。
		targetTitle := strings.TrimSpace(req.TargetTitle)
		if targetTitle == "" {
			targetTitle = "移动自收件箱"
		}
		keepAnchor := capItem.AnchorID
		if keepAnchor == "" {
			keepAnchor = NewAnchorID()
		}
		targetBody := fmt.Sprintf("%s\n%s\n", FormatAnchorMarker(keepAnchor), cleanText)
		created, cerr := m.st.CreateNote(Note{
			ParentID:  strings.TrimSpace(req.ParentID),
			Title:     targetTitle,
			Content:   targetBody,
			AIExclude: srcProt.EffectiveAIExclude,
		})
		if cerr != nil {
			return nil, cerr
		}
		if capItem.AnchorID != "" {
			if replaced, ok := ReplaceAnchoredBlock(srcNote.Content, capItem.AnchorID, fmt.Sprintf("> 已移动至 [[%s|%s]]", created.ID, targetTitle)); ok {
				_, _, _ = m.st.SaveNoteRevision(srcNote.ID, srcNote.Title, srcNote.Icon, srcNote.Content, nil, "external", "移动段落前快照")
				_, _ = m.st.UpdateNote(srcNote.ID, NotePatch{Content: &replaced})
			}
		}
		updated, err := m.st.UpdateCaptureStatus(capItem.ID, "done", capItem.ReopenEpoch)
		if err != nil {
			return nil, err
		}
		actID := CaptureActionEntityID(capItem.ID, capItem.ReopenEpoch, "move", created.ID)
		act, err := m.st.SaveCaptureAction(CaptureAction{
			ID:             actID,
			CaptureID:      capItem.ID,
			ReopenEpoch:    capItem.ReopenEpoch,
			ActionKind:     "move",
			TargetNoteID:   created.ID,
			TargetAnchorID: keepAnchor,
			ResultSummary:  "已移动至新笔记：" + targetTitle,
		})
		if err != nil {
			return nil, err
		}
		m.changed(srcNote.ID)
		m.changed(created.ID)
		return &OrganizeRes{Capture: *updated, Action: *act, TargetNoteID: created.ID}, nil

	case "append":
		targetID := strings.TrimSpace(req.TargetNoteID)
		if targetID == "" {
			return nil, errors.New("追加操作必须指定 target_note_id")
		}
		targetProt, perr := m.st.NoteProtection(targetID)
		if perr != nil {
			return nil, errors.New("目标笔记不存在")
		}
		if targetProt.EffectiveLocked {
			return nil, errors.New("目标笔记已加锁，无法直接追加")
		}
		if srcProt.EffectiveAIExclude && !targetProt.EffectiveAIExclude {
			return nil, errors.New("来源已开启 AI 排除，不能直接追加到未排除的普通笔记")
		}
		appendBlock := fmt.Sprintf("> 出处：[[%s]]\n\n%s", srcNote.ID, cleanText)
		if _, err := m.Append(nil, targetID, appendBlock); err != nil {
			return nil, err
		}
		nextStatus := capItem.Status
		if req.Complete {
			nextStatus = "done"
		}
		updated, err := m.st.UpdateCaptureStatus(capItem.ID, nextStatus, capItem.ReopenEpoch)
		if err != nil {
			return nil, err
		}
		actID := CaptureActionEntityID(capItem.ID, capItem.ReopenEpoch, "append", targetID)
		act, err := m.st.SaveCaptureAction(CaptureAction{
			ID:            actID,
			CaptureID:     capItem.ID,
			ReopenEpoch:   capItem.ReopenEpoch,
			ActionKind:    "append",
			TargetNoteID:  targetID,
			ResultSummary: "已追加到目标笔记",
		})
		if err != nil {
			return nil, err
		}
		m.changed(targetID)
		return &OrganizeRes{Capture: *updated, Action: *act, TargetNoteID: targetID}, nil

	default:
		return nil, errors.New("不支持的整理动作：" + kind)
	}
}

// ResolveReference 按稳定锚点（或页面 ID）解析实时引用：
// - 跨篇移动后自动按锚点全库定位最新页面；
// - 遵循来源锁定、回收站、删除、循环检测规则，绝不泄露加密或隐藏内容。
func (s *Store) ResolveReference(_ context.Context, anchorID, hintNoteID string, visited []string) ResolvedReference {
	anchorID = strings.TrimSpace(anchorID)
	hintNoteID = strings.TrimSpace(hintNoteID)
	for _, v := range visited {
		if (anchorID != "" && v == anchorID) || (hintNoteID != "" && v == hintNoteID) {
			return ResolvedReference{Status: "cycle", NoteID: hintNoteID, AnchorID: anchorID}
		}
	}
	if len(visited) >= 6 {
		return ResolvedReference{Status: "cycle", NoteID: hintNoteID, AnchorID: anchorID}
	}

	// 1. 优先检查提示页面
	if hintNoteID != "" {
		if n, err := s.GetNote(hintNoteID); err == nil && n != nil {
			if n.DeletedAt != nil {
				return ResolvedReference{Status: "deleted", NoteID: n.ID, AnchorID: anchorID}
			}
			if prot, _ := s.NoteProtection(n.ID); prot.EffectiveLocked {
				return ResolvedReference{Status: "locked", NoteID: n.ID, AnchorID: anchorID}
			}
			if anchorID == "" {
				return ResolvedReference{Status: "ok", NoteID: n.ID, NoteTitle: n.Title, Content: n.Content}
			}
			if sp, ok := ExtractAnchoredBlock(n.Content, anchorID); ok {
				return ResolvedReference{
					Status:         "ok",
					NoteID:         n.ID,
					NoteTitle:      n.Title,
					AnchorID:       anchorID,
					ParagraphIndex: sp.ParagraphIndex,
					Content:        sp.Text,
				}
			}
		}
	}

	// 2. 若提示页面不含该锚点（例如跨篇移动后），全库按锚点标记重新定位。
	if anchorID != "" {
		marker := FormatAnchorMarker(anchorID)
		matches, err := s.ScanNoteContent(marker, true)
		if err == nil {
			for _, m := range matches {
				n, gerr := s.GetNote(m.ID)
				if gerr != nil {
					continue
				}
				if n.DeletedAt != nil {
					return ResolvedReference{Status: "deleted", NoteID: n.ID, AnchorID: anchorID}
				}
				if prot, _ := s.NoteProtection(n.ID); prot.EffectiveLocked {
					return ResolvedReference{Status: "locked", NoteID: n.ID, AnchorID: anchorID}
				}
				if sp, ok := ExtractAnchoredBlock(n.Content, anchorID); ok {
					return ResolvedReference{
						Status:         "ok",
						NoteID:         n.ID,
						NoteTitle:      n.Title,
						AnchorID:       anchorID,
						ParagraphIndex: sp.ParagraphIndex,
						Content:        sp.Text,
					}
				}
			}
		}
	}
	return ResolvedReference{Status: "missing", NoteID: hintNoteID, AnchorID: anchorID}
}

// ---------------------------------------------------------------- HTTP handlers (Phase 4)

func (m *Module) handleListCaptures(w http.ResponseWriter, r *http.Request) {
	status := r.URL.Query().Get("status")
	source := r.URL.Query().Get("source")
	list, err := m.st.ListCaptures(status, source, 100)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (m *Module) handleCreateCapture(w http.ResponseWriter, r *http.Request) {
	var req CaptureReq
	if err := decode(w, r, &req); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	item, err := m.Capture(req)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, item)
}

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

func (m *Module) handleResolveReference(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var visited []string
	if raw := strings.TrimSpace(q.Get("visited")); raw != "" {
		visited = strings.Split(raw, ",")
	}
	res := m.st.ResolveReference(r.Context(), q.Get("anchor_id"), q.Get("note_id"), visited)
	httpx.WriteJSON(w, http.StatusOK, res)
}
