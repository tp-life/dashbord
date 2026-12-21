package store

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	modnotes "github.com/tp-life/dashbord/modules/notes"
)

// All Notes domain types are aliased directly from standalone modules/notes so flagship callers
// and tests share one canonical definition without duplication.
type (
	Note               = modnotes.Note
	NotePublishTarget  = modnotes.NotePublishTarget
	NotePatch          = modnotes.NotePatch
	NoteLock           = modnotes.NoteLock
	NoteSyncRow        = modnotes.NoteSyncRow
	NoteTargetFailure  = modnotes.NoteTargetFailure
	NoteRevision       = modnotes.NoteRevision
	NoteRevisionDetail = modnotes.NoteRevisionDetail
	LargeChangeAlert   = modnotes.LargeChangeAlert
	TrashBatch         = modnotes.TrashBatch
	NoteDiagram        = modnotes.NoteDiagram
	NoteLinkEdge       = modnotes.NoteLinkEdge
	NoteBacklink       = modnotes.NoteBacklink
	NotesSettings      = modnotes.NotesSettings
	NotesTypography    = modnotes.NotesTypography
	ImageStore         = modnotes.ImageStore
)

var ErrNoteLocked = modnotes.ErrNoteLocked

const (
	ImageStoreLocal         = modnotes.ImageStoreLocal
	ImageStoreS3            = modnotes.ImageStoreS3
	ImageStoreAssetSource   = modnotes.ImageStoreAssetSource
	DefaultDailyFolderTitle = modnotes.DefaultDailyFolderTitle
	DefaultClipTemplate     = modnotes.DefaultClipTemplate
	NoteSortStep            = modnotes.NoteSortStep
	TrashRetentionDays      = modnotes.TrashRetentionDays
	SessionRevisionInterval = modnotes.SessionRevisionInterval
	MaxAutoRevisionsPerNote = modnotes.MaxAutoRevisionsPerNote
	DiagramKindExcalidraw   = modnotes.DiagramKindExcalidraw
	DiagramKindX6           = modnotes.DiagramKindX6
)

func DefaultNotesSettings() NotesSettings    { return modnotes.DefaultNotesSettings() }
func DailyNotesRootID() string               { return modnotes.DailyNotesRootID() }
func DailyNoteID(date string) string         { return modnotes.DailyNoteID(date) }
func ValidDailyDate(date string) bool        { return modnotes.ValidDailyDate(date) }
func NoteExcerpt(md string) string           { return modnotes.NoteExcerpt(md) }
func NormalizeNoteTags(in []string) []string { return modnotes.NormalizeNoteTags(in) }

func nullID(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}

// flagshipDigestBridge adapts flagship Dashbord's schedule_note_digests helpers onto modnotes.DigestSyncBridge.
type flagshipDigestBridge struct{ st *Store }

func (b flagshipDigestBridge) ListNoteDigests() ([]modnotes.NoteDigestRecord, error) {
	list, err := b.st.ListNoteDigests(0)
	if err != nil {
		return nil, err
	}
	out := make([]modnotes.NoteDigestRecord, 0, len(list))
	for _, d := range list {
		out = append(out, modnotes.NoteDigestRecord{
			NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
			Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
			SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
			DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
		})
	}
	return out, nil
}

func (b flagshipDigestBridge) GetNoteDigest(noteID string) (*modnotes.NoteDigestRecord, error) {
	d, err := b.st.GetNoteDigest(noteID)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return nil, modnotes.ErrNotFound
		}
		return nil, err
	}
	rec := modnotes.NoteDigestRecord{
		NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
		Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
		SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
		DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
	}
	return &rec, nil
}

func (b flagshipDigestBridge) SyncUpsertNoteDigest(d modnotes.NoteDigestRecord) error {
	return b.st.SyncUpsertNoteDigest(NoteDigest{
		NoteID: d.NoteID, ContentHash: d.ContentHash, Summary: d.Summary,
		Themes: d.Themes, GoalHints: d.GoalHints, DailySignals: d.DailySignals,
		SourceLocked: d.SourceLocked, NoteUpdatedAt: d.NoteUpdatedAt,
		DigestedAt: d.DigestedAt, UpdatedAt: d.UpdatedAt,
	})
}

func (b flagshipDigestBridge) SyncDeleteNoteDigest(noteID string) error {
	return b.st.SyncDeleteNoteDigest(noteID)
}

func (b flagshipDigestBridge) DeleteNoteDigests(noteIDs []string) (int, error) {
	return b.st.DeleteNoteDigests(noteIDs)
}

func (b flagshipDigestBridge) MarkAIUserProfileNeedsRebuild() error {
	return b.st.MarkAIUserProfileNeedsRebuild()
}

// NotesStoreHooks returns the flagship StoreHooks wiring weak cross-module references
// (hosts, schedule_events/todos, schedule_note_digests, collect_note_links, warning_note_refs).
func (s *Store) NotesStoreHooks() modnotes.StoreHooks {
	return modnotes.StoreHooks{
		ValidateHost: func(hostID string) error {
			_, err := s.GetHost(hostID)
			return err
		},
		HostName: func(hostID string) string {
			if h, err := s.GetHost(hostID); err == nil {
				return h.Name
			}
			return ""
		},
		OnNoteContentChanged: func(noteID, content string, fromSync bool) {
			if !fromSync {
				s.RebuildWarningNoteRefs(noteID, content)
			}
			s.RebuildCollectNoteEmbeds(noteID, content)
		},
		OnNoteDigestsPurge: func(noteIDs []string, fromSync bool) (int, error) {
			if fromSync {
				for _, nid := range noteIDs {
					_, _ = s.db.Exec(`DELETE FROM schedule_note_digests WHERE note_id=?`, nid)
				}
				return len(noteIDs), nil
			}
			n, err := s.DeleteNoteDigests(noteIDs)
			if n > 0 {
				_ = s.MarkAIUserProfileNeedsRebuild()
			}
			return n, err
		},
		OnNotesPurged: func(noteIDs []string, userInitiated bool) {
			if len(noteIDs) == 0 {
				return
			}
			if userInitiated {
				var affectedEvents, affectedTodos []string
				for _, nid := range noteIDs {
					if rows, err := s.db.Query(`SELECT id FROM schedule_events WHERE note_id=?`, nid); err == nil {
						for rows.Next() {
							var eid string
							if rows.Scan(&eid) == nil {
								affectedEvents = append(affectedEvents, eid)
							}
						}
						_ = rows.Close()
					}
					if rows, err := s.db.Query(`SELECT id FROM schedule_todos WHERE note_id=?`, nid); err == nil {
						for rows.Next() {
							var tid string
							if rows.Scan(&tid) == nil {
								affectedTodos = append(affectedTodos, tid)
							}
						}
						_ = rows.Close()
					}
					_, _ = s.db.Exec(`UPDATE schedule_events SET note_id=NULL WHERE note_id=?`, nid)
					_, _ = s.db.Exec(`UPDATE schedule_todos SET note_id=NULL WHERE note_id=?`, nid)
				}
				s.DetachCollectNote(noteIDs)
				for _, eid := range affectedEvents {
					s.RecordSyncChange(SyncModSchedule, "event", eid, false)
				}
				for _, tid := range affectedTodos {
					s.RecordSyncChange(SyncModSchedule, "todo", tid, false)
				}
			} else {
				for _, nid := range noteIDs {
					_, _ = s.db.Exec(`UPDATE schedule_events SET note_id=NULL WHERE note_id=?`, nid)
					_, _ = s.db.Exec(`UPDATE schedule_todos SET note_id=NULL WHERE note_id=?`, nid)
					_, _ = s.db.Exec(`DELETE FROM collect_note_links WHERE note_id=? AND kind=?`, nid, CollectLinkEmbed)
				}
			}
		},
		DigestBridge: flagshipDigestBridge{st: s},
	}
}

// NotesStore returns a modnotes.Store backed by this flagship Store's SQLite connection and hooks.
func (s *Store) NotesStore() *modnotes.Store {
	wb, err := s.WorkbenchStore()
	if err != nil {
		panic("NotesStore: " + err.Error())
	}
	ns := modnotes.NewStore(wb)
	ns.SetHooks(s.NotesStoreHooks())
	return ns
}

func mapNoteErr(err error) error {
	if errors.Is(err, modnotes.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

func scanNote(row rowScanner) (Note, error) {
	var n Note
	var parent, tagsJSON string
	var delAt sql.NullTime
	err := row.Scan(
		&n.ID, &parent, &n.Title, &n.Icon, &n.Content, &n.Pinned, &n.SortOrder,
		&n.AIExclude, &n.Locked, &delAt, &n.TrashBatch, &n.TrashDevice, &tagsJSON,
		&n.CreatedAt, &n.UpdatedAt,
	)
	if err != nil {
		return Note{}, err
	}
	n.ParentID = parent
	if delAt.Valid {
		t := delAt.Time
		n.DeletedAt = &t
	}
	n.Tags = parseTagsJSON(tagsJSON)
	return n, nil
}

// ---------- Thin compatibility forwarders to modules/notes ----------

func (s *Store) CreateNote(n Note) (*Note, error) {
	out, err := s.NotesStore().CreateNote(n)
	return out, mapNoteErr(err)
}

func (s *Store) CreateNoteWithID(n Note) (*Note, error) {
	out, err := s.NotesStore().CreateNoteWithID(n)
	return out, mapNoteErr(err)
}

func (s *Store) GetNote(id string) (*Note, error) {
	out, err := s.NotesStore().GetNote(id)
	return out, mapNoteErr(err)
}

func (s *Store) ListNotes(q string) ([]Note, error) {
	return s.NotesStore().ListNotes(q)
}

func (s *Store) ListNotesForExport() ([]Note, error) {
	return s.NotesStore().ListNotesForExport()
}

func (s *Store) UpdateNote(id string, p NotePatch) (*Note, error) {
	out, err := s.NotesStore().UpdateNote(id, p)
	return out, mapNoteErr(err)
}

func (s *Store) DeleteNote(id string) (int, error) {
	n, err := s.NotesStore().DeleteNote(id)
	return n, mapNoteErr(err)
}

func (s *Store) MoveNote(id, parentID, beforeID string) (*Note, error) {
	out, err := s.NotesStore().MoveNote(id, parentID, beforeID)
	return out, mapNoteErr(err)
}

func (s *Store) FindLockedAncestor(id string) (*Note, error) {
	out, err := s.NotesStore().FindLockedAncestor(id)
	return out, mapNoteErr(err)
}

func (s *Store) ListAIExcludedNoteIDs() (map[string]bool, error) {
	return s.NotesStore().ListAIExcludedNoteIDs()
}

func (s *Store) SetNoteAIExclude(id string, exclude bool) (*Note, int, error) {
	n, purged, err := s.NotesStore().SetNoteAIExclude(id, exclude)
	return n, purged, mapNoteErr(err)
}

func (s *Store) TrashNote(id, deviceName string) (string, int, error) {
	b, n, err := s.NotesStore().TrashNote(id, deviceName)
	return b, n, mapNoteErr(err)
}

func (s *Store) TrashCount() (int, error) {
	return s.NotesStore().TrashCount()
}

func (s *Store) RestoreTrashBatch(batchID string) (int, error) {
	n, err := s.NotesStore().RestoreTrashBatch(batchID)
	return n, mapNoteErr(err)
}

func (s *Store) PurgeTrashBatch(batchID string) (int, []string, error) {
	n, ids, err := s.NotesStore().PurgeTrashBatch(batchID)
	return n, ids, mapNoteErr(err)
}

func (s *Store) PurgeNote(id string) (int, []string, error) {
	n, ids, err := s.NotesStore().PurgeNote(id)
	return n, ids, mapNoteErr(err)
}

func (s *Store) EmptyTrash() (int, []string, error) {
	n, ids, err := s.NotesStore().EmptyTrash()
	return n, ids, mapNoteErr(err)
}

func (s *Store) PurgeExpiredTrash(now time.Time) (int, []string, error) {
	n, ids, err := s.NotesStore().PurgeExpiredTrash(now)
	return n, ids, mapNoteErr(err)
}

func (s *Store) ListTrashBatches() ([]TrashBatch, error) {
	return s.NotesStore().ListTrashBatches()
}

func (s *Store) SaveNoteRevision(noteID, title, icon, content string, sealed []byte, kind, label string) (*NoteRevision, bool, error) {
	out, ok, err := s.NotesStore().SaveNoteRevision(noteID, title, icon, content, sealed, kind, label)
	return out, ok, mapNoteErr(err)
}

func (s *Store) SaveNoteRevisionAt(noteID, title, icon, content string, sealed []byte, kind, label string, at time.Time) (*NoteRevision, bool, error) {
	out, ok, err := s.NotesStore().SaveNoteRevisionAt(noteID, title, icon, content, sealed, kind, label, at)
	return out, ok, mapNoteErr(err)
}

func (s *Store) ListNoteRevisions(noteID string) ([]NoteRevision, error) {
	return s.NotesStore().ListNoteRevisions(noteID)
}

func (s *Store) GetNoteRevision(noteID, revID string) (*NoteRevisionDetail, []byte, error) {
	out, sealed, err := s.NotesStore().GetNoteRevision(noteID, revID)
	return out, sealed, mapNoteErr(err)
}

func (s *Store) PruneNoteRevisions(now time.Time) (int, error) {
	return s.NotesStore().PruneNoteRevisions(now)
}

func (s *Store) ClearNoteRevisions(keepManual bool) (int, error) {
	return s.NotesStore().ClearNoteRevisions(keepManual)
}

func (s *Store) GetNotesSettings() (NotesSettings, error) {
	return s.NotesStore().GetNotesSettings()
}

func (s *Store) SaveNotesSettings(ns NotesSettings) error {
	return s.NotesStore().SaveNotesSettings(ns)
}

func (s *Store) SyncSaveNotesTypography(tp NotesTypography) error {
	return s.NotesStore().SyncSaveNotesTypography(tp)
}

func (s *Store) SyncSaveNotesImageStore(img ImageStore, includeSecrets bool) error {
	return s.NotesStore().SyncSaveNotesImageStore(img, includeSecrets)
}

func (s *Store) SyncUpsertNote(r NoteSyncRow) error {
	return s.NotesStore().SyncUpsertNote(r)
}

func (s *Store) SyncDeleteNote(id string) error {
	return s.NotesStore().SyncDeleteNote(id)
}

func (s *Store) GetNoteLock(id string) (*NoteLock, error) {
	l, err := s.NotesStore().GetNoteLock(id)
	return l, mapNoteErr(err)
}

func (s *Store) SetNoteLock(id string, l NoteLock) error {
	return mapNoteErr(s.NotesStore().SetNoteLock(id, l))
}

func (s *Store) ClearNoteLock(id, content string) error {
	return mapNoteErr(s.NotesStore().ClearNoteLock(id, content))
}

func (s *Store) CreateNoteDiagram(d NoteDiagram) (*NoteDiagram, error) {
	out, err := s.NotesStore().CreateNoteDiagram(d)
	return out, mapNoteErr(err)
}

func (s *Store) GetNoteDiagram(id string) (*NoteDiagram, error) {
	out, err := s.NotesStore().GetNoteDiagram(id)
	return out, mapNoteErr(err)
}

func (s *Store) UpdateNoteDiagram(d NoteDiagram, expectedUpdatedAt *time.Time) (*NoteDiagram, error) {
	out, err := s.NotesStore().UpdateNoteDiagram(d, expectedUpdatedAt)
	return out, mapNoteErr(err)
}

func (s *Store) ListNoteBacklinks(dstID string) ([]NoteBacklink, error) {
	return s.NotesStore().ListNoteBacklinks(dstID)
}

func (s *Store) ListNoteLinks() ([]NoteLinkEdge, error) {
	return s.NotesStore().ListNoteLinks()
}

func (s *Store) RebuildAllNoteLinks() error {
	return s.NotesStore().RebuildAllNoteLinks()
}

func (s *Store) ListNoteTargets(noteID string) ([]NotePublishTarget, error) {
	return s.NotesStore().ListNoteTargets(noteID)
}

func (s *Store) AddNoteTarget(t NotePublishTarget) (*NotePublishTarget, error) {
	out, err := s.NotesStore().AddNoteTarget(t)
	return out, mapNoteErr(err)
}

func (s *Store) DeleteNoteTarget(noteID, id string) error {
	return mapNoteErr(s.NotesStore().DeleteNoteTarget(noteID, id))
}

func (s *Store) SoftDeleteNoteDiagram(id string) error {
	return mapNoteErr(s.NotesStore().SoftDeleteNoteDiagram(id))
}

func (s *Store) PurgeNoteDiagram(id string) error {
	return mapNoteErr(s.NotesStore().PurgeNoteDiagram(id))
}

func (s *Store) ListAllNotesForSync() ([]NoteSyncRow, error) {
	return s.NotesStore().ListAllNotesForSync()
}

func (s *Store) NoteSubtreeIDs(id string) ([]string, error) {
	return s.NotesStore().NoteSubtreeIDs(id)
}

func (s *Store) SyncUpsertNoteDiagram(d NoteDiagram) error {
	return s.NotesStore().SyncUpsertNoteDiagram(d)
}

func (s *Store) SetNoteDiagramLock(id string, iter int, salt, data []byte, aad string) error {
	return mapNoteErr(s.NotesStore().SetNoteDiagramLock(id, iter, salt, data, aad))
}

func (s *Store) ClearNoteDiagramLock(id, sceneJSON, previewSVG string) error {
	return mapNoteErr(s.NotesStore().ClearNoteDiagramLock(id, "", "", sceneJSON, previewSVG))
}
