package notes

import (
	"errors"
	"net/http"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// moveSeal holds what is needed to encrypt pages moved under a locked page.
type moveSeal struct {
	key   []byte
	lock  *store.NoteLock
	token string
	notes []*store.Note
}

// prepareMove checks a move of id (with its sub-pages) under parentID. Moving an unlocked note, or a
// subtree containing unlocked descendants, under a locked ancestor requires unlocking that ancestor so
// the moved pages can be sealed too. It answers the request itself and returns false when refused.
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
	return ms, true
}

// finishMove seals the moved pages. n is the moved note as stored; its lock state is updated.
func (m *Module) finishMove(ms *moveSeal, n *store.Note) error {
	if ms == nil {
		return nil
	}
	locks := make(map[string]store.NoteLock, len(ms.notes))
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
	if err := m.st.SetNoteLocks(locks); err != nil {
		return err
	}
	for nid := range locks {
		m.sealPlainRevisions(nid, ms.key)
		m.sealPlainDiagrams(nid, plainsByID[nid], ms.key, ms.lock.Salt, ms.lock.Iter)
		m.indexSealedNote(nid, ms.key)
		m.unlock.addNote(ms.token, nid, ms.key)
	}
	if _, self := locks[n.ID]; self {
		n.Locked, n.Unlocked = true, true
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
