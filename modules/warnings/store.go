package warnings

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"

	wbstore "github.com/tp-life/workbench/store"
)

// SyncModWarnings is the canonical sync module ID for self-warnings.
const SyncModWarnings = "warnings"

// TypeWarningsChanged is a live-only notice that self-warnings or warning events changed.
const TypeWarningsChanged = "warnings.changed"

// ErrNotFound is returned when a requested warning entity does not exist.
var ErrNotFound = errors.New("not found")

type rowScanner interface {
	Scan(dest ...any) error
}

// Store is the warnings module's data access over the host kernel store.
type Store struct {
	wb *wbstore.Store
	db *sql.DB
	// NoteExists reports whether a source note is still live (not trashed). Set by the host when a
	// notes module is present; nil means unknown, so note-sourced warnings are never flagged deleted.
	NoteExists func(noteID string) bool
}

// NewStore binds the warnings store to the host kernel's *wbstore.Store.
func NewStore(wb *wbstore.Store) *Store { return &Store{wb: wb, db: wb.DB()} }

// RecordSyncChange appends a local change for the warnings sync module (never call from Sync*).
func (s *Store) RecordSyncChange(mod, entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(mod, entityType, entityID, deleted)
}

// Warning levels and statuses.
const (
	WarningLevelNotice   = "notice"
	WarningLevelWarning  = "warning"
	WarningLevelCritical = "critical"

	WarningStatusActive   = "active"
	WarningStatusPaused   = "paused"
	WarningStatusResolved = "resolved"

	WarningSourceManual = "manual"
	WarningSourceNote   = "note"

	WarningEventRelapse = "relapse"
	WarningEventResolve = "resolve"
	WarningEventReopen  = "reopen"
	WarningEventPause   = "pause"
	WarningEventResume  = "resume"
)

// Warning is one self-warning rule displayed on the workbench and optionally triggered by scenes.
type Warning struct {
	ID                string     `json:"id"`
	Text              string     `json:"text"`
	Detail            string     `json:"detail"`
	Level             string     `json:"level"`  // notice | warning | critical
	Status            string     `json:"status"` // active | paused | resolved (derived from events)
	PausedUntil       *time.Time `json:"paused_until,omitempty"`
	Scenes            []string   `json:"scenes"`
	SourceKind        string     `json:"source_kind"` // manual | note
	SourceNoteID      string     `json:"source_note_id,omitempty"`
	SourceNoteDeleted bool       `json:"source_note_deleted,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	ResolvedAt        *time.Time `json:"resolved_at,omitempty"`
	Reflection        string     `json:"reflection,omitempty"`
	SortOrder         int        `json:"sort"`
	UpdatedAt         time.Time  `json:"updated_at"`
	// Computed fields (never persisted or synced; derived from WarningEvent replay).
	StreakDays   int            `json:"streak_days"`
	RelapseCount int            `json:"relapse_count"`
	Events       []WarningEvent `json:"events,omitempty"`
}

// WarningEvent is an append-only timeline entry for a Warning.
type WarningEvent struct {
	ID          string     `json:"id"`
	WarningID   string     `json:"warning_id"`
	Kind        string     `json:"kind"` // relapse | resolve | reopen | pause | resume
	Note        string     `json:"note,omitempty"`
	PausedUntil *time.Time `json:"paused_until,omitempty"`
	At          time.Time  `json:"at"`
}

// WarningPatch updates editable metadata fields of a Warning.
type WarningPatch struct {
	Text      *string  `json:"text"`
	Detail    *string  `json:"detail"`
	Level     *string  `json:"level"`
	Scenes    []string `json:"scenes"`
	HasScenes bool     `json:"-"`
	SortOrder *int     `json:"sort"`
}

// ReplayWarningState deterministically computes status, resolved_at, reflection, paused_until,
// relapse_count, and streak_days from the warning's creation time and append-only events.
func ReplayWarningState(w *Warning, evs []WarningEvent, now time.Time) {
	sorted := append([]WarningEvent(nil), evs...)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].At.Equal(sorted[j].At) {
			return sorted[i].At.Before(sorted[j].At)
		}
		return sorted[i].ID < sorted[j].ID
	})

	status := WarningStatusActive
	var resolvedAt *time.Time
	var pausedUntil *time.Time
	reflection := w.Reflection
	relapses := 0
	lastReset := w.CreatedAt.UTC()

	for _, ev := range sorted {
		at := ev.At.UTC()
		switch ev.Kind {
		case WarningEventRelapse:
			relapses++
			if at.After(lastReset) {
				lastReset = at
			}
			// If a relapse happens after resolve, deterministic replay stays resolved unless a reopen follows,
			// OR if currently paused/active it remains active.
		case WarningEventResolve:
			status = WarningStatusResolved
			t := at
			resolvedAt = &t
			pausedUntil = nil
			if strings.TrimSpace(ev.Note) != "" {
				reflection = strings.TrimSpace(ev.Note)
			}
		case WarningEventReopen:
			status = WarningStatusActive
			resolvedAt = nil
			pausedUntil = nil
		case WarningEventPause:
			if status != WarningStatusResolved {
				status = WarningStatusPaused
				if ev.PausedUntil != nil {
					t := ev.PausedUntil.UTC()
					pausedUntil = &t
				} else {
					pausedUntil = nil
				}
			}
		case WarningEventResume:
			if status == WarningStatusPaused {
				status = WarningStatusActive
				pausedUntil = nil
			}
		}
	}

	// Auto-resume expired pauses.
	if status == WarningStatusPaused && pausedUntil != nil && !now.UTC().Before(*pausedUntil) {
		status = WarningStatusActive
		pausedUntil = nil
	}

	w.Status = status
	w.ResolvedAt = resolvedAt
	w.PausedUntil = pausedUntil
	w.Reflection = reflection
	w.RelapseCount = relapses
	w.Events = sorted

	// Compute streak days in local calendar days (today - max(created_at, last_relapse_at)).
	ref := lastReset.In(now.Location())
	cur := now.In(now.Location())
	refDay := time.Date(ref.Year(), ref.Month(), ref.Day(), 0, 0, 0, 0, now.Location())
	curDay := time.Date(cur.Year(), cur.Month(), cur.Day(), 0, 0, 0, 0, now.Location())
	days := int(curDay.Sub(refDay).Hours() / 24)
	if days < 0 {
		days = 0
	}
	w.StreakDays = days
}

func validateWarningLevel(l string) string {
	switch l {
	case WarningLevelNotice, WarningLevelWarning, WarningLevelCritical:
		return l
	default:
		return WarningLevelWarning
	}
}

func normalizeScenes(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func (s *Store) scanWarning(r rowScanner) (Warning, error) {
	var w Warning
	var scenesJSON string
	var pausedAt, resolvedAt sql.NullTime
	err := r.Scan(
		&w.ID, &w.Text, &w.Detail, &w.Level, &w.Status, &pausedAt, &scenesJSON,
		&w.SourceKind, &w.SourceNoteID, &w.CreatedAt, &resolvedAt, &w.Reflection, &w.SortOrder, &w.UpdatedAt,
	)
	if err != nil {
		return w, err
	}
	if pausedAt.Valid {
		t := pausedAt.Time.UTC()
		w.PausedUntil = &t
	}
	if resolvedAt.Valid {
		t := resolvedAt.Time.UTC()
		w.ResolvedAt = &t
	}
	_ = json.Unmarshal([]byte(scenesJSON), &w.Scenes)
	if w.Scenes == nil {
		w.Scenes = []string{}
	}
	return w, nil
}

const warningCols = `id, text, detail, level, status, paused_until, scenes, source_kind, source_note_id, created_at, resolved_at, reflection, sort, updated_at`

func (s *Store) hydrateWarningWithEvents(w *Warning, evs []WarningEvent, now time.Time) {
	ReplayWarningState(w, evs, now)
	if w.SourceNoteID != "" {
		w.SourceNoteDeleted = s.NoteExists != nil && !s.NoteExists(w.SourceNoteID)
	}
}

func (s *Store) hydrateWarning(w *Warning, now time.Time) {
	evs, _ := s.ListWarningEvents(w.ID)
	s.hydrateWarningWithEvents(w, evs, now)
}

// ListAllWarningEventsGrouped loads every warning's events in one query to avoid N+1 scans.
func (s *Store) ListAllWarningEventsGrouped() (map[string][]WarningEvent, error) {
	rows, err := s.db.Query(`SELECT id, warning_id, kind, note, paused_until, at FROM warning_events ORDER BY warning_id ASC, at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]WarningEvent{}
	for rows.Next() {
		var ev WarningEvent
		var pUntil sql.NullTime
		if err := rows.Scan(&ev.ID, &ev.WarningID, &ev.Kind, &ev.Note, &pUntil, &ev.At); err != nil {
			return nil, err
		}
		if pUntil.Valid {
			t := pUntil.Time
			ev.PausedUntil = &t
		}
		out[ev.WarningID] = append(out[ev.WarningID], ev)
	}
	return out, rows.Err()
}

// ListWarnings returns warnings filtered by optional status and scene, hydrated with computed fields.
func (s *Store) ListWarnings(status, scene string) ([]Warning, error) {
	rows, err := s.db.Query(`SELECT ` + warningCols + ` FROM warnings ORDER BY sort ASC, created_at DESC`)
	if err != nil {
		return nil, err
	}
	var raw []Warning
	for rows.Next() {
		w, err := s.scanWarning(rows)
		if err != nil {
			_ = rows.Close()
			return nil, err
		}
		raw = append(raw, w)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	evMap, _ := s.ListAllWarningEventsGrouped()
	now := time.Now()
	out := make([]Warning, 0, len(raw))
	for i := range raw {
		w := raw[i]
		s.hydrateWarningWithEvents(&w, evMap[w.ID], now)
		if status != "" && w.Status != status {
			continue
		}
		if scene != "" {
			matched := false
			for _, sc := range w.Scenes {
				if sc == scene {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, w)
	}
	levelRank := map[string]int{WarningLevelCritical: 0, WarningLevelWarning: 1, WarningLevelNotice: 2}
	sort.SliceStable(out, func(i, j int) bool {
		li, lj := levelRank[out[i].Level], levelRank[out[j].Level]
		if li != lj {
			return li < lj
		}
		if out[i].SortOrder != out[j].SortOrder {
			return out[i].SortOrder < out[j].SortOrder
		}
		return out[i].StreakDays < out[j].StreakDays
	})
	return out, nil
}

// GetWarning returns a single hydrated warning by ID.
func (s *Store) GetWarning(id string) (*Warning, error) {
	w, err := s.scanWarning(s.db.QueryRow(`SELECT `+warningCols+` FROM warnings WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	s.hydrateWarning(&w, time.Now())
	return &w, nil
}

// CreateWarning inserts a new warning and emits a sync change.
func (s *Store) CreateWarning(w Warning) (*Warning, error) {
	w.Text = strings.TrimSpace(w.Text)
	if w.Text == "" {
		return nil, errors.New("警示内容不能为空")
	}
	if len([]rune(w.Text)) > 200 {
		return nil, errors.New("警示一句话不能超过 200 字")
	}
	if w.ID == "" {
		w.ID = uuid.NewString()
	}
	w.Level = validateWarningLevel(w.Level)
	w.Status = WarningStatusActive
	w.Scenes = normalizeScenes(w.Scenes)
	if w.SourceKind != WarningSourceNote {
		w.SourceKind = WarningSourceManual
	}
	now := time.Now().UTC()
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	w.UpdatedAt = now
	scenesRaw, _ := json.Marshal(w.Scenes)
	_, err := s.db.Exec(
		`INSERT INTO warnings (id, text, detail, level, status, paused_until, scenes, source_kind, source_note_id, created_at, resolved_at, reflection, sort, updated_at) VALUES (?, ?, ?, ?, ?, NULL, ?, ?, ?, ?, NULL, '', ?, ?)`,
		w.ID, w.Text, w.Detail, w.Level, w.Status, string(scenesRaw), w.SourceKind, w.SourceNoteID, w.CreatedAt, w.SortOrder, w.UpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModWarnings, "warning", w.ID, false)
	s.hydrateWarning(&w, time.Now())
	return &w, nil
}

// UpdateWarning applies editable fields to a warning and records a sync change.
func (s *Store) UpdateWarning(id string, p WarningPatch) (*Warning, error) {
	w, err := s.GetWarning(id)
	if err != nil {
		return nil, err
	}
	if p.Text != nil {
		t := strings.TrimSpace(*p.Text)
		if t == "" {
			return nil, errors.New("警示内容不能为空")
		}
		if len([]rune(t)) > 200 {
			return nil, errors.New("警示一句话不能超过 200 字")
		}
		w.Text = t
	}
	if p.Detail != nil {
		w.Detail = *p.Detail
	}
	if p.Level != nil {
		w.Level = validateWarningLevel(*p.Level)
	}
	if p.HasScenes {
		w.Scenes = normalizeScenes(p.Scenes)
	}
	if p.SortOrder != nil {
		w.SortOrder = *p.SortOrder
	}
	w.UpdatedAt = time.Now().UTC()
	scenesRaw, _ := json.Marshal(w.Scenes)
	_, err = s.db.Exec(
		`UPDATE warnings SET text=?, detail=?, level=?, scenes=?, sort=?, updated_at=? WHERE id=?`,
		w.Text, w.Detail, w.Level, string(scenesRaw), w.SortOrder, w.UpdatedAt, id,
	)
	if err != nil {
		return nil, err
	}
	s.RecordSyncChange(SyncModWarnings, "warning", id, false)
	s.hydrateWarning(w, time.Now())
	return w, nil
}

// AddWarningEvent appends a timeline event, replays status deterministically, and records sync changes.
func (s *Store) AddWarningEvent(warningID, kind, note string, pausedUntil *time.Time) (*Warning, *WarningEvent, error) {
	w, err := s.GetWarning(warningID)
	if err != nil {
		return nil, nil, err
	}
	switch kind {
	case WarningEventRelapse, WarningEventResolve, WarningEventReopen, WarningEventPause, WarningEventResume:
	default:
		return nil, nil, fmt.Errorf("未知事件类型: %s", kind)
	}
	note = strings.TrimSpace(note)
	if kind == WarningEventResolve && note == "" {
		return nil, nil, errors.New("解除警示时必须填写一句反思")
	}
	ev := WarningEvent{
		ID:          uuid.NewString(),
		WarningID:   warningID,
		Kind:        kind,
		Note:        note,
		PausedUntil: pausedUntil,
		At:          time.Now().UTC(),
	}
	var pArg any
	if pausedUntil != nil && !pausedUntil.IsZero() {
		t := pausedUntil.UTC()
		ev.PausedUntil = &t
		pArg = t
	}
	_, err = s.db.Exec(
		`INSERT INTO warning_events (id, warning_id, kind, note, paused_until, at) VALUES (?, ?, ?, ?, ?, ?)`,
		ev.ID, ev.WarningID, ev.Kind, ev.Note, pArg, ev.At,
	)
	if err != nil {
		return nil, nil, err
	}
	s.RecordSyncChange(SyncModWarnings, "warning_event", ev.ID, false)

	// Replay and persist derived snapshot columns for indexing/convenience.
	evs, _ := s.ListWarningEvents(warningID)
	ReplayWarningState(w, evs, time.Now())
	var resArg, pUntilArg any
	if w.ResolvedAt != nil {
		resArg = w.ResolvedAt.UTC()
	}
	if w.PausedUntil != nil {
		pUntilArg = w.PausedUntil.UTC()
	}
	_, _ = s.db.Exec(
		`UPDATE warnings SET status=?, paused_until=?, resolved_at=?, reflection=?, updated_at=? WHERE id=?`,
		w.Status, pUntilArg, resArg, w.Reflection, time.Now().UTC(), warningID,
	)
	return w, &ev, nil
}

// ListWarningEvents returns all events for warningID sorted by (at, id).
func (s *Store) ListWarningEvents(warningID string) ([]WarningEvent, error) {
	rows, err := s.db.Query(`SELECT id, warning_id, kind, note, paused_until, at FROM warning_events WHERE warning_id=? ORDER BY at ASC, id ASC`, warningID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []WarningEvent{}
	for rows.Next() {
		var ev WarningEvent
		var p sql.NullTime
		if err := rows.Scan(&ev.ID, &ev.WarningID, &ev.Kind, &ev.Note, &p, &ev.At); err != nil {
			return nil, err
		}
		if p.Valid {
			t := p.Time.UTC()
			ev.PausedUntil = &t
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// DetachWarning converts a note-sourced warning to an independent manual warning (preserving source_note_id as history).
func (s *Store) DetachWarning(id string) (*Warning, error) {
	res, err := s.db.Exec(`UPDATE warnings SET source_kind=?, updated_at=? WHERE id=?`, WarningSourceManual, time.Now().UTC(), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	s.RecordSyncChange(SyncModWarnings, "warning", id, false)
	return s.GetWarning(id)
}

// DetachWarningsByNote converts all warnings sourced from noteID into independent manual warnings.
func (s *Store) DetachWarningsByNote(noteID string, emitSync bool) error {
	rows, err := s.db.Query(`SELECT id FROM warnings WHERE source_note_id=? AND source_kind=?`, noteID, WarningSourceNote)
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	_ = rows.Close()
	_, _ = s.db.Exec(`DELETE FROM warning_note_refs WHERE note_id=?`, noteID)
	if len(ids) == 0 {
		return nil
	}
	now := time.Now().UTC()
	for _, id := range ids {
		_, _ = s.db.Exec(`UPDATE warnings SET source_kind=?, updated_at=? WHERE id=?`, WarningSourceManual, now, id)
		if emitSync {
			s.RecordSyncChange(SyncModWarnings, "warning", id, false)
		}
	}
	return nil
}

// DeleteWarning removes a warning and all of its events, emitting sync tombstones for each.
func (s *Store) DeleteWarning(id string) error {
	evs, _ := s.ListWarningEvents(id)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM warning_events WHERE warning_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM warning_note_refs WHERE warning_id=?`, id); err != nil {
		return err
	}
	res, err := tx.Exec(`DELETE FROM warnings WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.RecordSyncChange(SyncModWarnings, "warning", id, true)
	for _, ev := range evs {
		s.RecordSyncChange(SyncModWarnings, "warning_event", ev.ID, true)
	}
	return nil
}

var warningDivRe = regexp.MustCompile(`data-warning="([A-Za-z0-9_-]{8,64})"`)

// RebuildWarningNoteRefs updates the local-only warning_note_refs index from a note's Markdown content.
func (s *Store) RebuildWarningNoteRefs(noteID, content string) {
	if noteID == "" {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM warning_note_refs WHERE note_id=?`, noteID)
	matches := warningDivRe.FindAllStringSubmatch(content, -1)
	seen := map[string]bool{}
	for _, m := range matches {
		wid := m[1]
		if !seen[wid] {
			seen[wid] = true
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO warning_note_refs (note_id, warning_id) VALUES (?, ?)`, noteID, wid)
		}
	}
}

// SetWarningNoteRefs replaces one note's entries in the local warning_note_refs index with ids
// (the data-warning references notes reported in notes.refs_changed).
func (s *Store) SetWarningNoteRefs(noteID string, ids []string) {
	if noteID == "" {
		return
	}
	_, _ = s.db.Exec(`DELETE FROM warning_note_refs WHERE note_id=?`, noteID)
	seen := map[string]bool{}
	for _, wid := range ids {
		if wid != "" && !seen[wid] {
			seen[wid] = true
			_, _ = s.db.Exec(`INSERT OR IGNORE INTO warning_note_refs (note_id, warning_id) VALUES (?, ?)`, noteID, wid)
		}
	}
}

// ---------------------------------------------------------------- Sync helpers (NO RecordSyncChange!)

// ListAllWarningsForSync returns raw warning rows for sync export.
func (s *Store) ListAllWarningsForSync() ([]Warning, error) {
	rows, err := s.db.Query(`SELECT ` + warningCols + ` FROM warnings ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Warning
	for rows.Next() {
		w, err := s.scanWarning(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
	}
	return out, rows.Err()
}

// GetWarningRawForSync returns one raw warning row without computed fields.
func (s *Store) GetWarningRawForSync(id string) (*Warning, error) {
	w, err := s.scanWarning(s.db.QueryRow(`SELECT `+warningCols+` FROM warnings WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &w, nil
}

// ListAllWarningEventsForSync returns every warning_event row for sync export.
func (s *Store) ListAllWarningEventsForSync() ([]WarningEvent, error) {
	rows, err := s.db.Query(`SELECT id, warning_id, kind, note, paused_until, at FROM warning_events ORDER BY at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []WarningEvent
	for rows.Next() {
		var ev WarningEvent
		var p sql.NullTime
		if err := rows.Scan(&ev.ID, &ev.WarningID, &ev.Kind, &ev.Note, &p, &ev.At); err != nil {
			return nil, err
		}
		if p.Valid {
			t := p.Time.UTC()
			ev.PausedUntil = &t
		}
		out = append(out, ev)
	}
	return out, rows.Err()
}

// GetWarningEventForSync returns one event row by ID.
func (s *Store) GetWarningEventForSync(id string) (*WarningEvent, error) {
	var ev WarningEvent
	var p sql.NullTime
	err := s.db.QueryRow(`SELECT id, warning_id, kind, note, paused_until, at FROM warning_events WHERE id=?`, id).
		Scan(&ev.ID, &ev.WarningID, &ev.Kind, &ev.Note, &p, &ev.At)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if p.Valid {
		t := p.Time.UTC()
		ev.PausedUntil = &t
	}
	return &ev, nil
}

// SyncUpsertWarning writes a warning from sync/restore without emitting to sync_outbox.
func (s *Store) SyncUpsertWarning(w Warning) error {
	now := time.Now().UTC()
	if w.CreatedAt.IsZero() {
		w.CreatedAt = now
	}
	if w.UpdatedAt.IsZero() {
		w.UpdatedAt = now
	}
	w.Level = validateWarningLevel(w.Level)
	w.Scenes = normalizeScenes(w.Scenes)
	if w.SourceKind != WarningSourceNote {
		w.SourceKind = WarningSourceManual
	}
	if w.Status == "" {
		w.Status = WarningStatusActive
	}
	scenesRaw, _ := json.Marshal(w.Scenes)
	var pArg, rArg any
	if w.PausedUntil != nil && !w.PausedUntil.IsZero() {
		pArg = w.PausedUntil.UTC()
	}
	if w.ResolvedAt != nil && !w.ResolvedAt.IsZero() {
		rArg = w.ResolvedAt.UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO warnings (id, text, detail, level, status, paused_until, scenes, source_kind, source_note_id, created_at, resolved_at, reflection, sort, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			text=excluded.text, detail=excluded.detail, level=excluded.level,
			status=excluded.status, paused_until=excluded.paused_until,
			scenes=excluded.scenes, source_kind=excluded.source_kind, source_note_id=excluded.source_note_id,
			resolved_at=excluded.resolved_at, reflection=excluded.reflection, sort=excluded.sort,
			updated_at=excluded.updated_at
	`, w.ID, w.Text, w.Detail, w.Level, w.Status, pArg, string(scenesRaw), w.SourceKind, w.SourceNoteID, w.CreatedAt.UTC(), rArg, w.Reflection, w.SortOrder, w.UpdatedAt.UTC())
	return err
}

// SyncDeleteWarning deletes a warning and its events from sync without emitting to sync_outbox.
func (s *Store) SyncDeleteWarning(id string) error {
	_, _ = s.db.Exec(`DELETE FROM warning_events WHERE warning_id=?`, id)
	_, _ = s.db.Exec(`DELETE FROM warning_note_refs WHERE warning_id=?`, id)
	_, err := s.db.Exec(`DELETE FROM warnings WHERE id=?`, id)
	return err
}

// SyncUpsertWarningEvent inserts/updates a warning_event from sync without emitting to sync_outbox.
func (s *Store) SyncUpsertWarningEvent(ev WarningEvent) error {
	var pArg any
	if ev.PausedUntil != nil && !ev.PausedUntil.IsZero() {
		pArg = ev.PausedUntil.UTC()
	}
	_, err := s.db.Exec(`
		INSERT INTO warning_events (id, warning_id, kind, note, paused_until, at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			warning_id=excluded.warning_id, kind=excluded.kind, note=excluded.note,
			paused_until=excluded.paused_until, at=excluded.at
	`, ev.ID, ev.WarningID, ev.Kind, ev.Note, pArg, ev.At.UTC())
	if err != nil {
		return err
	}
	// Re-derive and persist cached status columns on parent warning if present.
	if w, err := s.GetWarningRawForSync(ev.WarningID); err == nil && w != nil {
		evs, _ := s.ListWarningEvents(ev.WarningID)
		ReplayWarningState(w, evs, time.Now())
		var pU, rA any
		if w.PausedUntil != nil {
			pU = w.PausedUntil.UTC()
		}
		if w.ResolvedAt != nil {
			rA = w.ResolvedAt.UTC()
		}
		_, _ = s.db.Exec(`UPDATE warnings SET status=?, paused_until=?, resolved_at=?, reflection=? WHERE id=?`,
			w.Status, pU, rA, w.Reflection, w.ID)
	}
	return nil
}

// SyncDeleteWarningEvent deletes a warning_event from sync without emitting to sync_outbox.
func (s *Store) SyncDeleteWarningEvent(id string) error {
	_, err := s.db.Exec(`DELETE FROM warning_events WHERE id=?`, id)
	return err
}
