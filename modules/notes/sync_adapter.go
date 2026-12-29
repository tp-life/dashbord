// 笔记模块的多端同步适配器，负责实体导出、远端合并、冲突处理和快照恢复。
package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// NotesAdapter syncs notes (tree, metadata, markdown body, lock_* ciphertext, trash state)
// and typography settings. Local note image/audio/file attachments in notes-assets/ (remote OSS/S3
// URLs sync via notes.content), notes_publish_targets, and notes_revisions (per-device revision history)
// are explicitly excluded.
type NotesAdapter struct {
	importBaseline string // 仅本次手动恢复使用的短生命周期适配器持有，实时同步不设置。
	st             *Store
	assetsDir      string
	// OnNotePurged is optionally invoked when a remote tombstone permanently deletes a note
	// (e.g. warnings.DetachNote). Must NOT emit sync changes for other modules to avoid loops.
	OnNotePurged func(noteID string)
}

func NewNotesAdapter(st *Store) *NotesAdapter {
	return &NotesAdapter{st: st}
}

func (a *NotesAdapter) Module() string { return SyncModNotes }

// ConfirmLocalDelete 实现 syncer.PartialDeleteGuard：关闭历史修订同步时，绝不因 ExportAll
// 未包含 revision 而向云端发送误删墓碑。
func (a *NotesAdapter) ConfirmLocalDelete(_ context.Context, entityType, _ string) bool {
	if entityType == "revision" {
		ns, err := a.st.GetNotesSettings()
		if err != nil || !ns.SyncRevisions {
			return false
		}
	}
	return true
}

// DiscardConflictCopy moves a materialized conflict copy to the trash when the user resolves the
// conflict with delete_copy (syncer.ConflictCopyDiscarder).
func (a *NotesAdapter) DiscardConflictCopy(_ context.Context, copyID, deviceName string) error {
	_, _, err := a.st.TrashNote(copyID, deviceName)
	return err
}

type notePayload struct {
	ParentID  string `json:"parent_id"`
	Title     string `json:"title"`
	Icon      string `json:"icon"`
	Content   string `json:"content"`
	Pinned    bool   `json:"pinned"`
	SortOrder int    `json:"sort_order"`
	AIExclude bool   `json:"ai_exclude,omitempty"`
	// omitempty keeps the hash of untagged notes identical to older versions.
	Tags        []string   `json:"tags,omitempty"`
	LockIter    int        `json:"lock_iter,omitempty"`
	LockSalt    []byte     `json:"lock_salt,omitempty"`
	LockData    []byte     `json:"lock_data,omitempty"`
	LockAAD     string     `json:"lock_aad,omitempty"`
	DeletedAt   *time.Time `json:"deleted_at,omitempty"`
	TrashBatch  string     `json:"trash_batch,omitempty"`
	TrashDevice string     `json:"trash_device,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
}

type notesTypographyPayload struct {
	Theme     string `json:"theme"`
	CodeTheme string `json:"code_theme"`
	Width     string `json:"width"`
	// Daily note folder title and flash-note template. omitempty keeps
	// the hash of untouched settings identical to older versions.
	DailyFolderTitle string `json:"daily_folder_title,omitempty"`
	ClipTemplate     string `json:"clip_template,omitempty"`
}

func typographyPayload(ns NotesSettings) notesTypographyPayload {
	return notesTypographyPayload{Theme: ns.Theme, CodeTheme: ns.CodeTheme, Width: ns.Width, DailyFolderTitle: ns.DailyFolderTitle, ClipTemplate: ns.ClipTemplate}
}

func (p notesTypographyPayload) store() NotesTypography {
	return NotesTypography{Theme: p.Theme, CodeTheme: p.CodeTheme, Width: p.Width, DailyFolderTitle: p.DailyFolderTitle, ClipTemplate: p.ClipTemplate}
}

type noteDigestPayload struct {
	ContentHash   string    `json:"content_hash"`
	Summary       string    `json:"summary"`
	Themes        []string  `json:"themes"`
	GoalHints     []string  `json:"goal_hints"`
	DailySignals  []string  `json:"daily_signals"`
	SourceLocked  bool      `json:"source_locked,omitempty"`
	NoteUpdatedAt time.Time `json:"note_updated_at"`
	DigestedAt    time.Time `json:"digested_at"`
}

type noteDiagramPayload struct {
	NoteID     string     `json:"note_id"`
	Title      string     `json:"title"`
	Kind       string     `json:"kind"`
	SceneJSON  string     `json:"scene,omitempty"`
	PreviewSVG string     `json:"preview_svg,omitempty"`
	Width      int        `json:"width,omitempty"`
	Height     int        `json:"height,omitempty"`
	LockIter   int        `json:"lock_iter,omitempty"`
	LockSalt   []byte     `json:"lock_salt,omitempty"`
	LockData   []byte     `json:"lock_data,omitempty"`
	LockAAD    string     `json:"lock_aad,omitempty"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
}

type noteRevisionPayload struct {
	NoteID    string    `json:"note_id"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon,omitempty"`
	Content   string    `json:"content,omitempty"`
	Sealed    []byte    `json:"sealed,omitempty"`
	Hash      string    `json:"hash"`
	Kind      string    `json:"kind"`
	Label     string    `json:"label,omitempty"`
	Size      int       `json:"size,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func toNoteRevisionPayload(r NoteRevisionSyncRow) noteRevisionPayload {
	p := noteRevisionPayload{
		NoteID:    r.NoteID,
		Title:     r.Title,
		Icon:      r.Icon,
		Hash:      r.Hash,
		Kind:      r.Kind,
		Label:     r.Label,
		Size:      r.Size,
		CreatedAt: r.CreatedAt.UTC().Truncate(time.Second),
	}
	if len(r.Sealed) > 0 {
		p.Sealed = r.Sealed
	} else {
		p.Content = r.Content
	}
	return p
}

func fromNoteRevisionPayload(id string, p noteRevisionPayload) NoteRevisionSyncRow {
	return NoteRevisionSyncRow{
		ID:        id,
		NoteID:    p.NoteID,
		Title:     p.Title,
		Icon:      p.Icon,
		Content:   p.Content,
		Sealed:    p.Sealed,
		Hash:      p.Hash,
		Kind:      p.Kind,
		Label:     p.Label,
		Size:      p.Size,
		CreatedAt: p.CreatedAt.UTC().Truncate(time.Second),
	}
}

type noteReadingPayload struct {
	NoteID         string    `json:"note_id"`
	ClientID       string    `json:"client_id"`
	ClientLabel    string    `json:"client_label,omitempty"`
	ParagraphIndex int       `json:"paragraph_index,omitempty"`
	ScrollRatio    float64   `json:"scroll_ratio,omitempty"`
	AnchorID       string    `json:"anchor_id,omitempty"`
	VisitCount     int       `json:"visit_count"`
	LastVisitedAt  time.Time `json:"last_visited_at"`
	ClearEpoch     int64     `json:"clear_epoch,omitempty"`
}

func toNoteReadingPayload(r ReadingProgress) noteReadingPayload {
	ratio := math.Round(r.ScrollRatio*10000) / 10000
	return noteReadingPayload{
		NoteID:         r.NoteID,
		ClientID:       r.ClientID,
		ClientLabel:    r.ClientLabel,
		ParagraphIndex: r.ParagraphIndex,
		ScrollRatio:    ratio,
		AnchorID:       r.AnchorID,
		VisitCount:     r.VisitCount,
		LastVisitedAt:  r.LastVisitedAt.UTC().Truncate(time.Second),
		ClearEpoch:     r.ClearEpoch,
	}
}

func fromNoteReadingPayload(entityID string, p noteReadingPayload, updatedAt time.Time) ReadingProgress {
	return ReadingProgress{
		EntityID:       entityID,
		NoteID:         p.NoteID,
		ClientID:       p.ClientID,
		ClientLabel:    p.ClientLabel,
		ParagraphIndex: p.ParagraphIndex,
		ScrollRatio:    p.ScrollRatio,
		AnchorID:       p.AnchorID,
		VisitCount:     p.VisitCount,
		LastVisitedAt:  p.LastVisitedAt.UTC().Truncate(time.Second),
		ClearEpoch:     p.ClearEpoch,
		UpdatedAt:      updatedAt.UTC().Truncate(time.Second),
	}
}

type noteSavedViewPayload struct {
	Name      string    `json:"name"`
	Icon      string    `json:"icon,omitempty"`
	Query     string    `json:"query,omitempty"`
	FolderID  string    `json:"folder_id,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	SortBy    string    `json:"sort_by,omitempty"`
	SortOrder int       `json:"sort_order,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

func toNoteSavedViewPayload(v SavedView) noteSavedViewPayload {
	return noteSavedViewPayload{
		Name:      v.Name,
		Icon:      v.Icon,
		Query:     v.Query,
		FolderID:  v.FolderID,
		Tags:      NormalizeNoteTags(v.Tags),
		SortBy:    v.SortBy,
		SortOrder: v.SortOrder,
		CreatedAt: v.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromNoteSavedViewPayload(id string, p noteSavedViewPayload, updatedAt time.Time) SavedView {
	return SavedView{
		ID:        id,
		Name:      p.Name,
		Icon:      p.Icon,
		Query:     p.Query,
		FolderID:  p.FolderID,
		Tags:      NormalizeNoteTags(p.Tags),
		SortBy:    p.SortBy,
		SortOrder: p.SortOrder,
		CreatedAt: p.CreatedAt.UTC().Truncate(time.Second),
		UpdatedAt: updatedAt.UTC().Truncate(time.Second),
	}
}

type notePrefPayload struct {
	Key       string `json:"key"`
	Platform  string `json:"platform"`
	ValueJSON string `json:"value_json"`
}

func toNotePrefPayload(p NotePref) notePrefPayload {
	plat := p.Platform
	if plat == "" {
		plat = "all"
	}
	return notePrefPayload{Key: p.Key, Platform: plat, ValueJSON: p.ValueJSON}
}

func splitNotePrefEntityID(entityID string) (string, string) {
	if idx := strings.LastIndex(entityID, ":"); idx > 0 {
		return entityID[:idx], entityID[idx+1:]
	}
	return entityID, "all"
}

type noteCapturePayload struct {
	// 原请求指纹随收件箱条目和完整备份往返，跨端重放可识别误用的同一捕获 ID。
	RequestHash  string    `json:"request_hash,omitempty"`
	NoteID       string    `json:"note_id"`
	AnchorID     string    `json:"anchor_id,omitempty"`
	CapturedDate string    `json:"captured_date,omitempty"`
	Source       string    `json:"source"`
	SourceURL    string    `json:"source_url,omitempty"`
	SourceTitle  string    `json:"source_title,omitempty"`
	Status       string    `json:"status"`
	ReopenEpoch  int64     `json:"reopen_epoch,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
}

func toNoteCapturePayload(c CaptureItem) noteCapturePayload {
	return noteCapturePayload{
		RequestHash:  c.RequestHash,
		NoteID:       c.NoteID,
		AnchorID:     c.AnchorID,
		CapturedDate: c.CapturedDate,
		Source:       c.Source,
		SourceURL:    c.SourceURL,
		SourceTitle:  c.SourceTitle,
		Status:       c.Status,
		ReopenEpoch:  c.ReopenEpoch,
		CreatedAt:    c.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromNoteCapturePayload(id string, p noteCapturePayload, updatedAt time.Time) CaptureItem {
	return CaptureItem{
		RequestHash:  p.RequestHash,
		ID:           id,
		NoteID:       p.NoteID,
		AnchorID:     p.AnchorID,
		CapturedDate: p.CapturedDate,
		Source:       p.Source,
		SourceURL:    p.SourceURL,
		SourceTitle:  p.SourceTitle,
		Status:       p.Status,
		ReopenEpoch:  p.ReopenEpoch,
		CreatedAt:    p.CreatedAt.UTC().Truncate(time.Second),
		UpdatedAt:    updatedAt.UTC().Truncate(time.Second),
	}
}

type noteCaptureActionPayload struct {
	CaptureID      string    `json:"capture_id"`
	ReopenEpoch    int64     `json:"reopen_epoch,omitempty"`
	ActionKind     string    `json:"action_kind"`
	TargetNoteID   string    `json:"target_note_id,omitempty"`
	TargetAnchorID string    `json:"target_anchor_id,omitempty"`
	ResultSummary  string    `json:"result_summary,omitempty"`
	Undone         bool      `json:"undone,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
}

func toNoteCaptureActionPayload(a CaptureAction) noteCaptureActionPayload {
	return noteCaptureActionPayload{
		CaptureID:      a.CaptureID,
		ReopenEpoch:    a.ReopenEpoch,
		ActionKind:     a.ActionKind,
		TargetNoteID:   a.TargetNoteID,
		TargetAnchorID: a.TargetAnchorID,
		ResultSummary:  a.ResultSummary,
		Undone:         a.Undone,
		CreatedAt:      a.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromNoteCaptureActionPayload(id string, p noteCaptureActionPayload, updatedAt time.Time) CaptureAction {
	return CaptureAction{
		ID:             id,
		CaptureID:      p.CaptureID,
		ReopenEpoch:    p.ReopenEpoch,
		ActionKind:     p.ActionKind,
		TargetNoteID:   p.TargetNoteID,
		TargetAnchorID: p.TargetAnchorID,
		ResultSummary:  p.ResultSummary,
		Undone:         p.Undone,
		CreatedAt:      p.CreatedAt.UTC().Truncate(time.Second),
		UpdatedAt:      updatedAt.UTC().Truncate(time.Second),
	}
}

type noteAttachmentPayload struct {
	NoteID          string    `json:"note_id,omitempty"`
	Filename        string    `json:"filename,omitempty"`
	OriginalName    string    `json:"original_name,omitempty"`
	Kind            string    `json:"kind"`
	MimeType        string    `json:"mime_type,omitempty"`
	SizeBytes       int64     `json:"size_bytes"`
	SHA256          string    `json:"sha256,omitempty"`
	ProtectionScope string    `json:"protection_scope"`
	ExternalURL     string    `json:"external_url,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func toNoteAttachmentPayload(a NoteAttachment) noteAttachmentPayload {
	scope := a.ProtectionScope
	if scope == "" {
		scope = "plain"
	}
	kind := a.Kind
	if kind == "" {
		kind = "file"
	}
	return noteAttachmentPayload{
		NoteID:          a.NoteID,
		Filename:        a.Filename,
		OriginalName:    a.OriginalName,
		Kind:            kind,
		MimeType:        a.MimeType,
		SizeBytes:       a.SizeBytes,
		SHA256:          a.SHA256,
		ProtectionScope: scope,
		ExternalURL:     a.ExternalURL,
		CreatedAt:       a.CreatedAt.UTC().Truncate(time.Second),
	}
}

func fromNoteAttachmentPayload(id string, p noteAttachmentPayload, updatedAt time.Time) NoteAttachment {
	return NoteAttachment{
		ID:              id,
		NoteID:          p.NoteID,
		Filename:        p.Filename,
		OriginalName:    p.OriginalName,
		Kind:            p.Kind,
		MimeType:        p.MimeType,
		SizeBytes:       p.SizeBytes,
		SHA256:          p.SHA256,
		ProtectionScope: p.ProtectionScope,
		ExternalURL:     p.ExternalURL,
		CreatedAt:       p.CreatedAt.UTC().Truncate(time.Second),
		UpdatedAt:       updatedAt.UTC().Truncate(time.Second),
	}
}

func toNoteDiagramPayload(d NoteDiagram) noteDiagramPayload {
	aad := d.LockAAD
	if d.LockIter == 0 || aad == d.ID {
		aad = ""
	}
	var delAt *time.Time
	if d.DeletedAt != nil && !d.DeletedAt.IsZero() {
		t := d.DeletedAt.UTC().Truncate(time.Second)
		delAt = &t
	}
	kind := d.Kind
	if kind == "" {
		kind = "x6"
	}
	p := noteDiagramPayload{
		NoteID:    d.NoteID,
		Kind:      kind,
		Width:     d.Width,
		Height:    d.Height,
		LockIter:  d.LockIter,
		LockSalt:  d.LockSalt,
		LockData:  d.LockData,
		LockAAD:   aad,
		DeletedAt: delAt,
		CreatedAt: d.CreatedAt.UTC().Truncate(time.Second),
	}
	if d.LockIter == 0 {
		p.Title = d.Title
		p.SceneJSON = d.SceneJSON
		p.PreviewSVG = d.PreviewSVG
	}
	return p
}

func fromNoteDiagramPayload(id string, p noteDiagramPayload, updatedAt time.Time) NoteDiagram {
	kind := p.Kind
	if kind == "" {
		kind = "x6"
	}
	return NoteDiagram{
		ID:         id,
		NoteID:     p.NoteID,
		Title:      p.Title,
		Kind:       kind,
		SceneJSON:  p.SceneJSON,
		PreviewSVG: p.PreviewSVG,
		Width:      p.Width,
		Height:     p.Height,
		Locked:     p.LockIter > 0,
		LockIter:   p.LockIter,
		LockSalt:   p.LockSalt,
		LockData:   p.LockData,
		LockAAD:    p.LockAAD,
		DeletedAt:  p.DeletedAt,
		CreatedAt:  p.CreatedAt,
		UpdatedAt:  updatedAt,
	}
}

func toNoteDigestPayload(d NoteDigest) noteDigestPayload {
	themes := d.Themes
	if themes == nil {
		themes = []string{}
	}
	hints := d.GoalHints
	if hints == nil {
		hints = []string{}
	}
	sigs := d.DailySignals
	if sigs == nil {
		sigs = []string{}
	}
	return noteDigestPayload{
		ContentHash:   d.ContentHash,
		Summary:       d.Summary,
		Themes:        themes,
		GoalHints:     hints,
		DailySignals:  sigs,
		SourceLocked:  d.SourceLocked,
		NoteUpdatedAt: d.NoteUpdatedAt.UTC().Truncate(time.Second),
		DigestedAt:    d.DigestedAt.UTC().Truncate(time.Second),
	}
}

func fromNoteDigestPayload(noteID string, p noteDigestPayload, updatedAt time.Time) NoteDigest {
	return NoteDigest{
		NoteID:        noteID,
		ContentHash:   p.ContentHash,
		Summary:       p.Summary,
		Themes:        p.Themes,
		GoalHints:     p.GoalHints,
		DailySignals:  p.DailySignals,
		SourceLocked:  p.SourceLocked,
		NoteUpdatedAt: p.NoteUpdatedAt,
		DigestedAt:    p.DigestedAt,
		UpdatedAt:     updatedAt,
	}
}

func toNotePayload(r NoteSyncRow) notePayload {
	aad := r.LockAAD
	if r.LockIter == 0 || aad == r.ID {
		aad = ""
	}
	var delAt *time.Time
	var batch, device string
	if r.DeletedAt != nil && !r.DeletedAt.IsZero() {
		t := r.DeletedAt.UTC().Truncate(time.Second)
		delAt = &t
		batch = r.TrashBatch
		device = r.TrashDevice
	}
	return notePayload{
		ParentID:    r.ParentID,
		Title:       r.Title,
		Icon:        r.Icon,
		Content:     r.Content,
		Pinned:      r.Pinned,
		SortOrder:   r.SortOrder,
		AIExclude:   r.AIExclude,
		Tags:        NormalizeNoteTags(r.Tags),
		LockIter:    r.LockIter,
		LockSalt:    r.LockSalt,
		LockData:    r.LockData,
		LockAAD:     aad,
		DeletedAt:   delAt,
		TrashBatch:  batch,
		TrashDevice: device,
		CreatedAt:   r.CreatedAt.UTC().Truncate(time.Second),
	}
}

func rowFromPayload(id string, p notePayload, updatedAt time.Time) NoteSyncRow {
	return NoteSyncRow{
		ID: id, ParentID: p.ParentID, Title: p.Title, Icon: p.Icon,
		Content: p.Content, Pinned: p.Pinned, SortOrder: p.SortOrder, AIExclude: p.AIExclude, Tags: p.Tags,
		LockIter: p.LockIter, LockSalt: p.LockSalt, LockData: p.LockData, LockAAD: p.LockAAD,
		DeletedAt: p.DeletedAt, TrashBatch: p.TrashBatch, TrashDevice: p.TrashDevice,
		CreatedAt: p.CreatedAt, UpdatedAt: updatedAt,
	}
}

func noteBodyHash(p notePayload) string {
	h, _ := syncer.CanonicalHash(struct {
		Content  string `json:"content"`
		LockIter int    `json:"lock_iter,omitempty"`
		LockSalt []byte `json:"lock_salt,omitempty"`
		LockData []byte `json:"lock_data,omitempty"`
		LockAAD  string `json:"lock_aad,omitempty"`
	}{
		Content:  p.Content,
		LockIter: p.LockIter,
		LockSalt: p.LockSalt,
		LockData: p.LockData,
		LockAAD:  p.LockAAD,
	})
	return h
}

// ExportAll 根据 ctx（context.Context，是否已准备归档）与 opts（导出选项）返回记录或读取错误。
// 正常同步绝不隐式携带关闭的修订和原件，归档专用记录仅在宿主显式要求的请求中返回。
func (a *NotesAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if recs, ok := ctx.Value(archiveKey{a}).([]syncer.ChangeRecord); ok {
		return recs, nil
	}
	return a.exportLive(opts)
}

// exportLive 使用 opts（导出选项）读取普通同步记录，返回记录和查询错误，不写入 Outbox。
func (a *NotesAdapter) exportLive(opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	rows, err := a.st.ListAllNotesForSync()
	if err != nil {
		return nil, err
	}
	states := map[string]wbstore.SyncState{}
	list, err := a.st.ListSyncStates(SyncModNotes)
	if err != nil {
		return nil, err
	}
	{
		for _, st := range list {
			if st.EntityType == "note" {
				states[st.EntityID] = st
			}
		}
	}
	out := make([]syncer.ChangeRecord, 0, len(rows)+1)
	for _, r := range rows {
		p := toNotePayload(r)
		raw, err := json.Marshal(p)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(p)
		if err != nil {
			return nil, err
		}
		var prev *wbstore.SyncState
		if st, ok := states[r.ID]; ok {
			prev = &st
			// Baselines written before field merging existed: fill them in while the note is unchanged.
			if st.BaseHash == h && !st.LocalDirty && !st.Deleted && !hasNoteFieldBase(prev) {
				st.FieldHLCs = noteFieldBase(p, func(string, string) string { return st.BaseHLC })
				a.st.BackfillSyncFieldHLCs(st)
			}
		}
		out = append(out, syncer.ChangeRecord{
			EntityType: "note",
			EntityID:   r.ID,
			FieldHLCs:  exportNoteFields(p, prev),
			Hash:       h,
			Payload:    raw,
		})
	}
	ns, err := a.st.GetNotesSettings()
	if err != nil {
		return nil, err
	}
	{
		tp := typographyPayload(ns)
		raw, _ := json.Marshal(tp)
		h, _ := syncer.CanonicalHash(tp)
		out = append(out, syncer.ChangeRecord{
			EntityType: "settings",
			EntityID:   "typography",
			Hash:       h,
			Payload:    raw,
		})
	}
	digests, err := a.st.ListNoteDigests(0)
	if err != nil {
		return nil, err
	}
	{
		for _, d := range digests {
			// Guard locked note summaries behind sync_credentials so devices without unlock credentials
			// never receive plaintext AI extractions of password-locked notes (AGENTS.md §1.2-4).
			if d.SourceLocked && !opts.IncludeCredentials {
				continue
			}
			dp := toNoteDigestPayload(d)
			raw, _ := json.Marshal(dp)
			h, _ := syncer.CanonicalHash(dp)
			out = append(out, syncer.ChangeRecord{
				EntityType: "note_digest",
				EntityID:   d.NoteID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	diagrams, err := a.st.ListAllNoteDiagrams(true)
	if err != nil {
		return nil, err
	}
	{
		for _, d := range diagrams {
			dp := toNoteDiagramPayload(d)
			raw, err := json.Marshal(dp)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(dp)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "note_diagram",
				EntityID:   d.ID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	// 历史修订实时同步默认关闭；开启后才纳入常规 ExportAll，关闭时不导出也不发墓碑。
	if ns.SyncRevisions {
		revs, rerr := a.st.ListAllNoteRevisionsForSync()
		if rerr != nil {
			return nil, rerr
		}
		{
			for _, rev := range revs {
				rp := toNoteRevisionPayload(rev)
				raw, err := json.Marshal(rp)
				if err != nil {
					return nil, err
				}
				h, err := syncer.CanonicalHash(rp)
				if err != nil {
					return nil, err
				}
				out = append(out, syncer.ChangeRecord{
					EntityType: "revision",
					EntityID:   rev.ID,
					Hash:       h,
					Payload:    raw,
				})
			}
		}
	}
	// Phase 3：便携偏好、智能视图与分端阅读进度接入 notes 同步模块。
	prefs, perr := a.st.ListAllNotePrefs()
	if perr != nil {
		return nil, perr
	}
	{
		for _, pf := range prefs {
			pp := toNotePrefPayload(pf)
			raw, err := json.Marshal(pp)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(pp)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "note_pref",
				EntityID:   NotePrefEntityID(pf.Key, pf.Platform),
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	views, verr := a.st.ListSavedViews()
	if verr != nil {
		return nil, verr
	}
	{
		for _, v := range views {
			vp := toNoteSavedViewPayload(v)
			raw, err := json.Marshal(vp)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(vp)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "saved_view",
				EntityID:   v.ID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	readings, rerr := a.st.ListAllReadingForSync()
	if rerr != nil {
		return nil, rerr
	}
	{
		for _, r := range readings {
			rp := toNoteReadingPayload(r)
			raw, err := json.Marshal(rp)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(rp)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "reading",
				EntityID:   r.EntityID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	// Phase 4：统一收件箱条目与确定性整理动作接入 notes 同步模块。
	caps, cerr := a.st.ListAllCapturesForSync()
	if cerr != nil {
		return nil, cerr
	}
	{
		for _, c := range caps {
			cp := toNoteCapturePayload(c)
			raw, err := json.Marshal(cp)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(cp)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "capture",
				EntityID:   c.ID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	acts, aerr := a.st.ListAllCaptureActionsForSync()
	if aerr != nil {
		return nil, aerr
	}
	{
		for _, act := range acts {
			ap := toNoteCaptureActionPayload(act)
			raw, err := json.Marshal(ap)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(ap)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "capture_action",
				EntityID:   act.ID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	// Phase 5：附件便携元信息（不含本机 offline_pinned / blob_synced 状态）。
	atts, aerr := a.st.ListAllAttachmentsForSync()
	if aerr != nil {
		return nil, aerr
	}
	{
		for _, att := range atts {
			ap := toNoteAttachmentPayload(att)
			raw, err := json.Marshal(ap)
			if err != nil {
				return nil, err
			}
			h, err := syncer.CanonicalHash(ap)
			if err != nil {
				return nil, err
			}
			out = append(out, syncer.ChangeRecord{
				EntityType: "attachment",
				EntityID:   att.ID,
				Hash:       h,
				Payload:    raw,
			})
		}
	}
	return out, nil
}

// NotesSyncProtocolVersion 表示当前 notes 同步适配器支持的最高载荷版本号。
const NotesSyncProtocolVersion = 1

// syncPayloadVersionProbe 用于在反序列化前检查远端载荷是否声明了更高协议版本。
type syncPayloadVersionProbe struct {
	SchemaVersion int `json:"schema_version,omitempty"`
	V             int `json:"_v,omitempty"`
}

// unsupportedPayloadVersion 报告 payload 是否声明了当前版本不支持的协议版本。
func unsupportedPayloadVersion(payload json.RawMessage) bool {
	if len(bytes.TrimSpace(payload)) == 0 {
		return false
	}
	var p syncPayloadVersionProbe
	if err := json.Unmarshal(payload, &p); err != nil {
		return false
	}
	return p.SchemaVersion > NotesSyncProtocolVersion || p.V > NotesSyncProtocolVersion
}

// isKnownNotesEntityType 报告 entityType 是否属于当前版本显式支持的同步实体类型。
func isKnownNotesEntityType(entityType string) bool {
	switch entityType {
	case "note", "settings", "note_digest", "note_diagram", "revision", "reading", "saved_view", "note_pref", "capture", "capture_action", "attachment":
		return true
	default:
		return false
	}
}

func (a *NotesAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "settings":
		ns, err := a.st.GetNotesSettings()
		if err != nil {
			return nil, err
		}
		tp := typographyPayload(ns)
		raw, _ := json.Marshal(tp)
		h, _ := syncer.CanonicalHash(tp)
		return &syncer.ChangeRecord{EntityType: "settings", EntityID: "typography", Hash: h, Payload: raw}, nil
	case "note_digest":
		d, err := a.st.GetNoteDigest(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if d.SourceLocked && !opts.IncludeCredentials {
			return nil, nil
		}
		dp := toNoteDigestPayload(*d)
		raw, _ := json.Marshal(dp)
		h, _ := syncer.CanonicalHash(dp)
		return &syncer.ChangeRecord{EntityType: "note_digest", EntityID: d.NoteID, Hash: h, Payload: raw}, nil
	case "note_diagram":
		d, err := a.st.GetNoteDiagram(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		dp := toNoteDiagramPayload(*d)
		raw, err := json.Marshal(dp)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(dp)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "note_diagram", EntityID: d.ID, Hash: h, Payload: raw}, nil
	case "revision":
		ns, serr := a.st.GetNotesSettings()
		if serr != nil || !ns.SyncRevisions {
			return nil, nil
		}
		rev, err := a.st.GetNoteRevisionForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rp := toNoteRevisionPayload(*rev)
		raw, err := json.Marshal(rp)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(rp)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "revision", EntityID: rev.ID, Hash: h, Payload: raw}, nil
	case "note_pref":
		k, plat := splitNotePrefEntityID(entityID)
		pf, err := a.st.GetNotePref(k, plat)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		pp := toNotePrefPayload(*pf)
		raw, err := json.Marshal(pp)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(pp)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "note_pref", EntityID: NotePrefEntityID(pf.Key, pf.Platform), Hash: h, Payload: raw}, nil
	case "saved_view":
		v, err := a.st.GetSavedView(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		vp := toNoteSavedViewPayload(*v)
		raw, err := json.Marshal(vp)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(vp)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "saved_view", EntityID: v.ID, Hash: h, Payload: raw}, nil
	case "reading":
		r, err := a.st.GetReadingForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rp := toNoteReadingPayload(*r)
		raw, err := json.Marshal(rp)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(rp)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "reading", EntityID: r.EntityID, Hash: h, Payload: raw}, nil
	case "capture":
		c, err := a.st.GetCapture(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		cp := toNoteCapturePayload(*c)
		raw, err := json.Marshal(cp)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(cp)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "capture", EntityID: c.ID, Hash: h, Payload: raw}, nil
	case "capture_action":
		act, err := a.st.GetCaptureActionForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		ap := toNoteCaptureActionPayload(*act)
		raw, err := json.Marshal(ap)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(ap)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "capture_action", EntityID: act.ID, Hash: h, Payload: raw}, nil
	case "attachment":
		att, err := a.st.GetAttachment(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		ap := toNoteAttachmentPayload(*att)
		raw, err := json.Marshal(ap)
		if err != nil {
			return nil, err
		}
		h, err := syncer.CanonicalHash(ap)
		if err != nil {
			return nil, err
		}
		return &syncer.ChangeRecord{EntityType: "attachment", EntityID: att.ID, Hash: h, Payload: raw}, nil
	case "note":
		r, err := a.st.GetNoteForSync(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		p := toNotePayload(*r)
		raw, _ := json.Marshal(p)
		h, _ := syncer.CanonicalHash(p)
		prev, _ := a.st.GetSyncState(SyncModNotes, "note", r.ID)
		return &syncer.ChangeRecord{
			EntityType: "note",
			EntityID:   r.ID,
			FieldHLCs:  exportNoteFields(p, prev),
			Hash:       h,
			Payload:    raw,
		}, nil
	default:
		// 显式忽略未知实体类型，避免误落到 note 分支。
		return nil, nil
	}
}

func bodyDiffers(a, b notePayload) bool {
	if a.Content != b.Content || a.LockIter != b.LockIter || a.LockAAD != b.LockAAD {
		return true
	}
	return !bytes.Equal(a.LockData, b.LockData) || !bytes.Equal(a.LockSalt, b.LockSalt)
}

// ApplyRemote 根据上下文、rec（syncer.ChangeRecord，远端变更）、base（*wbstore.SyncState，本机基线）及
// opts（syncer.ApplyOpts，设备与权限选项）合入变更。返回应用结果与错误，解码或存储失败交给同步引擎处理。
func (a *NotesAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	// 显式类型与协议版本检查：未知类型（含墓碑）或更高版本载荷绝不落入 note 写删分支。
	if !isKnownNotesEntityType(rec.EntityType) {
		return syncer.ApplyResult{Applied: false}, nil
	}
	if !rec.Deleted && unsupportedPayloadVersion(rec.Payload) {
		return syncer.ApplyResult{Applied: false}, nil
	}

	if rec.EntityType == "attachment" {
		if rec.Deleted {
			if err := a.st.SyncDeleteAttachment(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var ap noteAttachmentPayload
		if err := json.Unmarshal(rec.Payload, &ap); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetAttachment(rec.EntityID); err == nil && cur != nil {
			if lh, _ := syncer.CanonicalHash(toNoteAttachmentPayload(*cur)); lh == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertAttachment(fromNoteAttachmentPayload(rec.EntityID, ap, syncer.RecordTime(rec))); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType == "capture" {
		if rec.Deleted {
			if err := a.st.SyncDeleteCapture(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var cp noteCapturePayload
		if err := json.Unmarshal(rec.Payload, &cp); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetCapture(rec.EntityID); err == nil && cur != nil {
			if cp.ReopenEpoch < cur.ReopenEpoch {
				// 晚到的旧代次完成事件不能再次移出已重新入箱的条目。
				return syncer.ApplyResult{Applied: false}, nil
			}
			if lh, _ := syncer.CanonicalHash(toNoteCapturePayload(*cur)); lh == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertCapture(fromNoteCapturePayload(rec.EntityID, cp, syncer.RecordTime(rec))); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType == "capture_action" {
		if rec.Deleted {
			if err := a.st.SyncDeleteCaptureAction(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var ap noteCaptureActionPayload
		if err := json.Unmarshal(rec.Payload, &ap); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetCaptureActionForSync(rec.EntityID); err == nil && cur != nil {
			if lh, _ := syncer.CanonicalHash(toNoteCaptureActionPayload(*cur)); lh == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertCaptureAction(fromNoteCaptureActionPayload(rec.EntityID, ap, syncer.RecordTime(rec))); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType == "note_pref" {
		if rec.Deleted {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var pp notePrefPayload
		if err := json.Unmarshal(rec.Payload, &pp); err != nil {
			return syncer.ApplyResult{}, err
		}
		if pp.Key == "" {
			pp.Key, pp.Platform = splitNotePrefEntityID(rec.EntityID)
		}
		// 专注偏好各自独立，按项比较本机未提交的实际修改时钟，避免用旧基线覆盖离线编辑。
		// 隐私清除代次另有单调递增规则，不能与这里的普通开关混用。
		if strings.HasPrefix(pp.Key, focusPrefix) || strings.HasPrefix(rec.EntityID, focusPrefix) {
			if pp.Platform != "all" || !strings.HasPrefix(pp.Key, focusPrefix) || NotePrefEntityID(pp.Key, pp.Platform) != rec.EntityID {
				return syncer.ApplyResult{}, errors.New("专注偏好的同步键与内容不符")
			}
			return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
				Module: SyncModNotes, EntityType: "note_pref", Rec: rec, Base: base, Opts: opts,
				// 无参数。单次查询无需加锁，返回存在标志、哈希、原文、冲突标签和读取错误。
				LoadLocal: func() (bool, string, json.RawMessage, string, error) {
					cur, err := a.st.GetNotePref(pp.Key, pp.Platform)
					if errors.Is(err, ErrNotFound) {
						return false, "", nil, "", nil
					}
					if err != nil {
						return false, "", nil, "", err
					}
					raw, hash := syncer.MarshalAndHash(toNotePrefPayload(*cur))
					return true, hash, raw, "专注写作 · " + pp.Key, nil
				},
				// 无参数。远端单行覆盖不再投递，同步引擎接收是否应用和数据库错误。
				ApplyRemote: func() (bool, error) {
					err := a.st.SyncUpsertNotePref(NotePref{Key: pp.Key, Platform: pp.Platform, ValueJSON: pp.ValueJSON, UpdatedAt: syncer.RecordTime(rec)})
					return err == nil, err
				},
			})
		}
		if cur, err := a.st.GetNotePref(pp.Key, pp.Platform); err == nil && cur != nil {
			if lh, _ := syncer.CanonicalHash(toNotePrefPayload(*cur)); lh == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertNotePref(NotePref{Key: pp.Key, Platform: pp.Platform, ValueJSON: pp.ValueJSON, UpdatedAt: syncer.RecordTime(rec)}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType == "saved_view" {
		var vp noteSavedViewPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &vp); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module:     SyncModNotes,
			EntityType: "saved_view",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetSavedView(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toNoteSavedViewPayload(*cur)
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return vp.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertSavedView(fromNoteSavedViewPayload(rec.EntityID, vp, syncer.RecordTime(rec)))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteSavedView(rec.EntityID) },
		})
	}

	if rec.EntityType == "reading" {
		if rec.Deleted {
			if err := a.st.SyncDeleteReading(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var rp noteReadingPayload
		if err := json.Unmarshal(rec.Payload, &rp); err != nil {
			return syncer.ApplyResult{}, err
		}
		// 忽略早于当前全局清除代次的离线阅读记录，防止清空后复活。
		if curEpoch := a.st.ReadingClearEpoch(); rp.ClearEpoch < curEpoch {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if cur, err := a.st.GetReadingForSync(rec.EntityID); err == nil && cur != nil {
			if lh, _ := syncer.CanonicalHash(toNoteReadingPayload(*cur)); lh == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertReading(fromNoteReadingPayload(rec.EntityID, rp, syncer.RecordTime(rec))); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType == "revision" {
		if rec.Deleted {
			if err := a.st.SyncDeleteNoteRevision(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
		}
		// 仅当本机开启历史修订同步时才合入远端实时推送的修订；关闭时跳过且不发墓碑。
		if ns, serr := a.st.GetNotesSettings(); serr != nil || !ns.SyncRevisions {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var rp noteRevisionPayload
		if err := json.Unmarshal(rec.Payload, &rp); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetNoteRevisionForSync(rec.EntityID); err == nil && cur != nil {
			if lh, _ := syncer.CanonicalHash(toNoteRevisionPayload(*cur)); lh == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertNoteRevision(fromNoteRevisionPayload(rec.EntityID, rp)); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.EntityType == "note_diagram" {
		var p noteDiagramPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module:     SyncModNotes,
			EntityType: "note_diagram",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetNoteDiagram(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toNoteDiagramPayload(*cur)
				raw, h := syncer.MarshalAndHash(lp)
				lbl := cur.Title
				if lbl == "" {
					lbl = "绘图画板"
				}
				return true, h, raw, lbl, nil
			},
			RemoteLabel: func() string {
				if p.Title != "" {
					return p.Title
				}
				return "绘图画板"
			},
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertNoteDiagram(fromNoteDiagramPayload(rec.EntityID, p, syncer.RecordTime(rec)))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteNoteDiagram(rec.EntityID) },
		})
	}

	if rec.EntityType == "note_digest" {
		var p noteDigestPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			// Guard: never write plaintext summaries of password-locked notes when sync_credentials is off.
			if p.SourceLocked && !opts.IncludeCredentials {
				return syncer.ApplyResult{Applied: false}, nil
			}
			// Guard: never resurrect a digest for a note (or subtree) explicitly excluded on this device.
			if excl, err := a.st.ListAIExcludedNoteIDs(); err == nil && excl[rec.EntityID] {
				_ = a.st.SyncDeleteNoteDigest(rec.EntityID)
				a.st.notifyDigestsChanged([]string{rec.EntityID}, true)
				return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
			}
		}
		res, err := syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module:     SyncModNotes,
			EntityType: "note_digest",
			Rec:        rec,
			Base:       base,
			Opts:       opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetNoteDigest(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toNoteDigestPayload(*cur)
				raw, h := syncer.MarshalAndHash(lp)
				return true, h, raw, rec.EntityID, nil
			},
			RemoteLabel: func() string { return "笔记 AI 摘要" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertNoteDigest(fromNoteDigestPayload(rec.EntityID, p, syncer.RecordTime(rec)))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteNoteDigest(rec.EntityID) },
		})
		if err == nil && res.Applied && rec.Deleted {
			a.st.notifyDigestsChanged([]string{rec.EntityID}, true)
		}
		return res, err
	}

	if rec.EntityType == "settings" {
		ns, _ := a.st.GetNotesSettings()
		localTP := typographyPayload(ns)
		localHash, _ := syncer.CanonicalHash(localTP)
		localRaw, _ := json.Marshal(localTP)
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   a.st.HasAppSetting("notes"),
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
		})
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: dec.BestHLC}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModNotes, EntityType: "settings", EntityID: "typography",
					Kind: dec.ConflictKind, Winner: "local", Label: "笔记排版外观",
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf}, nil
		case syncer.DecisionApplyRemote:
			var tp notesTypographyPayload
			if err := json.Unmarshal(rec.Payload, &tp); err != nil {
				return syncer.ApplyResult{}, err
			}
			if err := a.st.SyncSaveNotesTypography(tp.store()); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModNotes, EntityType: "settings", EntityID: "typography",
					Kind: dec.ConflictKind, Winner: "remote", Label: "笔记排版外观",
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf, NotifyChange: true}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil
	}

	localRow, err := a.st.GetNoteForSync(rec.EntityID)
	if errors.Is(err, ErrNotFound) {
		localRow = nil
	} else if err != nil {
		return syncer.ApplyResult{}, err
	}

	recTime := syncer.RecordTime(rec)
	localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)

	if rec.Deleted {
		if localRow != nil {
			localP := toNotePayload(*localRow)
			localHash, _ := syncer.CanonicalHash(localP)
			localRaw, _ := json.Marshal(localP)
			curBodyHash := noteBodyHash(localP)
			prevBodyHash := ""
			if base != nil {
				prevBodyHash = base.FieldHLCs["body_hash"]
			}
			// Edit-Wins over remote permanent purge when local has a substantive unpushed/concurrent
			// body edit (active note whose body hash changed since baseline). Pure trash-restore
			// without body edit yields to permanent purge while preserving a 7-day local safety revision.
			localActiveBodyEdited := localP.DeletedAt == nil &&
				base != nil && base.LocalDirty && base.BaseHash != "" && localHash != base.BaseHash &&
				(prevBodyHash != "" && curBodyHash != prevBodyHash)
			if localActiveBodyEdited {
				label := localP.Title
				if label == "" {
					label = "无标题"
				}
				conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModNotes, EntityType: "note", EntityID: rec.EntityID,
					Kind: "delete_vs_edit", Winner: "local", Label: label,
					LocalPayload: localRaw, RemotePayload: nil,
					LocalHLC: localHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
				return syncer.ApplyResult{
					Applied:   false,
					NeedsPush: true,
					NewHash:   "deleted",
					NewHLC:    rec.HLC,
					Conflict:  conf,
				}, nil
			}
			dev := rec.DeviceName
			if dev == "" {
				dev = "另一设备"
			}
			_, _, _ = a.st.SaveNoteRevision(localRow.ID, localRow.Title, localRow.Icon, localRow.Content, localRow.LockData, "sync", "远端彻底删除前备份 · "+dev)
		}
		if a.OnNotePurged != nil {
			a.OnNotePurged(rec.EntityID)
		}
		if err := a.st.SyncDeleteNote(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	var remote notePayload
	if err := json.Unmarshal(rec.Payload, &remote); err != nil {
		return syncer.ApplyResult{}, err
	}

	// Local note does not exist: check if it was purged offline vs genuinely brand new.
	if localRow == nil {
		if base != nil && base.Deleted {
			// Stale remote edit older than our pre-delete baseline -> do NOT resurrect!
			if base.BaseHLC != "" && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			// Concurrent remote edit vs local offline purge -> Edit-Wins! Restore remote note & log conflict.
			if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, recTime)); err != nil {
				return syncer.ApplyResult{}, err
			}
			label := remote.Title
			if label == "" {
				label = "无标题"
			}
			conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModNotes, EntityType: "note", EntityID: rec.EntityID,
				Kind: "delete_vs_edit", Winner: "remote", Label: label,
				LocalPayload: nil, RemotePayload: rec.Payload,
				LocalHLC: localHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf, NotifyChange: true}, nil
		}
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, recTime)); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{
			Applied:      true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NewFieldHLCs: remoteNoteFields(rec, remote),
			NotifyChange: true,
		}, nil
	}

	localP := toNotePayload(*localRow)
	localHash, _ := syncer.CanonicalHash(localP)
	localRaw, _ := json.Marshal(localP)

	// Identical content already -> converge baseline with no write!
	if localHash == rec.Hash {
		bestHLC := rec.HLC
		if base != nil && syncer.CompareHLC(base.BaseHLC, bestHLC) > 0 {
			bestHLC = base.BaseHLC
		}
		return syncer.ApplyResult{
			Applied:      true,
			NewHash:      rec.Hash,
			NewHLC:       bestHLC,
			NewFieldHLCs: remoteNoteFields(rec, localP),
		}, nil
	}

	// Three-way content-hash guard: if localHash == base.BaseHash (not deleted), local has NO
	// substantive modification even if LocalDirty was erroneously set -> clean fast-forward!
	localUnpushed := false
	switch {
	case base == nil:
		localUnpushed = false
	case base.Deleted:
		localUnpushed = true
	case base.BaseHash != "":
		localUnpushed = localHash != base.BaseHash
	default:
		localUnpushed = base.LocalDirty
	}
	bothPushedConcurrent := !localUnpushed && base != nil && base.BaseHLC != "" && rec.BaseHLC != "" && rec.BaseHLC != base.BaseHLC && base.BaseHLC != rec.HLC

	savePreSyncRev := func() {
		if bodyDiffers(localP, remote) {
			dev := rec.DeviceName
			if dev == "" {
				dev = "另一设备"
			}
			_, _, _ = a.st.SaveNoteRevision(localRow.ID, localRow.Title, localRow.Icon, localRow.Content, localRow.LockData, "sync", "同步覆盖 · "+dev)
		}
	}

	if !localUnpushed && !bothPushedConcurrent {
		// Clean fast-forward from remote.
		if base != nil && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		savePreSyncRev()
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, recTime)); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{
			Applied:      true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NewFieldHLCs: remoteNoteFields(rec, remote),
			NotifyChange: true,
		}, nil
	}

	// True local edit HLC (never synthesized via Clock.Next() after Observe!).
	if localHLC == "" && opts.Clock != nil {
		// Cold-start local note with no prior sync_state: derive deterministic HLC from its real UpdatedAt.
		t := localRow.UpdatedAt.UTC()
		if t.IsZero() {
			t = time.Now().UTC()
		}
		localHLC = syncer.HLC{WallMS: t.UnixMilli(), Counter: 0, DeviceID: opts.LocalDeviceID}.String()
	}

	// Concurrent modification: merge field by field (notes_merge.go) when the baseline allows it.
	// Baselines from older versions fall through to the whole-record rules below.
	var fm *noteMerge
	localFields := exportNoteFields(localP, base)
	if hasNoteFieldBase(base) {
		m := mergeNoteFields(rec, base, localP, remote, localHLC)
		fm = &m
	}
	if fm != nil && !fm.bodyClash {
		merged := fm.merged
		mergedHash, _ := syncer.CanonicalHash(merged)
		if mergedHash != localHash {
			if bodyDiffers(localP, merged) {
				savePreSyncRev()
			}
			at := mergedNoteTime(merged, bodyDiffers(localP, remote), localRow.UpdatedAt, recTime)
			if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, merged, at)); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		res := mergedNoteResult(rec, base, remote, mergedHash, localHash, localUnpushed, localFields)
		if fm.clash {
			side := "remote"
			if fm.keptLocal {
				side = "local"
			}
			res.Conflict = syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModNotes, EntityType: "note", EntityID: rec.EntityID,
				Kind: "field_conflict", Winner: side, Label: noteLabel(localP.Title, remote.Title),
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: localHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
		}
		return res, nil
	}

	// Check independent trash-vs-edit merge first:
	// If one side trashed the note while the other edited its body (and only one side is trashed),
	// preserve BOTH: the note stays in Trash AND keeps the edited body.
	localTrashed := localP.DeletedAt != nil
	remoteTrashed := remote.DeletedAt != nil
	if fm == nil && localTrashed != remoteTrashed && bodyDiffers(localP, remote) {
		var merged notePayload
		if localTrashed {
			// Local trashed, remote edited body: keep remote's body + local's trash metadata.
			merged = remote
			merged.DeletedAt = localP.DeletedAt
			merged.TrashBatch = localP.TrashBatch
			merged.TrashDevice = localP.TrashDevice
		} else {
			// Remote trashed, local edited body: keep local's body + remote's trash metadata.
			merged = localP
			merged.DeletedAt = remote.DeletedAt
			merged.TrashBatch = remote.TrashBatch
			merged.TrashDevice = remote.TrashDevice
		}
		savePreSyncRev()
		// Bump updated_at > deleted_at so the trash UI shows "modified after delete".
		updAt := time.Now().UTC()
		if merged.DeletedAt != nil && !updAt.After(merged.DeletedAt.Add(3*time.Second)) {
			updAt = merged.DeletedAt.Add(5 * time.Second)
		}
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, merged, updAt)); err != nil {
			return syncer.ApplyResult{}, err
		}
		// Keep NeedsPush=true so same-round subsequent remote logs don't overwrite the merged note,
		// and Step 2 (Diff & Push) propagates the merged note cleanly to peers.
		return syncer.ApplyResult{
			Applied:      true,
			NeedsPush:    true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NotifyChange: true,
		}, nil
	}

	if !bodyDiffers(localP, remote) {
		// Only metadata differed -> LWW by true HLC + conflict backup trail.
		label := localP.Title
		if label == "" {
			label = remote.Title
		}
		if syncer.CompareHLC(rec.HLC, localHLC) >= 0 {
			_ = a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, recTime))
			conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
				Module: SyncModNotes, EntityType: "note", EntityID: rec.EntityID,
				Kind: "edit_conflict", Winner: "remote", Label: label,
				LocalPayload: localRaw, RemotePayload: rec.Payload,
				LocalHLC: localHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
			})
			return syncer.ApplyResult{
				Applied:      true,
				NewHash:      rec.Hash,
				NewHLC:       rec.HLC,
				NewFieldHLCs: remoteNoteFields(rec, remote),
				Conflict:     conf,
				NotifyChange: true,
			}, nil
		}
		conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
			Module: SyncModNotes, EntityType: "note", EntityID: rec.EntityID,
			Kind: "edit_conflict", Winner: "local", Label: label,
			LocalPayload: localRaw, RemotePayload: rec.Payload,
			LocalHLC: localHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
		})
		return syncer.ApplyResult{
			Applied:      false,
			NeedsPush:    true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NewFieldHLCs: remoteNoteFields(rec, remote),
			Conflict:     conf,
		}, nil
	}

	// True concurrent body edit!
	savePreSyncRev()
	// Deterministic winner/loser selection by true HLC so the latest real edit keeps the main note
	// and both sides converge to the EXACT same main note and conflict copy ID/title/hash!
	var winner, loser notePayload
	var winnerHLC, loserHLC, loserDevice, winnerSide string
	var winnerTime time.Time

	if syncer.CompareHLC(rec.HLC, localHLC) >= 0 {
		winner, winnerHLC, winnerSide, winnerTime = remote, rec.HLC, "remote", recTime
		loser, loserHLC = localP, localHLC
		loserDevice = opts.LocalDeviceName
	} else {
		winner, winnerHLC, winnerSide, winnerTime = localP, localHLC, "local", localRow.UpdatedAt.UTC()
		loser, loserHLC = remote, rec.HLC
		loserDevice = rec.DeviceName
	}
	if loserDevice == "" {
		loserDevice = "另一设备"
	}
	// Derive loserAt strictly from loserHLC so both devices format the exact same title & created_at!
	loserAt := syncer.HLCTime(loserHLC)
	if loserAt.IsZero() {
		loserAt = recTime
	}

	// The winner decides the text; with a field baseline everything else merges on its own.
	if fm != nil {
		main := fm.merged
		copyNoteField(&main, winner, "body")
		winner = main
		winnerTime = mergedNoteTime(main, true, winnerTime, winnerTime)
	}
	winnerHash, _ := syncer.CanonicalHash(winner)

	// 1. Write winner to main note_id (if local won, local DB may already hold it).
	if winnerHash != localHash {
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, winner, winnerTime)); err != nil {
			return syncer.ApplyResult{}, err
		}
	}

	// 2. Materialize loser at deterministic UUIDv5("note-conflict", note_id, loser_hlc) so copies never multiply!
	copyID := syncer.DeterministicUUID5("note-conflict", rec.EntityID, loserHLC)
	baseTitle := loser.Title
	if baseTitle == "" {
		baseTitle = "无标题"
	}
	copyTitle := fmt.Sprintf("%s (冲突副本 · %s %s)", baseTitle, loserDevice, loserAt.UTC().Format("01-02 15:04"))
	copyLockAAD := ""
	if loser.LockIter > 0 && len(loser.LockData) > 0 {
		// Preserve the AES-GCM AAD binding from the original note so the conflict copy can still
		// be unlocked with the original note's password without re-encrypting.
		copyLockAAD = loser.LockAAD
		if copyLockAAD == "" {
			copyLockAAD = rec.EntityID
		}
	}
	copyRow := NoteSyncRow{
		ID: copyID, ParentID: winner.ParentID, Title: copyTitle, Icon: loser.Icon,
		Content: loser.Content, Pinned: false, SortOrder: loser.SortOrder, Tags: loser.Tags,
		LockIter: loser.LockIter, LockSalt: loser.LockSalt, LockData: loser.LockData, LockAAD: copyLockAAD,
		CreatedAt: loserAt.UTC().Truncate(time.Second), UpdatedAt: loserAt.UTC().Truncate(time.Second),
	}
	if err := a.st.SyncUpsertNote(copyRow); err != nil {
		return syncer.ApplyResult{}, err
	}
	copyP := toNotePayload(copyRow)
	copyRaw, _ := json.Marshal(copyP)
	copyHash, _ := syncer.CanonicalHash(copyP)

	var extra []syncer.ChangeRecord
	if localUnpushed {
		extra = append(extra, syncer.ChangeRecord{
			EntityType: "note",
			EntityID:   copyID,
			HLC:        loserHLC,
			Hash:       copyHash,
			Payload:    copyRaw,
			DeviceID:   opts.LocalDeviceID,
			DeviceName: opts.LocalDeviceName,
			At:         loserAt.UTC(),
		})
	} else {
		// Both sides already pushed their edits; both sides deterministically derive the exact same
		// conflict copy (same ID, title, created_at, hash), so record baseline to prevent re-push!
		_ = a.st.UpsertSyncState(wbstore.SyncState{
			Module:     SyncModNotes,
			EntityType: "note",
			EntityID:   copyID,
			BaseHash:   copyHash,
			BaseHLC:    loserHLC,
			LocalDirty: false,
		})
	}

	conflict := syncer.NewConflictRecord(syncer.ConflictBuildParams{
		Module:           SyncModNotes,
		EntityType:       "note",
		EntityID:         rec.EntityID,
		CopyID:           copyID,
		Kind:             "note_copy",
		Winner:           winnerSide,
		Label:            baseTitle,
		LocalPayload:     localRaw,
		RemotePayload:    rec.Payload,
		LocalHLC:         localHLC,
		RemoteHLC:        rec.HLC,
		RemoteDeviceName: rec.DeviceName,
	})

	if fm != nil {
		res := mergedNoteResult(rec, base, remote, winnerHash, localHash, localUnpushed, localFields)
		res.Conflict, res.ExtraPush = conflict, extra
		return res, nil
	}

	if winnerSide == "local" && localUnpushed {
		// Local won main note while unpushed: keep NeedsPush=true with rec.Hash as baseline so
		// Step 2 pushes our winning main note to overwrite peer's older main note cleanly!
		return syncer.ApplyResult{
			Applied:      true,
			NeedsPush:    true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NewFieldHLCs: remoteNoteFields(rec, remote),
			Conflict:     conflict,
			ExtraPush:    extra,
			NotifyChange: true,
		}, nil
	}

	return syncer.ApplyResult{
		Applied:      true,
		NewHash:      winnerHash,
		NewHLC:       winnerHLC,
		NewFieldHLCs: noteFieldBase(winner, func(string, string) string { return winnerHLC }),
		Conflict:     conflict,
		ExtraPush:    extra,
		NotifyChange: true,
	}, nil
}

// ApplyConflictPayload writes a user-selected conflict snapshot back to SQLite and records a sync
// change so the resolution propagates cleanly to all devices.
func (a *NotesAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	if !isKnownNotesEntityType(entityType) {
		return fmt.Errorf("不支持的笔记同步实体类型: %s", entityType)
	}
	if !deleted && unsupportedPayloadVersion(payload) {
		return fmt.Errorf("不支持的笔记同步载荷版本: %s", entityType)
	}
	if entityType == "note_diagram" {
		if deleted {
			if err := a.st.SyncDeleteNoteDiagram(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(SyncModNotes, "note_diagram", entityID, true)
			return nil
		}
		var dp noteDiagramPayload
		if err := json.Unmarshal(payload, &dp); err != nil {
			return err
		}
		if err := a.st.SyncUpsertNoteDiagram(fromNoteDiagramPayload(entityID, dp, time.Now().UTC())); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModNotes, "note_diagram", entityID, false)
		return nil
	}
	if entityType == "note_digest" {
		if deleted {
			if err := a.st.SyncDeleteNoteDigest(entityID); err != nil {
				return err
			}
			a.st.RecordSyncChange(SyncModNotes, "note_digest", entityID, true)
			return nil
		}
		var dp noteDigestPayload
		if err := json.Unmarshal(payload, &dp); err != nil {
			return err
		}
		if err := a.st.SyncUpsertNoteDigest(fromNoteDigestPayload(entityID, dp, time.Now().UTC())); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModNotes, "note_digest", entityID, false)
		return nil
	}
	if entityType == "settings" {
		var tp notesTypographyPayload
		if err := json.Unmarshal(payload, &tp); err != nil {
			return err
		}
		if err := a.st.SyncSaveNotesTypography(tp.store()); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModNotes, "settings", "typography", false)
		return nil
	}
	if deleted {
		if localRow, err := a.st.GetNoteForSync(entityID); err == nil && localRow != nil {
			_, _, _ = a.st.SaveNoteRevision(localRow.ID, localRow.Title, localRow.Icon, localRow.Content, localRow.LockData, "sync", "冲突裁决删除前备份")
		}
		if a.OnNotePurged != nil {
			a.OnNotePurged(entityID)
		}
		if err := a.st.SyncDeleteNote(entityID); err != nil {
			return err
		}
		a.st.RecordSyncChange(SyncModNotes, "note", entityID, true)
		return nil
	}
	var p notePayload
	if err := json.Unmarshal(payload, &p); err != nil {
		return err
	}
	if localRow, err := a.st.GetNoteForSync(entityID); err == nil && localRow != nil {
		_, _, _ = a.st.SaveNoteRevision(localRow.ID, localRow.Title, localRow.Icon, localRow.Content, localRow.LockData, "sync", "冲突裁决覆盖前备份")
	}
	if err := a.st.SyncUpsertNote(rowFromPayload(entityID, p, time.Now().UTC())); err != nil {
		return err
	}
	a.st.RecordSyncChange(SyncModNotes, "note", entityID, false)
	return nil
}

// applySnapshotRows 根据 records（快照实体）与 opts（恢复选项）还原页面和子实体。
// 返回统计和错误。调用方为本模块数据提供事务，外部能力在提交后单独处理。
func (a *NotesAdapter) applySnapshotRows(records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	type parsedNote struct {
		id string
		p  notePayload
	}
	var notesList []parsedNote
	notesByID := map[string]parsedNote{}
	keepNotes := map[string]bool{}
	keepDigests := map[string]bool{}
	keepDiagrams := map[string]bool{}
	var digestRecs []syncer.ChangeRecord
	var diagramRecs []syncer.ChangeRecord
	var revisionRecs []syncer.ChangeRecord
	var prefRecs []syncer.ChangeRecord
	var viewRecs []syncer.ChangeRecord
	var readingRecs []syncer.ChangeRecord
	var captureRecs []syncer.ChangeRecord
	var actionRecs []syncer.ChangeRecord
	var attachmentRecs []syncer.ChangeRecord
	var settingsRecs []notesTypographyPayload
	hasNoteRecords := false
	hasDigestRecords := false
	hasDiagramRecords := false
	hasViewRecords := false
	hasReadingRecords := false
	hasCaptureRecords := false
	hasActionRecords := false
	hasAttachmentRecords := false
	validActiveRecords := 0

	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		// 页面集合决定稍后哪些本机数据会被删除。跳过一个高版本页面会把它误判为
		// 快照之后才创建的页面，导致回收批次被拆散，因此需要在任何写入前拒绝恢复。
		if !isKnownNotesEntityType(rec.EntityType) || unsupportedPayloadVersion(rec.Payload) {
			if rec.EntityType == "note" {
				return res, fmt.Errorf("快照中笔记 %s 的版本过高，已中止恢复", rec.EntityID)
			}
			res.Skipped++
			continue
		}
		switch rec.EntityType {
		case "settings":
			var tp notesTypographyPayload
			if err := json.Unmarshal(rec.Payload, &tp); err != nil {
				res.Skipped++
				continue
			}
			settingsRecs = append(settingsRecs, tp)
			validActiveRecords++
		case "note_digest":
			hasDigestRecords = true
			digestRecs = append(digestRecs, rec)
			validActiveRecords++
		case "note_diagram":
			hasDiagramRecords = true
			diagramRecs = append(diagramRecs, rec)
			validActiveRecords++
		case "revision":
			revisionRecs = append(revisionRecs, rec)
			validActiveRecords++
		case "note_pref":
			prefRecs = append(prefRecs, rec)
			validActiveRecords++
		case "saved_view":
			hasViewRecords = true
			viewRecs = append(viewRecs, rec)
			validActiveRecords++
		case "reading":
			hasReadingRecords = true
			readingRecs = append(readingRecs, rec)
			validActiveRecords++
		case "capture":
			hasCaptureRecords = true
			captureRecs = append(captureRecs, rec)
			validActiveRecords++
		case "capture_action":
			hasActionRecords = true
			actionRecs = append(actionRecs, rec)
			validActiveRecords++
		case "attachment":
			hasAttachmentRecords = true
			attachmentRecs = append(attachmentRecs, rec)
			validActiveRecords++
		case "note":
			hasNoteRecords = true
			// 使用指针识别 JSON null，避免把空载荷当作空白笔记覆盖原文。
			var p *notePayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil || p == nil || rec.EntityID == "" {
				return res, fmt.Errorf("快照中笔记 %q 的数据无效，已中止恢复", rec.EntityID)
			}
			pn := parsedNote{id: rec.EntityID, p: *p}
			notesList = append(notesList, pn)
			notesByID[rec.EntityID] = pn
			keepNotes[rec.EntityID] = true
			validActiveRecords++
		}
	}

	// 若快照非空但所有记录均为未知类型或损坏载荷，中止覆盖以保护原库完整。
	if len(records) > 0 && validActiveRecords == 0 && res.Skipped > 0 {
		return res, errors.New("快照中不包含可识别的有效笔记记录，已中止恢复以保护原库")
	}

	// 检测父子循环：非法树结构中止覆盖，避免破坏目录树。
	for _, pn := range notesList {
		seen := map[string]bool{pn.id: true}
		cur := pn.p.ParentID
		for cur != "" {
			if seen[cur] {
				return res, fmt.Errorf("快照包含循环目录引用（%s），已中止恢复以保护原库", cur)
			}
			seen[cur] = true
			parent, ok := notesByID[cur]
			if !ok {
				break
			}
			cur = parent.p.ParentID
		}
	}

	for _, tp := range settingsRecs {
		if err := a.st.SyncSaveNotesTypography(tp.store()); err != nil {
			return res, err
		}
		res.Restored++
	}

	// Topologically order notes (parents before children) so reparented notes preserve hierarchy.
	visited := map[string]bool{}
	ordered := make([]parsedNote, 0, len(notesList))
	var visit func(id string)
	visit = func(id string) {
		if visited[id] {
			return
		}
		pn, ok := notesByID[id]
		if !ok {
			return
		}
		visited[id] = true
		if pn.p.ParentID != "" && !visited[pn.p.ParentID] {
			visit(pn.p.ParentID)
		}
		ordered = append(ordered, pn)
	}
	for _, pn := range notesList {
		visit(pn.id)
	}

	// Remove post-snapshot notes not present in the snapshot before restoring (children first via FK/leaf order).
	// 仅当快照为空或包含 note 类别时才清理多余笔记，避免未覆盖类别的旧快照误清空数据。
	if len(records) == 0 || hasNoteRecords {
		if existing, err := a.st.ListAllNotesForSync(); err == nil {
			for i := len(existing) - 1; i >= 0; i-- {
				if !keepNotes[existing[i].ID] {
					if a.OnNotePurged != nil {
						a.OnNotePurged(existing[i].ID)
					}
					if err := a.st.SyncDeleteNote(existing[i].ID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	now := time.Now().UTC()
	for _, pn := range ordered {
		if err := a.st.SyncUpsertNote(rowFromPayload(pn.id, pn.p, now)); err != nil {
			res.Skipped++
			continue
		}
		res.Restored++
	}

	for _, rec := range digestRecs {
		var dp noteDigestPayload
		if json.Unmarshal(rec.Payload, &dp) != nil {
			res.Skipped++
			continue
		}
		if dp.SourceLocked && !opts.IncludeCredentials {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertNoteDigest(fromNoteDigestPayload(rec.EntityID, dp, now)) == nil {
			keepDigests[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if len(records) == 0 || hasDigestRecords {
		if existingDigests, err := a.st.ListNoteDigests(0); err == nil {
			for _, d := range existingDigests {
				if !keepDigests[d.NoteID] {
					if err := a.st.SyncDeleteNoteDigest(d.NoteID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	for _, rec := range diagramRecs {
		var dp noteDiagramPayload
		if json.Unmarshal(rec.Payload, &dp) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertNoteDiagram(fromNoteDiagramPayload(rec.EntityID, dp, now)) == nil {
			keepDiagrams[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if len(records) == 0 || hasDiagramRecords {
		if existingDiagrams, err := a.st.ListAllNoteDiagrams(true); err == nil {
			for _, d := range existingDiagrams {
				if !keepDiagrams[d.ID] {
					if err := a.st.SyncDeleteNoteDiagram(d.ID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	// 恢复快照/整机备份中附带的历史修订（无论当前设备是否开启实时历史同步）。
	for _, rec := range revisionRecs {
		var rp noteRevisionPayload
		if json.Unmarshal(rec.Payload, &rp) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertNoteRevision(fromNoteRevisionPayload(rec.EntityID, rp)) == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	for _, rec := range prefRecs {
		var pp notePrefPayload
		if json.Unmarshal(rec.Payload, &pp) != nil {
			res.Skipped++
			continue
		}
		if pp.Key == "" {
			pp.Key, pp.Platform = splitNotePrefEntityID(rec.EntityID)
		}
		if a.st.SyncUpsertNotePref(NotePref{Key: pp.Key, Platform: pp.Platform, ValueJSON: pp.ValueJSON, UpdatedAt: now}) == nil {
			res.Restored++
		} else {
			res.Skipped++
		}
	}

	keepViews := map[string]bool{}
	for _, rec := range viewRecs {
		var vp noteSavedViewPayload
		if json.Unmarshal(rec.Payload, &vp) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertSavedView(fromNoteSavedViewPayload(rec.EntityID, vp, now)) == nil {
			keepViews[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if hasViewRecords {
		if existingViews, err := a.st.ListSavedViews(); err == nil {
			for _, v := range existingViews {
				if !keepViews[v.ID] {
					if err := a.st.SyncDeleteSavedView(v.ID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	keepReadings := map[string]bool{}
	for _, rec := range readingRecs {
		var rp noteReadingPayload
		if json.Unmarshal(rec.Payload, &rp) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertReading(fromNoteReadingPayload(rec.EntityID, rp, now)) == nil {
			keepReadings[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if hasReadingRecords {
		if existingReadings, err := a.st.ListAllReadingForSync(); err == nil {
			for _, r := range existingReadings {
				if !keepReadings[r.EntityID] {
					if err := a.st.SyncDeleteReading(r.EntityID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	keepCaptures := map[string]bool{}
	for _, rec := range captureRecs {
		var cp noteCapturePayload
		if json.Unmarshal(rec.Payload, &cp) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertCapture(fromNoteCapturePayload(rec.EntityID, cp, now)) == nil {
			keepCaptures[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if hasCaptureRecords {
		if existingCaps, err := a.st.ListAllCapturesForSync(); err == nil {
			for _, c := range existingCaps {
				if !keepCaptures[c.ID] {
					if err := a.st.SyncDeleteCapture(c.ID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	keepActions := map[string]bool{}
	for _, rec := range actionRecs {
		var ap noteCaptureActionPayload
		if json.Unmarshal(rec.Payload, &ap) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertCaptureAction(fromNoteCaptureActionPayload(rec.EntityID, ap, now)) == nil {
			keepActions[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if hasActionRecords {
		if existingActs, err := a.st.ListAllCaptureActionsForSync(); err == nil {
			for _, act := range existingActs {
				if !keepActions[act.ID] {
					if err := a.st.SyncDeleteCaptureAction(act.ID); err != nil {
						return res, err
					}
				}
			}
		}
	}

	keepAttachments := map[string]bool{}
	for _, rec := range attachmentRecs {
		var ap noteAttachmentPayload
		if json.Unmarshal(rec.Payload, &ap) != nil {
			res.Skipped++
			continue
		}
		if a.st.SyncUpsertAttachment(fromNoteAttachmentPayload(rec.EntityID, ap, now)) == nil {
			keepAttachments[rec.EntityID] = true
			res.Restored++
		} else {
			res.Skipped++
		}
	}
	if hasAttachmentRecords {
		if existingAtts, err := a.st.ListAllAttachmentsForSync(); err == nil {
			for _, att := range existingAtts {
				if !keepAttachments[att.ID] {
					if err := a.st.SyncDeleteAttachment(att.ID); err != nil {
						return res, err
					}
				}
			}
		}
	}
	return res, nil
}
