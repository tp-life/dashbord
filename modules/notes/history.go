package notes

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const maintenanceInterval = 6 * time.Hour

// Start 无参启动维护和原件传输，无返回值。单实例幂等，传输错误不阻塞正文写入，停止时主动取消。
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.stopMu.Unlock()
	if err := m.st.retryDelivery(); err != nil {
		log.Printf("[notes] 补投同步变更失败: %v", err)
	}
	go func() {
		defer close(done)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// 停止信号必须可中断等待中的网络请求，避免宿主关停时等待完整的超时周期。
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
		blobs := time.NewTicker(time.Minute)
		defer blobs.Stop()
		first := time.NewTimer(30 * time.Second)
		defer first.Stop()
		// 使用现有维护协程预热，Start 不等待建索引。Stop 取消上述共享上下文后再等待 done，
		// 保证索引事务已提交或回滚，关闭数据库后不会残留访问它的协程。
		if err := m.st.warmSearchIndex(ctx); err != nil && ctx.Err() == nil {
			log.Printf("[notes] 检索预热失败，后续查询将重试: %v", err)
		}
		select {
		case <-stop:
			return
		case <-first.C:
		}
		m.runMaintenance()
		m.reconcileBlobs(ctx)
		t := time.NewTicker(maintenanceInterval)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-blobs.C:
				if err := m.st.retryDelivery(); err != nil {
					log.Printf("[notes] 补投同步变更失败: %v", err)
				}
				m.reconcileBlobs(ctx)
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
		if plain, derr := openRevisionPage(noteKey, sealed, id, rev); derr == nil {
			rev.Content = string(plain)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, rev)
}

// handleCreateRevision 从 r（*http.Request）解析当前页及修订，向 w（http.ResponseWriter）返回结果。
// 无返回值，读写失败立即响应。与密码迁移串行，避免快照落入已失效的密钥范围。
func (m *Module) handleCreateRevision(w http.ResponseWriter, r *http.Request) {
	appendMu.Lock()
	defer appendMu.Unlock()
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

// handleRestoreRevision 从 r（*http.Request）解析当前页及修订，向 w（http.ResponseWriter）返回结果。
// 无返回值，读写失败立即响应。与密码迁移串行，避免快照落入已失效的密钥范围。
func (m *Module) handleRestoreRevision(w http.ResponseWriter, r *http.Request) {
	// 老客户端只发空请求体，保持完整恢复兼容。逐段预览属于用户组装的正文编辑，必须指定所见基线。
	var request struct {
		BaseUpdatedAt *time.Time `json:"base_updated_at"`
		Content       *string    `json:"content"`
	}
	if r.ContentLength != 0 {
		if err := decode(w, r, &request); err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, err)
			return
		}
	}
	if request.Content != nil && request.BaseUpdatedAt == nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("逐段恢复需要当前版本"))
		return
	}
	appendMu.Lock()
	defer appendMu.Unlock()
	id := chi.URLParam(r, "id")
	rid := chi.URLParam(r, "rid")
	cur, err := m.st.GetNote(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	if request.BaseUpdatedAt != nil && !sameVersion(cur.UpdatedAt, *request.BaseUpdatedAt) {
		httpx.WriteErr(w, http.StatusConflict, errors.New("笔记已更新，请在最新版本上重新核对恢复范围"))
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

	// 恢复前核验原修订的解锁权限。旧密码下的密文或已解除保护的页面，不允许通过局部恢复绕过鉴权。
	decryptedPlain := rev.Content
	if len(sealed) > 0 {
		if !cur.Locked {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("该历史版本为加密版本，当前笔记未加密"))
			return
		}
		plain, err := openRevisionPage(curKey, sealed, id, rev)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("该历史版本由旧密码加密且无法用当前密码解密，为防止损坏笔记已拒绝恢复"))
			return
		}
		decryptedPlain = string(plain)
	}
	p := NotePatch{}
	if request.Content != nil {
		// 逐段恢复只改变正文，不能用旧标题或旧图标替换现有元数据。
		decryptedPlain = *request.Content
		rev.Title, rev.Icon = cur.Title, cur.Icon
	} else {
		p.Title, p.Icon = &rev.Title, &rev.Icon
	}
	if cur.Locked {
		decryptedPlain, err = m.protectIncoming(id, id, decryptedPlain, curKey)
		if err != nil {
			writeLockErr(w, err)
			return
		}
		if cur.HideMetadata {
			p.Title, p.Icon = nil, nil
		}
		p.Sealed, err = sealPage(curKey, id, decryptedPlain, rev.Title, rev.Icon, cur.HideMetadata)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	} else {
		p.Content = &decryptedPlain
	}

	// appendMu 已覆盖版本检查、快照和更新。快照先持久化，失败时拒绝写入，更新失败也只会多一份可恢复版本。
	content, previous := cur.Content, []byte(nil)
	if cur.Locked {
		lock, err := m.st.GetNoteLock(id)
		if err != nil || lock == nil || len(lock.Sealed) == 0 {
			httpx.WriteErr(w, http.StatusInternalServerError, errors.New("无法备份原密文，未执行恢复"))
			return
		}
		content, previous = "", lock.Sealed
	}
	if _, _, err := m.st.SaveNoteRevision(id, cur.Title, cur.Icon, content, previous, "restore", "恢复版本前自动备份"); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}

	updated, err := m.st.UpdateNote(id, p)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if cur.Locked {
		if cur.HideMetadata {
			updated.Title, updated.Icon, updated.HideMetadata = rev.Title, rev.Icon, true
		}
		updated.Content, updated.Unlocked = decryptedPlain, true
		m.recordSealedAssets(p.Sealed, decryptedPlain)
	} else {
		m.st.notifyContentChanged(id, updated.Content, false)
	}
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, updated)
}

// handleRestoreRevisionAsNew 读取 r（*http.Request）的历史版本和会话，向 w（http.ResponseWriter）返回独立的新页。
// 无返回值，鉴权、附件重绑定或存储失败时拒绝创建页面，不覆盖原笔记。
func (m *Module) handleRestoreRevisionAsNew(w http.ResponseWriter, r *http.Request) {
	appendMu.Lock()
	defer appendMu.Unlock()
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
		p, derr := openRevisionPage(curKey, sealed, id, rev)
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
		newID := uuid.NewString()
		// 新页面不能借原页面的会话直接读取旧附件。先生成绑定新页面的副本，再原子插入已加锁页面。
		plain, err = m.protectIncoming(id, newID, plain, curKey)
		if err != nil {
			writeLockErr(w, err)
			return
		}
		clone := Note{ID: newID, ParentID: cur.ParentID, Title: newTitle, Icon: rev.Icon, AIExclude: cur.AIExclude}
		newLock, err := sealInheritedPage(&clone, plain, l, curKey)
		if err != nil {
			writeLockErr(w, err)
			return
		}
		created, err := m.st.CreateLockedNote(clone, newLock)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		m.recordSealedAssets(newLock.Sealed, plain)
		m.unlock.addNote(r.Header.Get(unlockHeader), created.ID, curKey)
		created.Locked, created.Unlocked, created.Content = true, true, plain
		if clone.HideMetadata {
			created.Title, created.Icon, created.HideMetadata = clone.Title, clone.Icon, true
		}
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
