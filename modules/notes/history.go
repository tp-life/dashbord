package notes

import (
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

const maintenanceInterval = 6 * time.Hour

// Start starts the background maintenance loop (30-day trash auto-purge + revision retention pruning).
// Implements module.Lifecycle; idempotent and safe to restart.
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.stopMu.Unlock()
	go func() {
		defer close(done)
		first := time.NewTimer(30 * time.Second)
		defer first.Stop()
		select {
		case <-stop:
			return
		case <-first.C:
		}
		m.runMaintenance()
		t := time.NewTicker(maintenanceInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				m.runMaintenance()
			}
		}
	}()
}

// Stop halts the background maintenance loop.
func (m *Module) Stop() {
	m.stopMu.Lock()
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.stopMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (m *Module) runMaintenance() {
	now := time.Now().UTC()
	if n, _, err := m.st.PurgeExpiredTrash(now); err != nil {
		log.Printf("[notes] 清理过期回收站失败: %v", err)
	} else if n > 0 {
		m.changed("")
	}
	if _, err := m.st.PruneNoteRevisions(now); err != nil {
		log.Printf("[notes] 清理历史版本失败: %v", err)
	}
	m.expireQuarantine(now)
}

func (m *Module) localDeviceName() string {
	if name := m.st.deviceName(); name != "" {
		return name
	}
	if host, err := os.Hostname(); err == nil && host != "" {
		return host
	}
	return "本机"
}

// snapshotBeforeEdit saves a "session" revision if >= 10 min elapsed since the last revision.
func (m *Module) snapshotBeforeEdit(cur *Note) {
	if cur == nil || cur.DeletedAt != nil {
		return
	}
	ok, err := m.st.ShouldSaveSessionRevision(cur.ID, time.Now().UTC())
	if err != nil || !ok {
		return
	}
	if cur.Locked {
		if l, err := m.st.GetNoteLock(cur.ID); err == nil && l != nil {
			_, _, _ = m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, "", l.Sealed, "session", "")
		}
		return
	}
	if cur.Content != "" {
		_, _, _ = m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, cur.Content, nil, "session", "")
	}
}

// snapshotExternal saves an "external" revision before external writers (append, plugin, AI, weekly review) modify a note.
func (m *Module) snapshotExternal(cur *Note, source string) {
	if cur == nil {
		return
	}
	if cur.Locked {
		if l, err := m.st.GetNoteLock(cur.ID); err == nil && l != nil {
			_, _, _ = m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, "", l.Sealed, "external", source)
		}
		return
	}
	_, _, _ = m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, cur.Content, nil, "external", source)
}

// snapshotConflict keeps the version a conflicting save is about to replace and returns its
// revision ID (an identical latest revision is reused).
func (m *Module) snapshotConflict(cur *Note) (string, error) {
	content, sealed := cur.Content, []byte(nil)
	if cur.Locked {
		l, err := m.st.GetNoteLock(cur.ID)
		if err != nil {
			return "", err
		}
		if l == nil {
			return "", errors.New("笔记已不再加密，请刷新")
		}
		content, sealed = "", l.Sealed
	}
	rev, _, err := m.st.SaveNoteRevision(cur.ID, cur.Title, cur.Icon, content, sealed, "external", "编辑冲突 · 被覆盖的版本")
	if err != nil {
		return "", err
	}
	if rev != nil {
		return rev.ID, nil
	}
	list, err := m.st.ListNoteRevisions(cur.ID)
	if err != nil {
		return "", err
	}
	if len(list) == 0 {
		return "", errors.New("没有找到历史版本")
	}
	return list[0].ID, nil
}

// ---------------------------------------------------------------- Trash HTTP handlers

func (m *Module) handleListTrash(w http.ResponseWriter, _ *http.Request) {
	batches, err := m.st.ListTrashBatches()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	total := 0
	for _, b := range batches {
		total += b.Count
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"batches": batches, "count": total})
}

func (m *Module) handleRestoreTrash(w http.ResponseWriter, r *http.Request) {
	batch := chi.URLParam(r, "batch")
	n, err := m.st.RestoreTrashBatch(batch)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("回收站批次不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "restored": n})
}

func (m *Module) handlePurgeTrashBatch(w http.ResponseWriter, r *http.Request) {
	batch := chi.URLParam(r, "batch")
	n, _, err := m.st.PurgeTrashBatch(batch)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("回收站批次不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "purged": n})
}

func (m *Module) handleEmptyTrash(w http.ResponseWriter, _ *http.Request) {
	n, _, err := m.st.EmptyTrash()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "purged": n})
}

// ---------------------------------------------------------------- Revision HTTP handlers

func (m *Module) handleListRevisions(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	list, err := m.st.ListNoteRevisions(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"revisions": list})
}

func (m *Module) handleGetRevision(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rid := chi.URLParam(r, "rid")
	var noteKey []byte
	if n, nerr := m.st.GetNote(id); nerr == nil && n.Locked {
		_, key, kerr := m.noteContent(r, n)
		if kerr != nil {
			writeLockErr(w, kerr)
			return
		}
		noteKey = key
	}
	rev, sealed, err := m.st.GetNoteRevision(id, rid)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("历史版本不存在"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	// If locked note is unlocked in this session, decrypt the revision using the active unlock key.
	if rev.Locked && len(sealed) > 0 && len(noteKey) > 0 {
		if plain, derr := unseal(noteKey, sealed, noteAAD(id)); derr == nil {
			rev.Content = string(plain)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, rev)
}

func (m *Module) handleCreateRevision(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Label string `json:"label"`
	}
	_ = decode(w, r, &in)
	n, err := m.st.GetNote(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	var sealed []byte
	content := n.Content
	if n.Locked {
		l, err := m.st.GetNoteLock(id)
		if err != nil || l == nil {
			httpx.WriteErr(w, http.StatusInternalServerError, errors.New("读取加密内容失败"))
			return
		}
		sealed = l.Sealed
		content = ""
	}
	label := strings.TrimSpace(in.Label)
	if label == "" {
		label = "手动保存"
	}
	rev, _, err := m.st.SaveNoteRevision(id, n.Title, n.Icon, content, sealed, "manual", label)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, rev)
}

func (m *Module) handleRestoreRevision(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rid := chi.URLParam(r, "rid")
	cur, err := m.st.GetNote(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	if cur.DeletedAt != nil {
		httpx.WriteErr(w, http.StatusConflict, errors.New("请先从回收站恢复该笔记再恢复历史版本"))
		return
	}
	var curKey []byte
	if cur.Locked {
		_, key, kerr := m.noteContent(r, cur)
		if kerr != nil {
			writeLockErr(w, kerr)
			return
		}
		curKey = key
	}
	rev, sealed, err := m.st.GetNoteRevision(id, rid)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}

	p := NotePatch{Title: &rev.Title, Icon: &rev.Icon}
	var decryptedPlain string
	if cur.Locked {
		if len(sealed) == 0 {
			// Restoring a plaintext revision into a currently locked note: seal with active unlock key.
			ciph, serr := seal(curKey, []byte(rev.Content), noteAAD(id))
			if serr != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, serr)
				return
			}
			p.Sealed = ciph
			decryptedPlain = rev.Content
		} else {
			// Must verify the revision ciphertext is decryptable with the current key before writing
			// it back into notes.lock_data (otherwise a revision from an old password/salt would brick the note).
			pl, derr := unseal(curKey, sealed, noteAAD(id))
			if derr != nil {
				httpx.WriteErr(w, http.StatusBadRequest, errors.New("该历史版本由旧密码加密且无法用当前密码解密，为防止损坏笔记已拒绝恢复"))
				return
			}
			p.Sealed = sealed
			decryptedPlain = string(pl)
		}
	} else {
		if len(sealed) > 0 {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("该历史版本为加密版本，当前笔记未加密"))
			return
		}
		content := rev.Content
		p.Content = &content
	}

	// Save current state as a "restore" revision before restoring, so restore itself is undoable.
	if cur.Locked {
		if l, lerr := m.st.GetNoteLock(id); lerr == nil && l != nil {
			_, _, _ = m.st.SaveNoteRevision(id, cur.Title, cur.Icon, "", l.Sealed, "restore", "恢复版本前自动备份")
		}
	} else {
		_, _, _ = m.st.SaveNoteRevision(id, cur.Title, cur.Icon, cur.Content, nil, "restore", "恢复版本前自动备份")
	}

	updated, err := m.st.UpdateNote(id, p)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if cur.Locked {
		updated.Content, updated.Unlocked = decryptedPlain, true
		m.recordSealedAssets(p.Sealed, decryptedPlain)
	}
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// POST /notes/{id}/revisions/{rid}/restore-new — 将指定历史版本恢复为一篇独立新笔记（不覆盖当前笔记）。
func (m *Module) handleRestoreRevisionAsNew(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rid := chi.URLParam(r, "rid")
	cur, err := m.st.GetNote(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	var curKey []byte
	if cur.Locked {
		_, key, kerr := m.noteContent(r, cur)
		if kerr != nil {
			writeLockErr(w, kerr)
			return
		}
		curKey = key
	}
	rev, sealed, err := m.st.GetNoteRevision(id, rid)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	plain := rev.Content
	if len(sealed) > 0 {
		if len(curKey) == 0 {
			httpx.WriteErr(w, http.StatusLocked, errLocked)
			return
		}
		p, derr := unseal(curKey, sealed, noteAAD(id))
		if derr != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("该历史版本无法用当前密码解密"))
			return
		}
		plain = string(p)
	}
	baseTitle := strings.TrimSpace(rev.Title)
	if baseTitle == "" {
		baseTitle = strings.TrimSpace(cur.Title)
	}
	if baseTitle == "" {
		baseTitle = "无标题"
	}
	newTitle := baseTitle + "（历史恢复）"
	if cur.Locked {
		// 受保护笔记的历史恢复为新笔记时，必须保持同等加密保护，绝不降级为明文。
		l, err := m.st.GetNoteLock(id)
		if err != nil || l == nil {
			httpx.WriteErr(w, http.StatusInternalServerError, errors.New("读取加密参数失败"))
			return
		}
		created, err := m.st.CreateNote(Note{
			ParentID:  cur.ParentID,
			Title:     newTitle,
			Icon:      rev.Icon,
			Content:   "",
			AIExclude: cur.AIExclude,
		})
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		newLock, serr := sealWithKey(created.ID, curKey, l.Salt, l.Iter, plain)
		if serr != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, serr)
			return
		}
		if err := m.st.SetNoteLock(created.ID, newLock); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		m.unlock.addNote(r.Header.Get(unlockHeader), created.ID, curKey)
		created.Locked, created.Unlocked, created.Content = true, true, plain
		m.changed(created.ID)
		httpx.WriteJSON(w, http.StatusOK, created)
		return
	}
	created, err := m.st.CreateNote(Note{
		ParentID:  cur.ParentID,
		Title:     newTitle,
		Icon:      rev.Icon,
		Content:   plain,
		AIExclude: cur.AIExclude,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed(created.ID)
	httpx.WriteJSON(w, http.StatusOK, created)
}

func (m *Module) handleRevisionStats(w http.ResponseWriter, _ *http.Request) {
	count, bytes, err := m.st.NoteRevisionsStats()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"count": count, "bytes": bytes})
}

func (m *Module) handleClearRevisions(w http.ResponseWriter, r *http.Request) {
	keepManual := r.URL.Query().Get("all") != "1"
	n, err := m.st.ClearNoteRevisions(keepManual)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": n})
}
