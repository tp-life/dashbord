package notes

import (
	"errors"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

// moveSeal holds what is needed to encrypt pages moved under a locked page.
type moveSeal struct {
	key   []byte
	lock  *NoteLock
	token string
	notes []*Note
}

// prepareMove 校验 id 到 parentID（均为 string）的移动权限、会话和附件，读取 r（*http.Request），失败时向 w 写错误。
// 返回移动所需的页面信息和通过标志。调用者持有 appendMu，保证预检与移动之间不会插入本机正文更新。
func (m *Module) prepareMove(w http.ResponseWriter, r *http.Request, id, parentID string) (*moveSeal, bool) {
	if parentID == "" {
		return nil, true
	}
	anc, err := m.st.FindLockedAncestor(parentID)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return nil, false
	}
	if anc == nil {
		return nil, true
	}
	ids, err := m.st.NoteSubtreeIDs(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return nil, false
	}
	ms := &moveSeal{}
	for _, nid := range ids {
		if sub, err := m.st.GetNote(nid); err == nil && !sub.Locked {
			ms.notes = append(ms.notes, sub)
		}
	}
	if len(ms.notes) == 0 {
		return nil, true
	}
	ms.token = r.Header.Get(parentUnlockHeader)
	if ms.token == "" {
		ms.token = r.Header.Get(unlockHeader)
	}
	if ms.key, ms.lock, err = m.ancestorUnlockKey(ms.token, anc.ID); err != nil {
		if errors.Is(err, errLocked) {
			httpx.WriteErr(w, http.StatusLocked, errors.New("目标上级笔记已加密，请先解锁目标笔记后再移动"))
			return nil, false
		}
		writeLockErr(w, err)
		return nil, false
	}
	// 目录写入先于加密，必须提前检查当前版本和历史引用。缺失的文件不能让明文子页落入已加锁目录。
	for _, sub := range ms.notes {
		revs, e := m.st.readAssetRevisions(sub.ID, nil)
		if e != nil {
			writeLockErr(w, e)
			return nil, false
		}
		for _, rev := range append(revs, NoteRevisionSyncRow{Content: sub.Content}) {
			for _, name := range localAssets(rev.Content) {
				if protectedAssetNameRe.MatchString(name) {
					writeLockErr(w, errors.New("移动前请移除无权读取的受保护附件链接"))
					return nil, false
				}
				b, e := m.readAsset(name)
				if e != nil || assetName(b, strings.TrimPrefix(filepath.Ext(name), ".")) != name {
					writeLockErr(w, errors.New("移动前请下载或修复缺失的附件"))
					return nil, false
				}
			}
		}
	}
	return ms, true
}

// finishMove 根据 ms（*moveSeal，已授权的移动目标）保护 n（*Note，已移动的笔记）及子页和历史。
// 返回附件、密钥或事务错误。调用方已持有正文锁，成功时使用改写引用后的正文刷新客户端。
func (m *Module) finishMove(ms *moveSeal, n *Note) error {
	if ms == nil {
		return nil
	}
	locks := make(map[string]NoteLock, len(ms.notes))
	plainsByID := make(map[string]string, len(ms.notes))
	for _, sub := range ms.notes {
		body := sub.Content
		if sub.ID == n.ID {
			body = n.Content
		}
		l, err := sealWithKey(sub.ID, ms.key, ms.lock.Salt, ms.lock.Iter, body)
		if err != nil {
			return err
		}
		locks[sub.ID] = l
		plainsByID[sub.ID] = body
	}
	keys := map[string][]byte{}
	for nid := range locks {
		keys[nid] = ms.key
	}
	if err := m.commitProtection(locks, plainsByID, nil, keys, metadataSealed(ms.lock.Sealed)); err != nil {
		return err
	}
	for nid := range locks {

		m.sealPlainDiagrams(nid, plainsByID[nid], ms.key, ms.lock.Salt, ms.lock.Iter)
		m.indexSealedNote(nid, ms.key)
		m.unlock.addNote(ms.token, nid, ms.key)
	}
	if _, self := locks[n.ID]; self {
		n.Locked, n.Unlocked, n.HideMetadata = true, true, metadataSealed(ms.lock.Sealed)
		n.Content = plainsByID[n.ID]
	}
	return nil
}

// handleMove: POST /notes/{id}/move {parent_id, before_id} — drag & drop in the page tree.
func (m *Module) handleMove(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		ParentID string `json:"parent_id"`
		BeforeID string `json:"before_id"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	// Sealing rewrites content: keep appends out.
	appendMu.Lock()
	defer appendMu.Unlock()
	cur, err := m.st.GetNote(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusNotFound, err)
		return
	}
	var toSeal *moveSeal
	if in.ParentID != cur.ParentID && cur.DeletedAt == nil {
		var ok bool
		if toSeal, ok = m.prepareMove(w, r, id, in.ParentID); !ok {
			return
		}
	}
	n, err := m.st.MoveNote(id, in.ParentID, in.BeforeID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.finishMove(toSeal, n); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	n.Content = ""
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, n)
}
