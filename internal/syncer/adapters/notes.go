package adapters

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// NotesAdapter syncs notes (tree, metadata, markdown body, lock_* ciphertext, trash state)
// and typography settings. Local note image files, note_publish_targets, and note_revisions
// (per-device revision history) are explicitly excluded.
type NotesAdapter struct {
	st *store.Store
	// OnNotePurged is optionally invoked when a remote tombstone permanently deletes a note
	// (e.g. warnings.DetachNote). Must NOT emit sync changes for other modules to avoid loops.
	OnNotePurged func(noteID string)
}

func NewNotesAdapter(st *store.Store) *NotesAdapter {
	return &NotesAdapter{st: st}
}

func (a *NotesAdapter) Module() string { return store.SyncModNotes }

type notePayload struct {
	ParentID    string     `json:"parent_id"`
	Title       string     `json:"title"`
	Icon        string     `json:"icon"`
	Content     string     `json:"content"`
	Pinned      bool       `json:"pinned"`
	SortOrder   int        `json:"sort_order"`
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
}

func toNotePayload(r store.NoteSyncRow) notePayload {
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

func rowFromPayload(id string, p notePayload, updatedAt time.Time) store.NoteSyncRow {
	return store.NoteSyncRow{
		ID: id, ParentID: p.ParentID, Title: p.Title, Icon: p.Icon,
		Content: p.Content, Pinned: p.Pinned, SortOrder: p.SortOrder,
		LockIter: p.LockIter, LockSalt: p.LockSalt, LockData: p.LockData, LockAAD: p.LockAAD,
		DeletedAt: p.DeletedAt, TrashBatch: p.TrashBatch, TrashDevice: p.TrashDevice,
		CreatedAt: p.CreatedAt, UpdatedAt: updatedAt,
	}
}

func (a *NotesAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	rows, err := a.st.ListAllNotesForSync()
	if err != nil {
		return nil, err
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
		out = append(out, syncer.ChangeRecord{
			EntityType: "note",
			EntityID:   r.ID,
			Hash:       h,
			Payload:    raw,
		})
	}
	ns, err := a.st.GetNotesSettings()
	if err == nil {
		tp := notesTypographyPayload{Theme: ns.Theme, CodeTheme: ns.CodeTheme, Width: ns.Width}
		raw, _ := json.Marshal(tp)
		h, _ := syncer.CanonicalHash(tp)
		out = append(out, syncer.ChangeRecord{
			EntityType: "settings",
			EntityID:   "typography",
			Hash:       h,
			Payload:    raw,
		})
	}
	return out, nil
}

func (a *NotesAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if entityType == "settings" {
		ns, err := a.st.GetNotesSettings()
		if err != nil {
			return nil, err
		}
		tp := notesTypographyPayload{Theme: ns.Theme, CodeTheme: ns.CodeTheme, Width: ns.Width}
		raw, _ := json.Marshal(tp)
		h, _ := syncer.CanonicalHash(tp)
		return &syncer.ChangeRecord{EntityType: "settings", EntityID: "typography", Hash: h, Payload: raw}, nil
	}
	r, err := a.st.GetNoteForSync(entityID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	p := toNotePayload(*r)
	raw, _ := json.Marshal(p)
	h, _ := syncer.CanonicalHash(p)
	return &syncer.ChangeRecord{EntityType: "note", EntityID: r.ID, Hash: h, Payload: raw}, nil
}

func bodyDiffers(a, b notePayload) bool {
	if a.Content != b.Content || a.LockIter != b.LockIter || a.LockAAD != b.LockAAD {
		return true
	}
	return !bytes.Equal(a.LockData, b.LockData) || !bytes.Equal(a.LockSalt, b.LockSalt)
}

func (a *NotesAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType == "settings" {
		if base != nil && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var tp notesTypographyPayload
		if err := json.Unmarshal(rec.Payload, &tp); err != nil {
			return syncer.ApplyResult{}, err
		}
		if err := a.st.SyncSaveNotesTypography(tp.Theme, tp.CodeTheme, tp.Width); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	if rec.Deleted {
		// Tombstone (permanent purge) wins deterministically over concurrent restore/edit.
		// Preserve a local safety revision before deleting so the user can still recover locally for 7 days.
		if localRow, err := a.st.GetNoteForSync(rec.EntityID); err == nil && localRow != nil {
			dev := rec.DeviceName
			if dev == "" {
				dev = "另一设备"
			}
			_, _, _ = a.st.SaveNoteRevision(localRow.ID, localRow.Title, localRow.Icon, localRow.Content, localRow.LockData, "sync", "远端彻底删除前备份 · "+dev)
		}
		_ = a.st.SyncClearNoteScheduleRefs(rec.EntityID)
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

	localRow, err := a.st.GetNoteForSync(rec.EntityID)
	if errors.Is(err, store.ErrNotFound) {
		localRow = nil
	} else if err != nil {
		return syncer.ApplyResult{}, err
	}

	// Brand new note locally -> apply directly.
	if localRow == nil {
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, time.Now().UTC())); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	localP := toNotePayload(*localRow)
	localHash, _ := syncer.CanonicalHash(localP)

	// Identical content already -> converge baseline with no write!
	if localHash == rec.Hash {
		bestHLC := rec.HLC
		if base != nil && syncer.CompareHLC(base.BaseHLC, bestHLC) > 0 {
			bestHLC = base.BaseHLC
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: bestHLC}, nil
	}

	// Determine whether local has an un-merged concurrent modification:
	// Case A: local was edited offline and hasn't pushed yet (localDirty or localHash != base.BaseHash).
	// Case B: local already pushed its own edit (base.BaseHLC) and remote was edited off an older ancestor (rec.BaseHLC != base.BaseHLC).
	localUnpushed := base == nil || base.LocalDirty || (base.BaseHash != "" && localHash != base.BaseHash)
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
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, time.Now().UTC())); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}

	// Concurrent modification! Check independent trash-vs-edit merge first:
	// If one side trashed the note while the other edited its body (and only one side is trashed),
	// preserve BOTH: the note stays in Trash AND keeps the edited body (docs/plans/notes-history.md §3.4-5).
	localTrashed := localP.DeletedAt != nil
	remoteTrashed := remote.DeletedAt != nil
	if localTrashed != remoteTrashed && bodyDiffers(localP, remote) {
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
		// Record remote's hash/HLC as baseline: Step 2 (Diff & Push) will automatically detect
		// mergedHash != rec.Hash and push the merged note with BaseHLC = rec.HLC and a strictly
		// greater HLC so the peer fast-forwards cleanly without conflict!
		return syncer.ApplyResult{
			Applied:      true,
			NewHash:      rec.Hash,
			NewHLC:       rec.HLC,
			NotifyChange: true,
		}, nil
	}

	// If body did not diverge, resolve metadata (including trash/restore) via HLC LWW.
	localHLC := ""
	if base != nil {
		localHLC = base.BaseHLC
	}
	if localUnpushed {
		if opts.Clock != nil {
			localHLC = opts.Clock.Next()
		}
	}

	if !bodyDiffers(localP, remote) {
		// Only metadata differed -> LWW by HLC.
		if syncer.CompareHLC(rec.HLC, localHLC) >= 0 {
			_ = a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, remote, time.Now().UTC()))
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil
	}

	// True concurrent body edit!
	savePreSyncRev()
	// Deterministic winner/loser selection by HLC so both sides converge to the EXACT same main note and conflict copy ID!
	var winner, loser notePayload
	var winnerHLC, loserHLC, loserDevice string
	var loserAt time.Time
	var needPushCopy bool

	if localUnpushed {
		// Remote was pushed first; keep remote on main note and push our unpushed local edit as a conflict copy.
		winner, winnerHLC = remote, rec.HLC
		loser, loserHLC = localP, localHLC
		loserDevice = opts.LocalDeviceName
		loserAt = time.Now().UTC()
		needPushCopy = true
	} else {
		// Both sides already pushed their edits; both sides possess the exact pair (localHLC, rec.HLC)!
		if syncer.CompareHLC(rec.HLC, localHLC) > 0 {
			winner, winnerHLC = remote, rec.HLC
			loser, loserHLC = localP, localHLC
			loserDevice = opts.LocalDeviceName
			loserAt = localRow.UpdatedAt.UTC()
		} else {
			winner, winnerHLC = localP, localHLC
			loser, loserHLC = remote, rec.HLC
			loserDevice = rec.DeviceName
			loserAt = rec.At.UTC()
		}
		needPushCopy = false // Both sides deterministically derive the exact same conflict copy!
	}

	if loserDevice == "" {
		loserDevice = "另一设备"
	}
	if loserAt.IsZero() {
		loserAt = time.Now().UTC()
	}

	// 1. Write winner to main note_id.
	if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, winner, time.Now().UTC())); err != nil {
		return syncer.ApplyResult{}, err
	}
	winnerHash, _ := syncer.CanonicalHash(winner)

	// 2. Materialize loser at deterministic UUIDv5(note_id + ":" + loser_hlc) so copies never multiply!
	copyID := syncer.DeterministicUUID5("note-conflict", rec.EntityID, loserHLC)
	baseTitle := loser.Title
	if baseTitle == "" {
		baseTitle = "无标题"
	}
	copyTitle := fmt.Sprintf("%s (冲突副本 · %s %s)", baseTitle, loserDevice, loserAt.Format("01-02 15:04"))
	copyLockAAD := ""
	if loser.LockIter > 0 && len(loser.LockData) > 0 {
		// Preserve the AES-GCM AAD binding from the original note so the conflict copy can still
		// be unlocked with the original note's password without re-encrypting.
		copyLockAAD = loser.LockAAD
		if copyLockAAD == "" {
			copyLockAAD = rec.EntityID
		}
	}
	copyRow := store.NoteSyncRow{
		ID: copyID, ParentID: winner.ParentID, Title: copyTitle, Icon: loser.Icon,
		Content: loser.Content, Pinned: false, SortOrder: loser.SortOrder,
		LockIter: loser.LockIter, LockSalt: loser.LockSalt, LockData: loser.LockData, LockAAD: copyLockAAD,
		CreatedAt: loserAt.Truncate(time.Second), UpdatedAt: time.Now().UTC(),
	}
	if err := a.st.SyncUpsertNote(copyRow); err != nil {
		return syncer.ApplyResult{}, err
	}
	copyP := toNotePayload(copyRow)
	copyRaw, _ := json.Marshal(copyP)
	copyHash, _ := syncer.CanonicalHash(copyP)

	var extra []syncer.ChangeRecord
	if needPushCopy {
		extra = append(extra, syncer.ChangeRecord{
			EntityType: "note",
			EntityID:   copyID,
			HLC:        loserHLC,
			Hash:       copyHash,
			Payload:    copyRaw,
			DeviceID:   opts.LocalDeviceID,
			DeviceName: opts.LocalDeviceName,
			At:         loserAt,
		})
	} else {
		// Record baseline for the deterministic copy so neither side re-pushes it on the next sync!
		_ = a.st.UpsertSyncState(store.SyncState{
			Module:     store.SyncModNotes,
			EntityType: "note",
			EntityID:   copyID,
			BaseHash:   copyHash,
			BaseHLC:    loserHLC,
			LocalDirty: false,
		})
	}

	conflict := &store.SyncConflict{
		ID:         syncer.DeterministicUUID5("conflict-row", rec.EntityID, loserHLC),
		Module:     store.SyncModNotes,
		EntityType: "note",
		EntityID:   rec.EntityID,
		CopyID:     copyID,
		Summary:    fmt.Sprintf("笔记「%s」存在并发修改，已生成冲突副本", baseTitle),
		CreatedAt:  time.Now().UTC(),
	}

	return syncer.ApplyResult{
		Applied:      true,
		NewHash:      winnerHash,
		NewHLC:       winnerHLC,
		Conflict:     conflict,
		ExtraPush:    extra,
		NotifyChange: true,
	}, nil
}

func (a *NotesAdapter) RestoreSnapshot(_ context.Context, records []syncer.ChangeRecord, _ syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		if rec.EntityType == "settings" {
			var tp notesTypographyPayload
			if json.Unmarshal(rec.Payload, &tp) == nil {
				_ = a.st.SyncSaveNotesTypography(tp.Theme, tp.CodeTheme, tp.Width)
				res.Restored++
			}
			continue
		}
		if rec.EntityType != "note" {
			continue
		}
		var p notePayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			res.Skipped++
			continue
		}
		if err := a.st.SyncUpsertNote(rowFromPayload(rec.EntityID, p, time.Now().UTC())); err != nil {
			res.Skipped++
			continue
		}
		res.Restored++
	}
	return res, nil
}
