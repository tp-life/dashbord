// 笔记回收站与版本历史。回收按批次保留目录，彻底删除前保留可恢复的本机修订。
package notes

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"sort"
	"time"

	"github.com/google/uuid"
)

const (
	// TrashRetentionDays is how long trashed notes stay in the recycle bin before auto-purge.
	TrashRetentionDays = 30
	// SessionRevisionInterval is the minimum gap before creating a new "session" snapshot.
	SessionRevisionInterval = 10 * time.Minute
	// MaxAutoRevisionsPerNote caps non-manual revisions stored locally per note.
	MaxAutoRevisionsPerNote = 200
)

// TrashBatch groups a deleted note and its sub-pages that were trashed together.
type TrashBatch struct {
	BatchID             string    `json:"batch_id"`
	RootNoteID          string    `json:"root_note_id"`
	Title               string    `json:"title"`
	Icon                string    `json:"icon"`
	Count               int       `json:"count"`
	DeletedAt           time.Time `json:"deleted_at"`
	Device              string    `json:"device"`
	DaysLeft            int       `json:"days_left"`
	ModifiedAfterDelete bool      `json:"modified_after_delete"`
	Notes               []Note    `json:"notes"`
}

// NoteRevision 是单篇修订的元数据。修订默认留在本机并纳入整机备份。
// 开启笔记历史同步后，新增修订按自身 ID 写入 notes 的同步队列，导入修订不重复发出变更。
type NoteRevision struct {
	ID        string    `json:"id"`
	NoteID    string    `json:"note_id"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon"`
	Hash      string    `json:"hash"`
	Kind      string    `json:"kind"` // session | external | sync | restore | manual
	Label     string    `json:"label"`
	Size      int       `json:"size"`
	Locked    bool      `json:"locked"`
	CreatedAt time.Time `json:"created_at"`
}

// NoteRevisionDetail carries the body (plaintext or base64-encoded ciphertext for locked notes).
type NoteRevisionDetail struct {
	NoteRevision
	Content   string `json:"content,omitempty"`
	SealedB64 string `json:"sealed_b64,omitempty"`
}

// LargeChangeAlert describes a recent external/sync overwrite that removed >= 30% of content.
type LargeChangeAlert struct {
	RevisionID string    `json:"revision_id"`
	Kind       string    `json:"kind"`
	Label      string    `json:"label"`
	PrevSize   int       `json:"prev_size"`
	CurSize    int       `json:"cur_size"`
	At         time.Time `json:"at"`
}

// ---------------------------------------------------------------- Trash

// TrashNote moves id and its descendants into the recycle bin under one shared batch ID.
// Schedule/todo references are intentionally preserved until permanent purge.
func (s *Store) TrashNote(id, deviceName string) (batchID string, count int, err error) {
	ids, err := s.noteSubtree(id)
	if err != nil {
		return "", 0, err
	}
	batchID = uuid.NewString()
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return "", 0, err
	}
	defer tx.Rollback()
	for _, nid := range ids {
		if _, err := tx.Exec(
			`UPDATE notes_pages SET deleted_at=?, trash_batch=?, trash_device=?, updated_at=? WHERE id=? AND deleted_at IS NULL`,
			now, batchID, deviceName, now, nid,
		); err != nil {
			return "", 0, err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", 0, err
	}
	for _, nid := range ids {
		// Trashing is an update (deleted=false), NOT a tombstone!
		s.RecordSyncChange(SyncModNotes, "note", nid, false)
	}
	s.purgeDigests(ids, false)
	return batchID, len(ids), nil
}

// TrashCount returns the number of trashed notes.
func (s *Store) TrashCount() (int, error) {
	var n int
	err := s.db.QueryRow(`SELECT COUNT(*) FROM notes_pages WHERE deleted_at IS NOT NULL`).Scan(&n)
	return n, err
}

// ListTrashBatches returns trashed notes grouped by trash_batch, newest deleted first.
func (s *Store) ListTrashBatches() ([]TrashBatch, error) {
	rows, err := s.db.Query(`SELECT ` + noteCols + ` FROM notes_pages WHERE deleted_at IS NOT NULL ORDER BY deleted_at DESC, created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byBatch := map[string][]Note{}
	order := []string{}
	for rows.Next() {
		n, err := scanNote(rows)
		if err != nil {
			return nil, err
		}
		n.Excerpt = NoteExcerpt(n.Content)
		n.Content = ""
		bid := n.TrashBatch
		if bid == "" {
			bid = n.ID
		}
		if _, exists := byBatch[bid]; !exists {
			order = append(order, bid)
		}
		byBatch[bid] = append(byBatch[bid], n)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	now := time.Now().UTC()
	out := make([]TrashBatch, 0, len(order))
	for _, bid := range order {
		notes := byBatch[bid]
		inBatch := map[string]bool{}
		for _, n := range notes {
			inBatch[n.ID] = true
		}
		root := notes[0]
		for _, n := range notes {
			if n.ParentID == "" || !inBatch[n.ParentID] {
				root = n
				break
			}
		}
		delAt := now
		if root.DeletedAt != nil {
			delAt = root.DeletedAt.UTC()
		}
		latestMod := delAt
		modAfter := false
		for _, n := range notes {
			if n.DeletedAt != nil && n.DeletedAt.After(delAt) {
				delAt = n.DeletedAt.UTC()
			}
			if n.UpdatedAt.After(latestMod) {
				latestMod = n.UpdatedAt.UTC()
			}
			if n.DeletedAt != nil && n.UpdatedAt.After(n.DeletedAt.Add(2*time.Second)) {
				modAfter = true
			}
		}
		expiresAt := latestMod.Add(TrashRetentionDays * 24 * time.Hour)
		daysLeft := int(expiresAt.Sub(now).Hours() / 24)
		if daysLeft < 0 {
			daysLeft = 0
		}
		out = append(out, TrashBatch{
			BatchID:             bid,
			RootNoteID:          root.ID,
			Title:               root.Title,
			Icon:                root.Icon,
			Count:               len(notes),
			DeletedAt:           delAt,
			Device:              root.TrashDevice,
			DaysLeft:            daysLeft,
			ModifiedAfterDelete: modAfter,
			Notes:               notes,
		})
	}
	return out, nil
}

// RestoreTrashBatch restores every note belonging to batchID (or a single trashed note whose ID == batchID).
// Any note whose parent no longer exists or is still trashed is restored to root.
func (s *Store) RestoreTrashBatch(batchID string) (int, error) {
	rows, err := s.db.Query(`SELECT id, COALESCE(parent_id, '') FROM notes_pages WHERE deleted_at IS NOT NULL AND (trash_batch=? OR (trash_batch='' AND id=?))`, batchID, batchID)
	if err != nil {
		return 0, err
	}
	type pair struct{ id, parent string }
	var items []pair
	inBatch := map[string]bool{}
	for rows.Next() {
		var p pair
		if err := rows.Scan(&p.id, &p.parent); err != nil {
			_ = rows.Close()
			return 0, err
		}
		items = append(items, p)
		inBatch[p.id] = true
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(items) == 0 {
		return 0, ErrNotFound
	}
	now := time.Now().UTC()
	// 每日闪记恢复同日笔记时沿用外部事务，恢复与追加一起失败或生效。
	// 独立恢复仍由此方法独占事务并负责释放，禁止在外部事务内嵌套 Begin。
	tx := s.db
	var local *sql.Tx
	if s.captureTx == nil {
		local, err = s.db.Begin()
		if err != nil {
			return 0, err
		}
		defer local.Rollback()
		tx = restoreDB{local}
	}
	for _, it := range items {
		newParent := it.parent
		if newParent != "" && !inBatch[newParent] {
			var activeCount int
			_ = tx.QueryRow(`SELECT COUNT(*) FROM notes_pages WHERE id=? AND deleted_at IS NULL`, newParent).Scan(&activeCount)
			if activeCount == 0 {
				newParent = ""
			}
		}
		if _, err := tx.Exec(
			`UPDATE notes_pages SET parent_id=?, deleted_at=NULL, trash_batch='', trash_device='', updated_at=? WHERE id=?`,
			nullID(newParent), now, it.id,
		); err != nil {
			return 0, err
		}
	}
	if local != nil {
		if err := local.Commit(); err != nil {
			return 0, err
		}
	}
	for _, it := range items {
		s.RecordSyncChange(SyncModNotes, "note", it.id, false)
	}
	return len(items), nil
}

// PurgeNote permanently removes id and its active/same-batch descendants (children already trashed
// in a separate batch are detached to root rather than cascade-deleted), clears schedule/todo
// references, saves a local pre-purge safety revision, and emits sync tombstones.
func (s *Store) PurgeNote(id string) (int, []string, error) {
	target, err := s.GetNote(id)
	if err != nil {
		return 0, nil, err
	}
	sub, err := s.noteSubtree(id)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	for _, nid := range sub {
		if nid == id {
			ids = append(ids, nid)
			continue
		}
		if n, err := s.GetNote(nid); err == nil {
			// Skip children already in a DIFFERENT trash batch so they can be restored independently.
			if n.DeletedAt != nil && n.TrashBatch != target.TrashBatch {
				continue
			}
		}
		ids = append(ids, nid)
	}
	return s.purgeNoteIDs(ids)
}

// PurgeTrashBatch 彻底清理 batchID（string，回收批次号或旧版单篇标识）对应的笔记。
// 返回删除数量、页面标识与错误。查询失败或批次不存在时不删除，实际删除由 purgeNoteIDs 在事务内完成。
func (s *Store) PurgeTrashBatch(batchID string) (int, []string, error) {
	// 批次中可能包含多棵树。只使用明确属于本批次的行，重新展开后代会误删先前独立回收的子页面。
	rows, err := s.db.Query(`SELECT id FROM notes_pages WHERE deleted_at IS NOT NULL AND (trash_batch=? OR (trash_batch='' AND id=?))`, batchID, batchID)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return 0, nil, err
		}
		ids = append(ids, id)
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	if len(ids) == 0 {
		return 0, nil, ErrNotFound
	}
	return s.purgeNoteIDsInBatch(ids, batchID)
}

// EmptyTrash permanently deletes all trashed notes.
func (s *Store) EmptyTrash() (int, []string, error) {
	rows, err := s.db.Query(`SELECT id FROM notes_pages WHERE deleted_at IS NOT NULL`)
	if err != nil {
		return 0, nil, err
	}
	var ids []string
	for rows.Next() {
		var nid string
		if err := rows.Scan(&nid); err == nil {
			ids = append(ids, nid)
		}
	}
	_ = rows.Close()
	if len(ids) == 0 {
		return 0, nil, nil
	}
	return s.purgeNoteIDs(ids)
}

// PurgeExpiredTrash permanently deletes trashed notes whose max(deleted_at, updated_at) + 30d <= now.
func (s *Store) PurgeExpiredTrash(now time.Time) (int, []string, error) {
	cutoff := now.UTC().Add(-TrashRetentionDays * 24 * time.Hour)
	rows, err := s.db.Query(`SELECT id, deleted_at, updated_at FROM notes_pages WHERE deleted_at IS NOT NULL`)
	if err != nil {
		return 0, nil, err
	}
	var expired []string
	for rows.Next() {
		var nid string
		var delAt, updAt time.Time
		if err := rows.Scan(&nid, &delAt, &updAt); err != nil {
			continue
		}
		ref := delAt.UTC()
		if updAt.UTC().After(ref) {
			ref = updAt.UTC()
		}
		if !ref.After(cutoff) {
			expired = append(expired, nid)
		}
	}
	_ = rows.Close()
	if len(expired) == 0 {
		return 0, nil, nil
	}
	return s.purgeNoteIDs(expired)
}

// purgeNoteIDs 按 ids（[]string，已确定的清理范围）永久删除页面，返回数量、标识与事务错误。
// 通用清理由调用方决定范围，指定批次的清理另在写事务内核对批次归属。
func (s *Store) purgeNoteIDs(ids []string) (int, []string, error) {
	return s.purgeNoteIDsInBatch(ids, "")
}

// purgeNoteIDsInBatch 删除 ids（[]string）内页面，batchID（string）非空时要求仍属于该回收批次。
// 返回实际删除数、页面标识和错误。事务内任一页面已恢复、子页面分离失败或并发写入冲突均整批回滚。
func (s *Store) purgeNoteIDsInBatch(ids []string, batchID string) (int, []string, error) {
	if len(ids) == 0 {
		return 0, nil, nil
	}
	// 沿用原有的删除前保护，在开启写事务前保存本机修订，避免占用同一数据库连接。
	for _, nid := range ids {
		if r, err := s.GetNoteForSync(nid); err == nil {
			_, _, _ = s.SaveNoteRevision(r.ID, r.Title, r.Icon, r.Content, r.LockData, "restore", "彻底删除前自动备份")
		}
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, nil, err
	}
	defer tx.Rollback()
	// 回收列表与最终删除之间可能发生撤销或远端恢复。先在同一快照内核对所有成员，
	// 再分离批次之外的子页面，防止外键级联删除用户未确认的内容。
	purgeSet := map[string]bool{}
	for _, nid := range ids {
		if batchID != "" {
			var belongs bool
			if err := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM notes_pages WHERE id=? AND deleted_at IS NOT NULL AND (trash_batch=? OR (trash_batch='' AND id=?)))`, nid, batchID, batchID).Scan(&belongs); err != nil {
				return 0, nil, err
			}
			if !belongs {
				return 0, nil, errors.New("回收批次已变化，请刷新后重试")
			}
		}
		purgeSet[nid] = true
	}
	var detached []string
	for _, nid := range ids {
		rows, err := tx.Query(`SELECT id FROM notes_pages WHERE parent_id=?`, nid)
		if err != nil {
			return 0, nil, err
		}
		for rows.Next() {
			var cid string
			if err := rows.Scan(&cid); err != nil {
				_ = rows.Close()
				return 0, nil, err
			}
			if !purgeSet[cid] {
				detached = append(detached, cid)
			}
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return 0, nil, err
		}
	}
	for _, cid := range detached {
		if _, err := tx.Exec(`UPDATE notes_pages SET parent_id=NULL WHERE id=?`, cid); err != nil {
			return 0, nil, err
		}
	}
	for _, nid := range ids {
		if _, err := tx.Exec(`DELETE FROM notes_pages WHERE id=?`, nid); err != nil {
			return 0, nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, nil, err
	}
	// 分离属于目录变更，不发送删除墓碑。保留原时间可避免延长其他批次的回收期限。
	for _, cid := range detached {
		s.RecordSyncChange(SyncModNotes, "note", cid, false)
	}
	for _, nid := range ids {
		s.RecordSyncChange(SyncModNotes, "note", nid, true)
	}
	s.purgeDigests(ids, false)
	s.notifyNotesPurged(ids, true)
	return len(ids), ids, nil
}

// ---------------------------------------------------------------- Revisions (local only)

func revisionHash(content string, sealed []byte) string {
	h := sha256.New()
	if len(sealed) > 0 {
		h.Write([]byte("sealed:"))
		h.Write(sealed)
	} else {
		h.Write([]byte("plain:"))
		h.Write([]byte(content))
	}
	return hex.EncodeToString(h.Sum(nil))
}

func gzipString(s string) ([]byte, error) {
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := io.WriteString(w, s); err != nil {
		_ = w.Close()
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gunzipBytes(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	r, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	defer r.Close()
	out, err := io.ReadAll(r)
	return string(out), err
}

// SaveNoteRevision 使用 noteID、title、icon、content（字符串，页面标识与内容）和 sealed（可选密文）创建当前快照。
// kind 与 label（字符串）记录来源和名称。返回修订、是否新增与错误，重复的非手工快照无需再次写入。
func (s *Store) SaveNoteRevision(noteID, title, icon, content string, sealed []byte, kind, label string) (*NoteRevision, bool, error) {
	return s.SaveNoteRevisionAt(noteID, title, icon, content, sealed, kind, label, time.Now().UTC())
}

// SaveNoteRevisionAt 接收与 SaveNoteRevision 相同的字符串与密文参数，以及 at（time.Time，快照时间）。
// 返回新增修订、是否新增与压缩或数据库错误。写入为单行插入，串行编辑命令在上层持锁；
// 其他调用者同时插入相同版本时，内容去重仅尽力而为，不会覆盖已有快照。
func (s *Store) SaveNoteRevisionAt(noteID, title, icon, content string, sealed []byte, kind, label string, at time.Time) (*NoteRevision, bool, error) {
	// 授权调用可能持有解密标题。快照只存可公开占位符，真实值已在对应历史密文中。
	if metadataSealed(sealed) {
		title, icon = hiddenNoteTitle, ""
	}
	if noteID == "" {
		return nil, false, errors.New("missing note_id")
	}
	if kind == "" {
		kind = "session"
	}
	h := revisionHash(content, sealed)
	// Deduplicate against latest revision (manual snapshots with an explicit label still dedupe only if same hash & non-manual).
	if kind != "manual" {
		var prevHash string
		err := s.db.QueryRow(`SELECT hash FROM notes_revisions WHERE note_id=? ORDER BY created_at DESC LIMIT 1`, noteID).Scan(&prevHash)
		if err == nil && prevHash == h {
			return nil, false, nil
		}
	}
	var gz, sealedArg any
	var size int
	if len(sealed) > 0 {
		sealedArg = sealed
		size = len(sealed)
	} else {
		compressed, err := gzipString(content)
		if err != nil {
			return nil, false, err
		}
		gz = compressed
		size = len([]rune(content))
	}
	rev := NoteRevision{
		ID:        uuid.NewString(),
		NoteID:    noteID,
		Title:     title,
		Icon:      icon,
		Hash:      h,
		Kind:      kind,
		Label:     label,
		Size:      size,
		Locked:    len(sealed) > 0,
		CreatedAt: at.UTC(),
	}
	_, err := s.db.Exec(
		`INSERT INTO notes_revisions (id, note_id, title, icon, content_gz, sealed, hash, kind, label, size, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		rev.ID, rev.NoteID, rev.Title, rev.Icon, gz, sealedArg, rev.Hash, rev.Kind, rev.Label, rev.Size, rev.CreatedAt,
	)
	if err != nil {
		return nil, false, err
	}
	if ns, serr := s.GetNotesSettings(); serr == nil && ns.SyncRevisions {
		s.RecordSyncChange(SyncModNotes, "revision", rev.ID, false)
	}
	return &rev, true, nil
}

// NoteRevisionSyncRow 是用于同步与整机备份的修订完整记录（保留明文或密文形态）。
type NoteRevisionSyncRow struct {
	ID        string
	NoteID    string
	Title     string
	Icon      string
	Content   string
	Sealed    []byte
	Hash      string
	Kind      string
	Label     string
	Size      int
	CreatedAt time.Time
}

// ListAllNoteRevisionsForSync 枚举本机所有修订记录，供开启历史同步或整机备份时导出。
func (s *Store) ListAllNoteRevisionsForSync() ([]NoteRevisionSyncRow, error) {
	rows, err := s.db.Query(`
		SELECT id, note_id, title, icon, content_gz, sealed, hash, kind, label, size, created_at
		FROM notes_revisions ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []NoteRevisionSyncRow
	for rows.Next() {
		var r NoteRevisionSyncRow
		var gz []byte
		if err := rows.Scan(&r.ID, &r.NoteID, &r.Title, &r.Icon, &gz, &r.Sealed, &r.Hash, &r.Kind, &r.Label, &r.Size, &r.CreatedAt); err != nil {
			return nil, err
		}
		if len(r.Sealed) == 0 && len(gz) > 0 {
			if plain, gerr := gunzipBytes(gz); gerr == nil {
				r.Content = plain
			}
		}
		r.CreatedAt = r.CreatedAt.UTC()
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetNoteRevisionForSync 按修订 ID 读取完整记录，供增量同步导出单条修订。
func (s *Store) GetNoteRevisionForSync(revID string) (*NoteRevisionSyncRow, error) {
	var r NoteRevisionSyncRow
	var gz []byte
	err := s.db.QueryRow(`
		SELECT id, note_id, title, icon, content_gz, sealed, hash, kind, label, size, created_at
		FROM notes_revisions WHERE id=?`, revID).
		Scan(&r.ID, &r.NoteID, &r.Title, &r.Icon, &gz, &r.Sealed, &r.Hash, &r.Kind, &r.Label, &r.Size, &r.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if len(r.Sealed) == 0 && len(gz) > 0 {
		if plain, gerr := gunzipBytes(gz); gerr == nil {
			r.Content = plain
		}
	}
	r.CreatedAt = r.CreatedAt.UTC()
	return &r, nil
}

// SyncUpsertNoteRevision 写入远端同步或整机备份恢复的修订记录。
// 严禁调用 RecordSyncChange（AGENTS.md §1.2-2 防回环）。
func (s *Store) SyncUpsertNoteRevision(r NoteRevisionSyncRow) error {
	if r.ID == "" || r.NoteID == "" {
		return errors.New("missing revision id or note_id")
	}
	var gzArg, sealedArg any
	size := r.Size
	if len(r.Sealed) > 0 {
		sealedArg = r.Sealed
		if metadataSealed(r.Sealed) {
			r.Title, r.Icon = hiddenNoteTitle, ""
		}
		if size == 0 {
			size = len(r.Sealed)
		}
	} else {
		compressed, err := gzipString(r.Content)
		if err != nil {
			return err
		}
		gzArg = compressed
		if size == 0 {
			size = len([]rune(r.Content))
		}
	}
	h := r.Hash
	if h == "" {
		h = revisionHash(r.Content, r.Sealed)
	}
	kind := r.Kind
	if kind == "" {
		kind = "session"
	}
	_, err := s.remoteExec(`
		INSERT INTO notes_revisions (id, note_id, title, icon, content_gz, sealed, hash, kind, label, size, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			note_id=excluded.note_id,
			title=excluded.title,
			icon=excluded.icon,
			content_gz=excluded.content_gz,
			sealed=excluded.sealed,
			hash=excluded.hash,
			kind=excluded.kind,
			label=excluded.label,
			size=excluded.size,
			created_at=excluded.created_at`,
		r.ID, r.NoteID, r.Title, r.Icon, gzArg, sealedArg, h, kind, r.Label, size, r.CreatedAt.UTC(),
	)
	return err
}

// SyncDeleteNoteRevision 删除一条远端同步墓碑对应的修订记录；严禁调用 RecordSyncChange。
func (s *Store) SyncDeleteNoteRevision(revID string) error {
	_, err := s.remoteExec(`DELETE FROM notes_revisions WHERE id=?`, revID)
	return err
}

// ShouldSaveSessionRevision reports whether a new "session" snapshot should be taken before saving.
func (s *Store) ShouldSaveSessionRevision(noteID string, now time.Time) (bool, error) {
	var last time.Time
	err := s.db.QueryRow(`SELECT created_at FROM notes_revisions WHERE note_id=? ORDER BY created_at DESC LIMIT 1`, noteID).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return now.UTC().Sub(last.UTC()) >= SessionRevisionInterval, nil
}

// ListNoteRevisions lists revision metadata for noteID, newest first.
func (s *Store) ListNoteRevisions(noteID string) ([]NoteRevision, error) {
	rows, err := s.db.Query(`SELECT id, note_id, title, icon, hash, kind, label, size, sealed IS NOT NULL, created_at FROM notes_revisions WHERE note_id=? ORDER BY created_at DESC`, noteID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NoteRevision{}
	for rows.Next() {
		var r NoteRevision
		if err := rows.Scan(&r.ID, &r.NoteID, &r.Title, &r.Icon, &r.Hash, &r.Kind, &r.Label, &r.Size, &r.Locked, &r.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CountNoteRevisions returns how many local revisions exist for noteID.
func (s *Store) CountNoteRevisions(noteID string) int {
	var n int
	_ = s.db.QueryRow(`SELECT COUNT(*) FROM notes_revisions WHERE note_id=?`, noteID).Scan(&n)
	return n
}

// GetNoteRevision returns one revision with its decompressed plaintext or raw ciphertext.
func (s *Store) GetNoteRevision(noteID, revID string) (*NoteRevisionDetail, []byte, error) {
	var d NoteRevisionDetail
	var gz, sealed []byte
	err := s.db.QueryRow(
		`SELECT id, note_id, title, icon, content_gz, sealed, hash, kind, label, size, created_at FROM notes_revisions WHERE note_id=? AND id=?`,
		noteID, revID,
	).Scan(&d.ID, &d.NoteID, &d.Title, &d.Icon, &gz, &sealed, &d.Hash, &d.Kind, &d.Label, &d.Size, &d.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, ErrNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	if len(sealed) > 0 {
		d.Locked = true
		d.SealedB64 = base64.StdEncoding.EncodeToString(sealed)
	} else {
		plain, err := gunzipBytes(gz)
		if err != nil {
			return nil, nil, err
		}
		d.Content = plain
	}
	return &d, sealed, nil
}

// LatestExternalOrSyncLargeDrop checks if the most recent external/sync snapshot was taken within
// the last 24 hours and resulted in >= 30% content length reduction (for plaintext notes).
func (s *Store) LatestExternalOrSyncLargeDrop(noteID string, curRuneLen int) *LargeChangeAlert {
	var r NoteRevision
	err := s.db.QueryRow(
		`SELECT id, note_id, title, icon, hash, kind, label, size, sealed IS NOT NULL, created_at FROM notes_revisions WHERE note_id=? AND kind IN ('external', 'sync') ORDER BY created_at DESC LIMIT 1`,
		noteID,
	).Scan(&r.ID, &r.NoteID, &r.Title, &r.Icon, &r.Hash, &r.Kind, &r.Label, &r.Size, &r.Locked, &r.CreatedAt)
	if err != nil || r.Locked || r.Size < 50 {
		return nil
	}
	if time.Since(r.CreatedAt) > 24*time.Hour {
		return nil
	}
	if float64(r.Size-curRuneLen)/float64(r.Size) >= 0.30 {
		return &LargeChangeAlert{
			RevisionID: r.ID,
			Kind:       r.Kind,
			Label:      r.Label,
			PrevSize:   r.Size,
			CurSize:    curRuneLen,
			At:         r.CreatedAt,
		}
	}
	return nil
}

// PruneNoteRevisions applies the retention policy (24h all, 30d daily last, 180d weekly last,
// >180d delete; manual kept forever; cap 200 non-manual per note; orphan revisions removed after 7d).
func (s *Store) PruneNoteRevisions(now time.Time) (int, error) {
	now = now.UTC()
	removed := 0

	// 1. Delete orphan revisions whose note no longer exists and whose latest revision is > 7 days old.
	orphanCut := now.Add(-7 * 24 * time.Hour)
	res, err := s.db.Exec(`DELETE FROM notes_revisions WHERE note_id NOT IN (SELECT id FROM notes_pages) AND created_at < ?`, orphanCut)
	if err != nil {
		return 0, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		removed += int(n)
	}

	// 2. Per-note retention for non-manual revisions.
	noteRows, err := s.db.Query(`SELECT DISTINCT note_id FROM notes_revisions WHERE kind != 'manual'`)
	if err != nil {
		return removed, err
	}
	var noteIDs []string
	for noteRows.Next() {
		var nid string
		if noteRows.Scan(&nid) == nil {
			noteIDs = append(noteIDs, nid)
		}
	}
	_ = noteRows.Close()

	cut24h := now.Add(-24 * time.Hour)
	cut30d := now.Add(-30 * 24 * time.Hour)
	cut180d := now.Add(-180 * 24 * time.Hour)

	for _, nid := range noteIDs {
		rows, err := s.db.Query(`SELECT id, created_at FROM notes_revisions WHERE note_id=? AND kind != 'manual' ORDER BY created_at DESC`, nid)
		if err != nil {
			continue
		}
		type item struct {
			id string
			at time.Time
		}
		var list []item
		for rows.Next() {
			var it item
			if rows.Scan(&it.id, &it.at) == nil {
				it.at = it.at.UTC()
				list = append(list, it)
			}
		}
		_ = rows.Close()

		var keep []item
		var drop []string
		seenDay := map[string]bool{}
		seenWeek := map[string]bool{}
		for _, it := range list {
			switch {
			case it.at.After(cut24h):
				keep = append(keep, it)
			case it.at.After(cut30d):
				dayKey := it.at.Format("2006-01-02")
				if !seenDay[dayKey] {
					seenDay[dayKey] = true
					keep = append(keep, it)
				} else {
					drop = append(drop, it.id)
				}
			case it.at.After(cut180d):
				y, w := it.at.ISOWeek()
				weekKey := it.at.Format("2006") + "-" + string(rune('0'+w/10)) + string(rune('0'+w%10)) + "-" + string(rune('0'+y%10))
				if !seenWeek[weekKey] {
					seenWeek[weekKey] = true
					keep = append(keep, it)
				} else {
					drop = append(drop, it.id)
				}
			default:
				drop = append(drop, it.id)
			}
		}
		if len(keep) > MaxAutoRevisionsPerNote {
			sort.Slice(keep, func(i, j int) bool { return keep[i].at.After(keep[j].at) })
			for _, extra := range keep[MaxAutoRevisionsPerNote:] {
				drop = append(drop, extra.id)
			}
		}
		for _, rid := range drop {
			if _, err := s.db.Exec(`DELETE FROM notes_revisions WHERE id=?`, rid); err == nil {
				removed++
			}
		}
	}
	return removed, nil
}

// NoteRevisionsStats returns total revision count and compressed storage bytes on this device.
func (s *Store) NoteRevisionsStats() (count int, totalBytes int64, err error) {
	err = s.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(COALESCE(LENGTH(content_gz), 0) + COALESCE(LENGTH(sealed), 0)), 0) FROM notes_revisions`).Scan(&count, &totalBytes)
	return count, totalBytes, err
}

// ClearNoteRevisions deletes local revisions (keeping manual ones when keepManual is true).
func (s *Store) ClearNoteRevisions(keepManual bool) (int, error) {
	q := `DELETE FROM notes_revisions`
	if keepManual {
		q += ` WHERE kind != 'manual'`
	}
	res, err := s.db.Exec(q)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

// TransformNoteRevisions rewrites local revision payloads for noteID inside a single transaction
// (used when locking a note, rotating its password, or removing its password so plaintext snapshots
// never linger on disk and older encrypted snapshots stay decryptable under the new key).
func (s *Store) TransformNoteRevisions(noteID string, fn func(plain string, sealed []byte) (newPlain string, newSealed []byte, changed bool, err error)) error {
	rows, err := s.db.Query(`SELECT id, content_gz, sealed FROM notes_revisions WHERE note_id=?`, noteID)
	if err != nil {
		return err
	}
	type revRow struct {
		id     string
		gz     []byte
		sealed []byte
	}
	var list []revRow
	for rows.Next() {
		var r revRow
		if err := rows.Scan(&r.id, &r.gz, &r.sealed); err != nil {
			_ = rows.Close()
			return err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return err
	}
	_ = rows.Close()
	if len(list) == 0 {
		return nil
	}

	type update struct {
		id     string
		gz     any
		sealed any
		size   int
		hash   string
	}
	var updates []update
	wipedPlain := false
	for _, r := range list {
		var plain string
		if len(r.sealed) == 0 && len(r.gz) > 0 {
			p, gerr := gunzipBytes(r.gz)
			if gerr != nil {
				continue
			}
			plain = p
		}
		newPlain, newSealed, changed, terr := fn(plain, r.sealed)
		if terr != nil {
			return terr
		}
		if !changed {
			continue
		}
		var gzArg, sealedArg any
		var size int
		if len(newSealed) > 0 {
			sealedArg = newSealed
			size = len(newSealed)
			if len(r.sealed) == 0 {
				wipedPlain = true
			}
		} else {
			compressed, cerr := gzipString(newPlain)
			if cerr != nil {
				return cerr
			}
			gzArg = compressed
			size = len([]rune(newPlain))
		}
		updates = append(updates, update{
			id:     r.id,
			gz:     gzArg,
			sealed: sealedArg,
			size:   size,
			hash:   revisionHash(newPlain, newSealed),
		})
	}
	if len(updates) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, u := range updates {
		if _, err := tx.Exec(`UPDATE notes_revisions SET content_gz=?, sealed=?, size=?, hash=? WHERE id=?`, u.gz, u.sealed, u.size, u.hash, u.id); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if wipedPlain {
		_, _ = s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	}
	return nil
}
