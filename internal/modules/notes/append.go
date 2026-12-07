package notes

import (
	"errors"
	"net/http"
	"strings"
	"sync"

	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// appendMu serialises read-modify-write appends so two quotes never overwrite each other.
var appendMu sync.Mutex

// maxAppend caps one appended block (a whole article converted to Markdown fits easily).
const maxAppend = 2 << 20

// Append adds Markdown to the end of a note (separated by a blank line). Locked notes need the
// caller's unlock session (r carries its header); r may be nil for unlocked notes.
func (m *Module) Append(r *http.Request, id, md string) (*store.Note, error) {
	md = strings.TrimSpace(md)
	if md == "" {
		return nil, errors.New("没有要追加的内容")
	}
	if len(md) > maxAppend {
		return nil, errors.New("追加的内容太长")
	}
	appendMu.Lock()
	defer appendMu.Unlock()
	cur, err := m.st.GetNote(id)
	if err != nil {
		return nil, err
	}
	content := cur.Content
	var key []byte
	if cur.Locked {
		if r == nil {
			return nil, errLocked
		}
		if content, key, err = m.noteContent(r, cur); err != nil {
			return nil, err
		}
	}
	content = strings.TrimRight(content, "\n")
	if content != "" {
		content += "\n\n"
	}
	content += md + "\n"
	p := store.NotePatch{Content: &content}
	if cur.Locked {
		if p.Sealed, err = seal(key, []byte(content), noteAAD(id)); err != nil {
			return nil, err
		}
		p.Content = nil
	}
	n, err := m.st.UpdateNote(id, p)
	if err != nil {
		return nil, err
	}
	if cur.Locked {
		n.Content, n.Unlocked = content, true
	}
	m.changed(n.ID)
	return n, nil
}

// CreateFromMarkdown creates a note (under parentID, may be empty).
func (m *Module) CreateFromMarkdown(parentID, title, md string) (*store.Note, error) {
	if m.IsEnabled != nil && !m.IsEnabled() {
		return nil, module.ErrModuleDisabled
	}
	if parentID != "" {
		if anc, err := m.st.FindLockedAncestor(parentID); err != nil {
			return nil, err
		} else if anc != nil {
			return nil, errors.New("上级笔记已加密，不能直接在其下保存明文笔记")
		}
	}
	n, err := m.st.CreateNote(store.Note{ParentID: parentID, Title: title, Content: strings.TrimSpace(md) + "\n"})
	if err != nil {
		return nil, err
	}
	m.changed(n.ID)
	return n, nil
}

func (m *Module) handleAppend(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Markdown string `json:"markdown"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.Append(r, chi.URLParam(r, "id"), in.Markdown)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, n)
}
