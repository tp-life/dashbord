package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/httpx"
)

const (
	prefKeyReadingTracking   = "reading_tracking_enabled"
	prefKeyReadingClearEpoch = "reading_clear_epoch"
	defaultRecentLimit       = 20
	defaultFrequentLimit     = 8
)

// ReadingProgress 记录单个阅读端（浏览器配置或桌面实例）在一篇笔记上的阅读位置与访问计数。
// 更新阅读进度绝不修改 notes_pages.updated_at。
type ReadingProgress struct {
	EntityID       string    `json:"entity_id"`
	NoteID         string    `json:"note_id"`
	ClientID       string    `json:"client_id"`
	ClientLabel    string    `json:"client_label"`
	ParagraphIndex int       `json:"paragraph_index"`
	ScrollRatio    float64   `json:"scroll_ratio"`
	AnchorID       string    `json:"anchor_id,omitempty"`
	VisitCount     int       `json:"visit_count"`
	LastVisitedAt  time.Time `json:"last_visited_at"`
	ClearEpoch     int64     `json:"clear_epoch"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// SavedView 描述一条可同步的自定义智能视图（按稳定目录 ID 绑定，重命名或移动目录后仍有效）。
type SavedView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Icon      string    `json:"icon"`
	Query     string    `json:"query"`
	FolderID  string    `json:"folder_id,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	SortBy    string    `json:"sort_by"`
	SortOrder int       `json:"sort_order"`
	Builtin   bool      `json:"builtin,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// NotePref 表示 notes_prefs 中的一条便携偏好项。
type NotePref struct {
	Key       string    `json:"key"`
	Platform  string    `json:"platform"`
	ValueJSON string    `json:"value_json"`
	UpdatedAt time.Time `json:"updated_at"`
}

// QuickAccessItem 是快捷访问（继续阅读、最近访问、常用）中的单项。
type QuickAccessItem struct {
	NoteID         string    `json:"note_id"`
	Title          string    `json:"title"`
	Icon           string    `json:"icon,omitempty"`
	Locked         bool      `json:"locked"`
	ParagraphIndex int       `json:"paragraph_index"`
	ScrollRatio    float64   `json:"scroll_ratio"`
	ClientLabel    string    `json:"client_label,omitempty"`
	VisitCount     int       `json:"visit_count"`
	LastVisitedAt  time.Time `json:"last_visited_at"`
}

// QuickAccessResponse 聚合返回继续阅读、最近访问、常用及访问记录开关状态。
type QuickAccessResponse struct {
	TrackingEnabled bool              `json:"tracking_enabled"`
	ClearEpoch      int64             `json:"clear_epoch"`
	ContinueReading []QuickAccessItem `json:"continue_reading"`
	Recent          []QuickAccessItem `json:"recent"`
	Frequent        []QuickAccessItem `json:"frequent"`
}

// NoteProgressView 返回某篇笔记的本端进度与他端最新进度，供编辑器提示是否跳转。
type NoteProgressView struct {
	TrackingEnabled bool              `json:"tracking_enabled"`
	ClearEpoch      int64             `json:"clear_epoch"`
	Self            *ReadingProgress  `json:"self,omitempty"`
	Latest          *ReadingProgress  `json:"latest,omitempty"`
	Others          []ReadingProgress `json:"others,omitempty"`
}

func isMissingTableErr(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "no such table")
}

// ---------------------------------------------------------------- notes_prefs

func (s *Store) GetNotePref(key, platform string) (*NotePref, error) {
	if platform == "" {
		platform = "all"
	}
	var p NotePref
	err := s.db.QueryRow(
		`SELECT key, platform, value_json, updated_at FROM notes_prefs WHERE key=? AND platform=?`,
		key, platform,
	).Scan(&p.Key, &p.Platform, &p.ValueJSON, &p.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableErr(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	p.UpdatedAt = p.UpdatedAt.UTC()
	return &p, nil
}

func (s *Store) SetNotePref(key, platform, valueJSON string) error {
	if platform == "" {
		platform = "all"
	}
	now := time.Now().UTC()
	_, err := s.db.Exec(`
		INSERT INTO notes_prefs (key, platform, value_json, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(key, platform) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		key, platform, valueJSON, now,
	)
	if err != nil {
		return err
	}
	s.RecordSyncChange(SyncModNotes, "note_pref", NotePrefEntityID(key, platform), false)
	return nil
}

// SyncUpsertNotePref 供同步引擎/恢复写入偏好项；严禁调用 RecordSyncChange。
func (s *Store) SyncUpsertNotePref(p NotePref) error {
	if p.Platform == "" {
		p.Platform = "all"
	}
	if p.Key == prefKeyReadingClearEpoch {
		// 清除代次单调递增，避免旧设备的低代次覆盖新代次。
		cur := s.ReadingClearEpoch()
		incoming := parseInt64JSON(p.ValueJSON)
		if incoming < cur {
			return nil
		}
	}
	_, err := s.remoteExec(`
		INSERT INTO notes_prefs (key, platform, value_json, updated_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(key, platform) DO UPDATE SET value_json=excluded.value_json, updated_at=excluded.updated_at`,
		p.Key, p.Platform, p.ValueJSON, p.UpdatedAt.UTC(),
	)
	return err
}

func (s *Store) ListAllNotePrefs() ([]NotePref, error) {
	rows, err := s.db.Query(`SELECT key, platform, value_json, updated_at FROM notes_prefs ORDER BY key ASC, platform ASC`)
	if isMissingTableErr(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NotePref
	for rows.Next() {
		var p NotePref
		if err := rows.Scan(&p.Key, &p.Platform, &p.ValueJSON, &p.UpdatedAt); err != nil {
			return nil, err
		}
		p.UpdatedAt = p.UpdatedAt.UTC()
		out = append(out, p)
	}
	return out, rows.Err()
}

func parseInt64JSON(raw string) int64 {
	var n int64
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &n); err == nil {
		return n
	}
	v, _ := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	return v
}

func (s *Store) ReadingTrackingEnabled() bool {
	p, err := s.GetNotePref(prefKeyReadingTracking, "all")
	if err != nil {
		return true
	}
	var enabled bool
	if err := json.Unmarshal([]byte(p.ValueJSON), &enabled); err != nil {
		return true
	}
	return enabled
}

func (s *Store) SetReadingTrackingEnabled(enabled bool) error {
	raw := "false"
	if enabled {
		raw = "true"
	}
	return s.SetNotePref(prefKeyReadingTracking, "all", raw)
}

func (s *Store) ReadingClearEpoch() int64 {
	p, err := s.GetNotePref(prefKeyReadingClearEpoch, "all")
	if err != nil {
		return 0
	}
	return parseInt64JSON(p.ValueJSON)
}

// ---------------------------------------------------------------- notes_reading

// RecordVisitInput 描述一次页面打开或阅读进度更新请求。
type RecordVisitInput struct {
	ClientID       string  `json:"client_id"`
	ClientLabel    string  `json:"client_label,omitempty"`
	ParagraphIndex int     `json:"paragraph_index,omitempty"`
	ScrollRatio    float64 `json:"scroll_ratio,omitempty"`
	AnchorID       string  `json:"anchor_id,omitempty"`
	CountVisit     bool    `json:"count_visit,omitempty"`
	ClearEpoch     int64   `json:"clear_epoch,omitempty"`
}

// RecordReadingVisit 记录分端阅读进度与有效访问次数，绝不修改 notes_pages.updated_at。
func (s *Store) RecordReadingVisit(noteID string, in RecordVisitInput) (*ReadingProgress, error) {
	noteID = strings.TrimSpace(noteID)
	clientID := strings.TrimSpace(in.ClientID)
	if noteID == "" || clientID == "" {
		return nil, errors.New("缺少 note_id 或 client_id")
	}
	if !s.ReadingTrackingEnabled() {
		return nil, nil
	}
	curEpoch := s.ReadingClearEpoch()
	if in.ClearEpoch != curEpoch {
		// 拦截旧离线代次事件，防止已清空的历史记录复活。
		return nil, nil
	}
	// 确认笔记存在且不在回收站。
	var deleted sql.NullTime
	if err := s.db.QueryRow(`SELECT deleted_at FROM notes_pages WHERE id=?`, noteID).Scan(&deleted); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if deleted.Valid {
		return nil, nil
	}

	entityID := ReadingEntityID(noteID, clientID)
	now := time.Now().UTC()
	ratio := in.ScrollRatio
	if ratio < 0 {
		ratio = 0
	}
	if ratio > 1 {
		ratio = 1
	}
	para := in.ParagraphIndex
	if para < 0 {
		para = 0
	}

	next := ReadingProgress{
		EntityID: entityID, NoteID: noteID, ClientID: clientID, ClientLabel: strings.TrimSpace(in.ClientLabel),
		ParagraphIndex: para, ScrollRatio: ratio, AnchorID: strings.TrimSpace(in.AnchorID), LastVisitedAt: now, ClearEpoch: curEpoch, UpdatedAt: now,
	}
	// 读写之间可能并发清空或关闭访问统计。最终写入语句重新核对代次和隐私开关，
	// 仅允许真实打开事件创建记录，滚动回调不能复活单条已移除记录。原子自增防止多窗口丢计数。
	err := s.db.QueryRow(`
 INSERT INTO notes_reading (entity_id,note_id,client_id,client_label,paragraph_index,scroll_ratio,anchor_id,visit_count,last_visited_at,clear_epoch,updated_at)
 SELECT ?,?,?,?,?,?,?,1,?,?,?
 WHERE COALESCE((SELECT CAST(value_json AS INTEGER) FROM notes_prefs WHERE key=? AND platform='all'),0)=?
 AND COALESCE((SELECT value_json FROM notes_prefs WHERE key=? AND platform='all'),'true')='true'
 AND (? OR EXISTS(SELECT 1 FROM notes_reading WHERE entity_id=? AND clear_epoch=?))
 ON CONFLICT(entity_id) DO UPDATE SET
  client_label=COALESCE(NULLIF(excluded.client_label,''),notes_reading.client_label),
  paragraph_index=excluded.paragraph_index,scroll_ratio=excluded.scroll_ratio,anchor_id=excluded.anchor_id,
  visit_count=CASE WHEN notes_reading.clear_epoch=excluded.clear_epoch THEN notes_reading.visit_count+? ELSE 1 END,
  last_visited_at=excluded.last_visited_at,clear_epoch=excluded.clear_epoch,updated_at=excluded.updated_at
 RETURNING visit_count,client_label`,
		entityID, noteID, clientID, next.ClientLabel, para, ratio, next.AnchorID, now, curEpoch, now,
		prefKeyReadingClearEpoch, curEpoch, prefKeyReadingTracking, in.CountVisit, entityID, curEpoch, in.CountVisit).Scan(&next.VisitCount, &next.ClientLabel)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "reading", next.EntityID, false)
	return &next, nil
}

// GetNoteProgress 返回一篇笔记的本端与其他端阅读进度（忽略旧清除代次）。
func (s *Store) GetNoteProgress(noteID, selfClientID string) (NoteProgressView, error) {
	curEpoch := s.ReadingClearEpoch()
	// 先完成偏好读取再打开游标，单连接 SQLite 不能在遍历期间复用同一条连接。
	view := NoteProgressView{ClearEpoch: curEpoch, TrackingEnabled: s.ReadingTrackingEnabled()}
	rows, err := s.db.Query(`
  SELECT entity_id, note_id, client_id, client_label, paragraph_index, scroll_ratio, anchor_id, visit_count, last_visited_at, clear_epoch, updated_at
  FROM notes_reading WHERE note_id=? AND clear_epoch >= ? ORDER BY last_visited_at DESC`, noteID, curEpoch)
	if isMissingTableErr(err) {
		return NoteProgressView{}, nil
	}
	if err != nil {
		return NoteProgressView{}, err
	}
	defer rows.Close()
	for rows.Next() {
		var r ReadingProgress
		if err := rows.Scan(&r.EntityID, &r.NoteID, &r.ClientID, &r.ClientLabel, &r.ParagraphIndex, &r.ScrollRatio, &r.AnchorID, &r.VisitCount, &r.LastVisitedAt, &r.ClearEpoch, &r.UpdatedAt); err != nil {
			return NoteProgressView{}, err
		}
		r.LastVisitedAt = r.LastVisitedAt.UTC()
		r.UpdatedAt = r.UpdatedAt.UTC()
		if view.Latest == nil {
			cp := r
			view.Latest = &cp
		}
		if r.ClientID == selfClientID {
			cp := r
			view.Self = &cp
		} else {
			view.Others = append(view.Others, r)
		}
	}
	return view, rows.Err()
}

// ClearReadingHistory 无参数，在同一事务内清空记录并推进防回放代次，返回新代次及数据库错误。
func (s *Store) ClearReadingHistory() (int64, error) {
	return s.removeVisits("")
}

// RemoveNoteFromReadingHistory 根据 noteID（string，页面标识）移除所有客户端记录，返回数据库或输入错误。
func (s *Store) RemoveNoteFromReadingHistory(noteID string) error {
	if strings.TrimSpace(noteID) == "" {
		return errors.New("缺少页面标识")
	}
	_, err := s.removeVisits(noteID)
	return err
}

// removeVisits 删除 noteID（string，为空表示全部）对应的访问实体，返回全量清理的新代次或零及数据库错误。
// SQLite 写事务内生成墓碑清单，防止枚举与删除间插入新记录。提交前禁止用宿主独立连接发出同步通知。
func (s *Store) removeVisits(noteID string) (int64, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	var next int64
	if noteID == "" {
		err = tx.QueryRow(`INSERT INTO notes_prefs (key,platform,value_json,updated_at) VALUES (?,'all','1',?)
   ON CONFLICT(key,platform) DO UPDATE SET value_json=CAST(CAST(value_json AS INTEGER)+1 AS TEXT),updated_at=excluded.updated_at RETURNING value_json`, prefKeyReadingClearEpoch, time.Now().UTC()).Scan(&next)
		if err != nil {
			return 0, err
		}
	}
	rows, err := tx.Query(`DELETE FROM notes_reading WHERE ?='' OR note_id=? RETURNING entity_id`, noteID, noteID)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	if noteID == "" {
		s.RecordSyncChange(SyncModNotes, "note_pref", NotePrefEntityID(prefKeyReadingClearEpoch, "all"), false)
	}
	for _, id := range ids {
		s.RecordSyncChange(SyncModNotes, "reading", id, true)
	}
	return next, nil
}

// GetQuickAccess 计算继续阅读、最近访问（20 篇）与常用（8 篇）。
func (s *Store) GetQuickAccess(recentLimit, frequentLimit int) (QuickAccessResponse, error) {
	if recentLimit <= 0 {
		recentLimit = defaultRecentLimit
	}
	if frequentLimit <= 0 {
		frequentLimit = defaultFrequentLimit
	}
	curEpoch := s.ReadingClearEpoch()
	resp := QuickAccessResponse{
		TrackingEnabled: s.ReadingTrackingEnabled(),
		ClearEpoch:      curEpoch,
		ContinueReading: []QuickAccessItem{},
		Recent:          []QuickAccessItem{},
		Frequent:        []QuickAccessItem{},
	}
	rows, err := s.db.Query(`
		SELECT r.note_id, p.title, p.icon, (p.lock_iter > 0), r.paragraph_index, r.scroll_ratio, r.client_label, r.visit_count, r.last_visited_at
		FROM notes_reading r
		JOIN notes_pages p ON p.id = r.note_id
		WHERE p.deleted_at IS NULL AND r.clear_epoch >= ?
		ORDER BY r.last_visited_at DESC`, curEpoch)
	if isMissingTableErr(err) {
		return resp, nil
	}
	if err != nil {
		return QuickAccessResponse{}, err
	}
	defer rows.Close()

	// 按 note_id 聚合各端同代次访问次数，并取最新访问时间与位置。
	type agg struct {
		item       QuickAccessItem
		totalCount int
	}
	byNote := map[string]*agg{}
	var order []string
	for rows.Next() {
		var it QuickAccessItem
		if err := rows.Scan(&it.NoteID, &it.Title, &it.Icon, &it.Locked, &it.ParagraphIndex, &it.ScrollRatio, &it.ClientLabel, &it.VisitCount, &it.LastVisitedAt); err != nil {
			return QuickAccessResponse{}, err
		}
		it.LastVisitedAt = it.LastVisitedAt.UTC()
		if cur, ok := byNote[it.NoteID]; ok {
			cur.totalCount += it.VisitCount
			if it.LastVisitedAt.After(cur.item.LastVisitedAt) {
				cur.item = it
			}
		} else {
			byNote[it.NoteID] = &agg{item: it, totalCount: it.VisitCount}
			order = append(order, it.NoteID)
		}
	}
	if err := rows.Err(); err != nil {
		return QuickAccessResponse{}, err
	}

	all := make([]QuickAccessItem, 0, len(order))
	for _, nid := range order {
		a := byNote[nid]
		a.item.VisitCount = a.totalCount
		all = append(all, a.item)
	}

	// 最近访问：按最新访问时间倒序
	recent := append([]QuickAccessItem{}, all...)
	sort.Slice(recent, func(i, j int) bool {
		if !recent[i].LastVisitedAt.Equal(recent[j].LastVisitedAt) {
			return recent[i].LastVisitedAt.After(recent[j].LastVisitedAt)
		}
		return recent[i].NoteID < recent[j].NoteID
	})
	if len(recent) > recentLimit {
		recent = recent[:recentLimit]
	}
	resp.Recent = recent

	// 继续阅读：最近有阅读位置（scroll_ratio > 0 或 paragraph_index > 0）或最近打开的前 5 篇
	for _, it := range recent {
		if len(resp.ContinueReading) >= 5 {
			break
		}
		resp.ContinueReading = append(resp.ContinueReading, it)
	}

	// 常用：按总访问次数降序，同次数按最近访问时间降序
	freq := append([]QuickAccessItem{}, all...)
	sort.Slice(freq, func(i, j int) bool {
		if freq[i].VisitCount != freq[j].VisitCount {
			return freq[i].VisitCount > freq[j].VisitCount
		}
		if !freq[i].LastVisitedAt.Equal(freq[j].LastVisitedAt) {
			return freq[i].LastVisitedAt.After(freq[j].LastVisitedAt)
		}
		return freq[i].NoteID < freq[j].NoteID
	})
	if len(freq) > frequentLimit {
		freq = freq[:frequentLimit]
	}
	resp.Frequent = freq
	return resp, nil
}

// ListAllReadingForSync 枚举当前有效代次的阅读进度记录供同步/备份导出。
func (s *Store) ListAllReadingForSync() ([]ReadingProgress, error) {
	rows, err := s.db.Query(`
		SELECT entity_id, note_id, client_id, client_label, paragraph_index, scroll_ratio, anchor_id, visit_count, last_visited_at, clear_epoch, updated_at
		FROM notes_reading ORDER BY entity_id ASC`)
	if isMissingTableErr(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReadingProgress
	for rows.Next() {
		var r ReadingProgress
		if err := rows.Scan(&r.EntityID, &r.NoteID, &r.ClientID, &r.ClientLabel, &r.ParagraphIndex, &r.ScrollRatio, &r.AnchorID, &r.VisitCount, &r.LastVisitedAt, &r.ClearEpoch, &r.UpdatedAt); err != nil {
			return nil, err
		}
		r.LastVisitedAt = r.LastVisitedAt.UTC()
		r.UpdatedAt = r.UpdatedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) GetReadingForSync(entityID string) (*ReadingProgress, error) {
	var r ReadingProgress
	err := s.db.QueryRow(`
		SELECT entity_id, note_id, client_id, client_label, paragraph_index, scroll_ratio, anchor_id, visit_count, last_visited_at, clear_epoch, updated_at
		FROM notes_reading WHERE entity_id=?`, entityID).
		Scan(&r.EntityID, &r.NoteID, &r.ClientID, &r.ClientLabel, &r.ParagraphIndex, &r.ScrollRatio, &r.AnchorID, &r.VisitCount, &r.LastVisitedAt, &r.ClearEpoch, &r.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableErr(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	r.LastVisitedAt = r.LastVisitedAt.UTC()
	r.UpdatedAt = r.UpdatedAt.UTC()
	return &r, nil
}

// SyncUpsertReading 合入远端阅读进度（忽略旧清除代次，同代次计数取最大值）；严禁调用 RecordSyncChange。
func (s *Store) SyncUpsertReading(r ReadingProgress) error {
	if r.EntityID == "" {
		r.EntityID = ReadingEntityID(r.NoteID, r.ClientID)
	}
	if curEpoch := s.ReadingClearEpoch(); r.ClearEpoch < curEpoch {
		return nil
	}
	if cur, err := s.GetReadingForSync(r.EntityID); err == nil && cur != nil {
		if r.ClearEpoch < cur.ClearEpoch {
			return nil
		}
		if r.ClearEpoch == cur.ClearEpoch {
			if cur.VisitCount > r.VisitCount {
				r.VisitCount = cur.VisitCount
			}
			if cur.LastVisitedAt.After(r.LastVisitedAt) {
				r.LastVisitedAt = cur.LastVisitedAt
				r.ParagraphIndex = cur.ParagraphIndex
				r.ScrollRatio = cur.ScrollRatio
				r.AnchorID = cur.AnchorID
			}
		}
	}
	_, err := s.remoteExec(`
		INSERT INTO notes_reading (entity_id, note_id, client_id, client_label, paragraph_index, scroll_ratio, anchor_id, visit_count, last_visited_at, clear_epoch, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(entity_id) DO UPDATE SET
			note_id=excluded.note_id,
			client_id=excluded.client_id,
			client_label=excluded.client_label,
			paragraph_index=excluded.paragraph_index,
			scroll_ratio=excluded.scroll_ratio,
			anchor_id=excluded.anchor_id,
			visit_count=excluded.visit_count,
			last_visited_at=excluded.last_visited_at,
			clear_epoch=excluded.clear_epoch,
			updated_at=excluded.updated_at`,
		r.EntityID, r.NoteID, r.ClientID, r.ClientLabel, r.ParagraphIndex, r.ScrollRatio, r.AnchorID, r.VisitCount, r.LastVisitedAt.UTC(), r.ClearEpoch, r.UpdatedAt.UTC(),
	)
	return err
}

func (s *Store) SyncDeleteReading(entityID string) error {
	_, err := s.remoteExec(`DELETE FROM notes_reading WHERE entity_id=?`, entityID)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

// ---------------------------------------------------------------- notes_views (智能视图)

// BuiltinViews 返回内置智能视图清单（动态求值，不移动笔记）。
func BuiltinViews() []SavedView {
	return []SavedView{
		{ID: "builtin:uncategorized", Name: "未分类", Icon: "📥", Builtin: true, SortBy: "updated_desc"},
		{ID: "builtin:untagged", Name: "无标签", Icon: "🏷️", Builtin: true, SortBy: "updated_desc"},
		{ID: "builtin:orphan", Name: "孤立笔记", Icon: "🏝️", Builtin: true, SortBy: "updated_desc"},
		{ID: "builtin:recent_updated", Name: "最近修改", Icon: "🕒", Builtin: true, SortBy: "updated_desc"},
	}
}

func (s *Store) ListSavedViews() ([]SavedView, error) {
	rows, err := s.db.Query(`
		SELECT id, name, icon, query, folder_id, tags_json, sort_by, sort_order, created_at, updated_at
		FROM notes_views ORDER BY sort_order ASC, created_at ASC, id ASC`)
	if isMissingTableErr(err) {
		return []SavedView{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SavedView{}
	for rows.Next() {
		var v SavedView
		var tagsRaw string
		if err := rows.Scan(&v.ID, &v.Name, &v.Icon, &v.Query, &v.FolderID, &tagsRaw, &v.SortBy, &v.SortOrder, &v.CreatedAt, &v.UpdatedAt); err != nil {
			return nil, err
		}
		v.Tags = parseTagsJSON(tagsRaw)
		v.CreatedAt = v.CreatedAt.UTC()
		v.UpdatedAt = v.UpdatedAt.UTC()
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s *Store) GetSavedView(id string) (*SavedView, error) {
	var v SavedView
	var tagsRaw string
	err := s.db.QueryRow(`
		SELECT id, name, icon, query, folder_id, tags_json, sort_by, sort_order, created_at, updated_at
		FROM notes_views WHERE id=?`, id).
		Scan(&v.ID, &v.Name, &v.Icon, &v.Query, &v.FolderID, &tagsRaw, &v.SortBy, &v.SortOrder, &v.CreatedAt, &v.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) || isMissingTableErr(err) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	v.Tags = parseTagsJSON(tagsRaw)
	v.CreatedAt = v.CreatedAt.UTC()
	v.UpdatedAt = v.UpdatedAt.UTC()
	return &v, nil
}

func (s *Store) SaveView(v SavedView) (*SavedView, error) {
	v.Name = strings.TrimSpace(v.Name)
	if v.Name == "" {
		return nil, errors.New("视图名称不能为空")
	}
	if strings.HasPrefix(v.ID, "builtin:") {
		return nil, errors.New("不能修改内置智能视图")
	}
	now := time.Now().UTC()
	if v.ID == "" {
		v.ID = uuid.NewString()
		v.CreatedAt = now
	} else if cur, err := s.GetSavedView(v.ID); err == nil && cur != nil {
		v.CreatedAt = cur.CreatedAt
	} else {
		v.CreatedAt = now
	}
	if v.SortBy == "" {
		v.SortBy = "updated_desc"
	}
	v.Tags = NormalizeNoteTags(v.Tags)
	v.UpdatedAt = now
	_, err := s.db.Exec(`
		INSERT INTO notes_views (id, name, icon, query, folder_id, tags_json, sort_by, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, icon=excluded.icon, query=excluded.query, folder_id=excluded.folder_id,
			tags_json=excluded.tags_json, sort_by=excluded.sort_by, sort_order=excluded.sort_order,
			updated_at=excluded.updated_at`,
		v.ID, v.Name, v.Icon, strings.TrimSpace(v.Query), strings.TrimSpace(v.FolderID), marshalNoteTags(v.Tags), v.SortBy, v.SortOrder, v.CreatedAt, v.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModNotes, "saved_view", v.ID, false)
	return &v, nil
}

func (s *Store) DeleteSavedView(id string) error {
	if strings.HasPrefix(id, "builtin:") {
		return errors.New("不能删除内置智能视图")
	}
	res, err := s.db.Exec(`DELETE FROM notes_views WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	s.RecordSyncChange(SyncModNotes, "saved_view", id, true)
	return nil
}

// SyncUpsertSavedView 供同步引擎/恢复写入智能视图；严禁调用 RecordSyncChange。
func (s *Store) SyncUpsertSavedView(v SavedView) error {
	if v.SortBy == "" {
		v.SortBy = "updated_desc"
	}
	_, err := s.remoteExec(`
		INSERT INTO notes_views (id, name, icon, query, folder_id, tags_json, sort_by, sort_order, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			name=excluded.name, icon=excluded.icon, query=excluded.query, folder_id=excluded.folder_id,
			tags_json=excluded.tags_json, sort_by=excluded.sort_by, sort_order=excluded.sort_order,
			updated_at=excluded.updated_at`,
		v.ID, v.Name, v.Icon, v.Query, v.FolderID, marshalNoteTags(v.Tags), v.SortBy, v.SortOrder, v.CreatedAt.UTC(), v.UpdatedAt.UTC(),
	)
	return err
}

func (s *Store) SyncDeleteSavedView(id string) error {
	_, err := s.remoteExec(`DELETE FROM notes_views WHERE id=?`, id)
	if isMissingTableErr(err) {
		return nil
	}
	return err
}

// EvaluateSmartView 动态求值内置或自定义智能视图，返回匹配笔记元数据（不修改或移动任何笔记）。
func (s *Store) EvaluateSmartView(ctx context.Context, viewID string, limit int) ([]Note, error) {
	if limit <= 0 {
		limit = 100
	}
	switch viewID {
	case "builtin:uncategorized":
		all, err := s.ListNotes("")
		if err != nil {
			return nil, err
		}
		hasChild := map[string]bool{}
		for _, n := range all {
			if n.ParentID != "" {
				hasChild[n.ParentID] = true
			}
		}
		out := []Note{}
		for _, n := range all {
			// 未分类默认按根层普通笔记（无父目录且本身不是文件夹）筛选。
			if n.ParentID == "" && !hasChild[n.ID] {
				out = append(out, n)
				if len(out) >= limit {
					break
				}
			}
		}
		return out, nil
	case "builtin:untagged":
		all, err := s.ListNotes("")
		if err != nil {
			return nil, err
		}
		out := []Note{}
		for _, n := range all {
			if len(n.Tags) == 0 {
				out = append(out, n)
				if len(out) >= limit {
					break
				}
			}
		}
		return out, nil
	case "builtin:orphan":
		all, err := s.ListNotes("")
		if err != nil {
			return nil, err
		}
		linked := map[string]bool{}
		if rows, err := s.db.QueryContext(ctx, `SELECT src_id, dst_id FROM notes_links`); err == nil {
			for rows.Next() {
				var a, b string
				if rows.Scan(&a, &b) == nil {
					linked[a] = true
					linked[b] = true
				}
			}
			_ = rows.Close()
		}
		out := []Note{}
		for _, n := range all {
			if !linked[n.ID] {
				out = append(out, n)
				if len(out) >= limit {
					break
				}
			}
		}
		return out, nil
	case "builtin:recent_updated":
		cutoff := time.Now().UTC().Add(-7 * 24 * time.Hour)
		all, err := s.ListNotes("")
		if err != nil {
			return nil, err
		}
		out := []Note{}
		for _, n := range all {
			if n.UpdatedAt.After(cutoff) {
				out = append(out, n)
				if len(out) >= limit {
					break
				}
			}
		}
		return out, nil
	default:
		v, err := s.GetSavedView(viewID)
		if err != nil {
			return nil, err
		}
		qRes, err := s.QueryNotes(ctx, NoteQueryReq{
			Query:    v.Query,
			FolderID: v.FolderID,
			Tags:     v.Tags,
			Limit:    limit,
		})
		if err != nil {
			return nil, err
		}
		out := make([]Note, 0, len(qRes.Hits))
		for _, h := range qRes.Hits {
			out = append(out, Note{
				ID:        h.ID,
				ParentID:  h.ParentID,
				Title:     h.Title,
				Icon:      h.Icon,
				Tags:      h.Tags,
				Locked:    h.Locked,
				Pinned:    h.Pinned,
				Excerpt:   h.Snippet,
				UpdatedAt: h.UpdatedAt,
			})
		}
		return out, nil
	}
}

// ---------------------------------------------------------------- HTTP handlers (Phase 3)

func (m *Module) handleRecordVisit(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in RecordVisitInput
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	prog, err := m.st.RecordReadingVisit(id, in)
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"progress": prog})
}

func (m *Module) handleGetProgress(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	clientID := strings.TrimSpace(r.URL.Query().Get("client_id"))
	view, err := m.st.GetNoteProgress(id, clientID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, view)
}

func (m *Module) handleQuickAccess(w http.ResponseWriter, r *http.Request) {
	recentLim, _ := strconv.Atoi(r.URL.Query().Get("recent_limit"))
	freqLim, _ := strconv.Atoi(r.URL.Query().Get("frequent_limit"))
	resp, err := m.st.GetQuickAccess(recentLim, freqLim)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (m *Module) handleClearReadingHistory(w http.ResponseWriter, _ *http.Request) {
	epoch, err := m.st.ClearReadingHistory()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("reading-clear")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "clear_epoch": epoch})
}

func (m *Module) handleRemoveReadingItem(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.RemoveNoteFromReadingHistory(id); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("reading-remove")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleSetReadingTracking(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Enabled bool `json:"enabled"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SetReadingTrackingEnabled(in.Enabled); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("reading-tracking")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"enabled": in.Enabled})
}

func (m *Module) handleListViews(w http.ResponseWriter, _ *http.Request) {
	custom, err := m.st.ListSavedViews()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"builtin": BuiltinViews(),
		"custom":  custom,
	})
}

// handleSaveView 根据 r（*http.Request）保存视图，经 w（http.ResponseWriter）返回结果。无返回值，参数错误响应 400。
func (m *Module) handleSaveView(w http.ResponseWriter, r *http.Request) {
	var in SavedView
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if id := chi.URLParam(r, "id"); id != "" {
		in.ID = id
	}
	saved, err := m.st.SaveView(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.Events != nil {
		m.changed("view")
	}
	httpx.WriteJSON(w, http.StatusOK, saved)
}

// handleDeleteView 根据 r（*http.Request）删除视图，经 w（http.ResponseWriter）报告结果。无返回值，不存在时响应 404。
func (m *Module) handleDeleteView(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	if err := m.st.DeleteSavedView(id); err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if m.Events != nil {
		m.changed("view")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleEvalView(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := m.st.EvaluateSmartView(r.Context(), id, limit)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, err)
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"notes": list})
}
