package notes

import (
	"errors"
	"net/http"
	"strings"
	"sync"

	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"github.com/go-chi/chi/v5"
)

// appendMu serialises read-modify-write appends so two quotes never overwrite each other.
var appendMu sync.Mutex

// maxAppend caps one appended block (a whole article converted to Markdown fits easily).
const maxAppend = 2 << 20

// Append 接收 r（*http.Request，普通笔记可空）、id 和 md（string，目标笔记与追加正文）。
// 返回追加后的笔记或会话、附件、存储错误。读改写持有 appendMu，避免丢失并发追加。
func (m *Module) Append(r *http.Request, id, md string) (*Note, error) {
	md = strings.TrimSpace(md)
	if md == "" {
		return nil, errors.New("没有要追加的内容")
	}
	if len(md) > maxAppend {
		return nil, errors.New("追加的内容太长")
	}
	// 收件箱事务在读取来源和创建每日页面之前已经持有同一把互斥锁，不能重入。
	if m.st.captureTx == nil {
		appendMu.Lock()
		defer appendMu.Unlock()
	}
	cur, err := m.st.GetNote(id)
	if err != nil {
		return nil, err
	}
	if cur.DeletedAt != nil {
		return nil, errors.New("笔记在回收站中，不能追加内容")
	}
	m.snapshotExternal(cur, "外部追加")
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
	// 只处理本次追加部分，既有旧附件必须在预览确认后统一迁移历史引用。
	if cur.Locked {
		md, err = m.protectIncoming(id, id, md, key)
		if err != nil {
			return nil, err
		}
	}
	content = strings.TrimRight(content, "\n")
	if content != "" {
		content += "\n\n"
	}
	content += md + "\n"
	p := NotePatch{Content: &content}
	if cur.Locked {
		p.Sealed, err = sealPage(key, id, content, cur.Title, cur.Icon, cur.HideMetadata)
		m.recordSealedAssets(p.Sealed, content)
		if err != nil {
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
		if cur.HideMetadata {
			n.Title, n.Icon, n.HideMetadata = cur.Title, cur.Icon, true
		}
	}
	m.changed(n.ID)
	return n, nil
}

// CreateFromMarkdownWithID creates a note with a deterministic ID (used by weekly review so two
// offline devices converge to the same note). If a note with id already exists and overwrite is
// true, it snapshots an external revision before updating.
func (m *Module) CreateFromMarkdownWithID(id, parentID, title, md string, overwrite bool, source string) (*Note, error) {
	return m.createFromMarkdown(id, parentID, title, "", md, overwrite, source)
}

// createFromMarkdown is CreateFromMarkdownWithID with the icon of a new note (an overwrite keeps the existing icon).
func (m *Module) createFromMarkdown(id, parentID, title, icon, md string, overwrite bool, source string) (*Note, error) {
	if m.IsEnabled != nil && !m.IsEnabled() {
		return nil, module.ErrModuleDisabled
	}
	if existing, err := m.st.GetNote(id); err == nil && existing != nil {
		if !overwrite {
			return existing, nil
		}
		if existing.Locked {
			return nil, errors.New("目标笔记已加密，不能覆盖")
		}
		if source == "" {
			source = "外部写入"
		}
		m.snapshotExternal(existing, source)
		body := strings.TrimSpace(md) + "\n"
		p := NotePatch{Title: &title, Content: &body}
		if existing.DeletedAt != nil {
			_, _ = m.st.RestoreTrashBatch(existing.TrashBatch)
		}
		n, err := m.st.UpdateNote(id, p)
		if err != nil {
			return nil, err
		}
		m.changed(n.ID)
		return n, nil
	}
	if parentID != "" {
		if anc, err := m.st.FindLockedAncestor(parentID); err != nil {
			return nil, err
		} else if anc != nil {
			return nil, errors.New("上级笔记已加密，不能直接在其下保存明文笔记")
		}
	}
	n, err := m.st.CreateNoteWithID(Note{ID: id, ParentID: parentID, Title: title, Icon: icon, Content: strings.TrimSpace(md) + "\n"})
	if err != nil {
		return nil, err
	}
	m.changed(n.ID)
	return n, nil
}

// CreateFromMarkdown creates a note (under parentID, may be empty).
func (m *Module) CreateFromMarkdown(parentID, title, md string) (*Note, error) {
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
	n, err := m.st.CreateNote(Note{ParentID: parentID, Title: title, Content: strings.TrimSpace(md) + "\n"})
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
