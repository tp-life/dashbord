package notes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// NotesAdapter syncs notes (tree, metadata, markdown body, lock_* ciphertext, trash state)
// and typography settings. Local note image/audio/file attachments in notes-assets/ (remote OSS/S3
// URLs sync via notes.content), notes_publish_targets, and notes_revisions (per-device revision history)
// are explicitly excluded.
type NotesAdapter struct {
	st *Store
	// OnNotePurged is optionally invoked when a remote tombstone permanently deletes a note
	// (e.g. warnings.DetachNote). Must NOT emit sync changes for other modules to avoid loops.
	OnNotePurged func(noteID string)
}

func NewNotesAdapter(st *Store) *NotesAdapter {
	return &NotesAdapter{st: st}
}

func (a *NotesAdapter) Module() string { return SyncModNotes }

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

func (a *NotesAdapter) ExportAll(_ context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	rows, err := a.st.ListAllNotesForSync()
	if err != nil {
		return nil, err
	}
	states := map[string]wbstore.SyncState{}
	if list, err := a.st.ListSyncStates(SyncModNotes); err == nil {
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
	if err == nil {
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
	if digests, err := a.st.ListNoteDigests(0); err == nil {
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
	if diagrams, err := a.st.ListAllNoteDiagrams(true); err == nil {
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
	return out, nil
}

func (a *NotesAdapter) ExportEntity(_ context.Context, entityType, entityID string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType == "settings" {
		ns, err := a.st.GetNotesSettings()
		if err != nil {
			return nil, err
		}
		tp := typographyPayload(ns)
		raw, _ := json.Marshal(tp)
		h, _ := syncer.CanonicalHash(tp)
		return &syncer.ChangeRecord{EntityType: "settings", EntityID: "typography", Hash: h, Payload: raw}, nil
	}
	if entityType == "note_digest" {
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
	}
	if entityType == "note_diagram" {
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
	}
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
}

func bodyDiffers(a, b notePayload) bool {
	if a.Content != b.Content || a.LockIter != b.LockIter || a.LockAAD != b.LockAAD {
		return true
	}
	return !bytes.Equal(a.LockData, b.LockData) || !bytes.Equal(a.LockSalt, b.LockSalt)
}

func (a *NotesAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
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
				return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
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

func (a *NotesAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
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

	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		switch rec.EntityType {
		case "settings":
			var tp notesTypographyPayload
			if json.Unmarshal(rec.Payload, &tp) == nil {
				_ = a.st.SyncSaveNotesTypography(tp.store())
				res.Restored++
			}
		case "note_digest":
			digestRecs = append(digestRecs, rec)
		case "note_diagram":
			diagramRecs = append(diagramRecs, rec)
		case "note":
			var p notePayload
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				res.Skipped++
				continue
			}
			pn := parsedNote{id: rec.EntityID, p: p}
			notesList = append(notesList, pn)
			notesByID[rec.EntityID] = pn
			keepNotes[rec.EntityID] = true
		}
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
	if existing, err := a.st.ListAllNotesForSync(); err == nil {
		for i := len(existing) - 1; i >= 0; i-- {
			if !keepNotes[existing[i].ID] {
				if a.OnNotePurged != nil {
					a.OnNotePurged(existing[i].ID)
				}
				_ = a.st.SyncDeleteNote(existing[i].ID)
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
	if existingDigests, err := a.st.ListNoteDigests(0); err == nil {
		for _, d := range existingDigests {
			if !keepDigests[d.NoteID] {
				_ = a.st.SyncDeleteNoteDigest(d.NoteID)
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
	if existingDiagrams, err := a.st.ListAllNoteDiagrams(true); err == nil {
		for _, d := range existingDiagrams {
			if !keepDiagrams[d.ID] {
				_ = a.st.SyncDeleteNoteDiagram(d.ID)
			}
		}
	}
	return res, nil
}
