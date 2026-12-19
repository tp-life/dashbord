package notes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes notes' versioned capabilities (`notes.create.v1`, `notes.append.v1`,
// `notes.search.v1`) and extension slots (`notes.toolbar.actions`, `notes.editor.slash`) onto Broker,
// and contributes note-saving actions into RSS & Collect slots.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot("notes", module.SlotSpec{
		ID:          "notes.toolbar.actions",
		Title:       "笔记编辑器工具栏操作",
		Kind:        "action",
		Description: "在当前打开笔记的顶部操作栏注入跨模块动作（如推送收藏、发布同步、插件扩展）",
	})
	b.RegisterSlot("notes", module.SlotSpec{
		ID:          "notes.editor.slash",
		Title:       "笔记斜杠命令菜单",
		Kind:        "slash-command",
		Description: "在 Markdown 编辑器输入 / 时注入动态引用块或结构化模板",
	})

	b.ContributeSlot("notes", module.SlotContribution{
		Target: "rss.article.actions",
		ID:     "quick-excerpt-drawer",
		Label:  "速记摘录抽屉",
		Icon:   "notebook-pen",
		Kind:   "action",
	})
	b.ContributeSlot("notes", module.SlotContribution{
		Target: "collect.item.actions",
		ID:     "collect-to-note",
		Label:  "整理为笔记",
		Icon:   "notebook-pen",
		Kind:   "action",
	})

	_ = b.ProvideWithLocal(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.create.v1",
			Title:           "从 Markdown 新建笔记",
			Description:     "将文章、摘录或外部摘要保存为新笔记（支持可选父目录与幂等来源键）",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "新建 Markdown 笔记（无法读取既有加密笔记）",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteCreateRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if req.ParentID != "" {
				if anc, err := m.st.FindLockedAncestor(req.ParentID); err == nil && anc != nil {
					return nil, errors.New("不能向已加锁目录写入笔记")
				}
			}
			return m.CreateFromMarkdownWithID(req.ID, req.ParentID, req.Title, req.Markdown, req.Overwrite, req.Source)
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.NoteCreateRequest)
			if !ok {
				return nil, errors.New("invalid NoteCreateRequest")
			}
			return m.CreateFromMarkdownWithID(req.ID, req.ParentID, req.Title, req.Markdown, req.Overwrite, req.Source)
		},
	)

	_ = b.Provide(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.append.v1",
			Title:           "向既有笔记追加段落",
			Description:     "向未加锁的目标笔记末尾安全追加 Markdown 段落（串行防并发覆盖）",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "向未加锁笔记末尾追加内容",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteAppendRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			if strings.TrimSpace(req.NoteID) == "" {
				return nil, errors.New("缺少 note_id")
			}
			return m.Append(nil, req.NoteID, req.Markdown)
		},
	)

	_ = b.Provide(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.search.v1",
			Title:           "按标题检索笔记目录",
			Description:     "按关键词检索笔记元信息（仅返回 ID、标题与加锁标记，绝不返回加密正文）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按标题搜索笔记列表（不含正文）",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteSearchRequest
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &req)
			}
			q := strings.ToLower(strings.TrimSpace(req.Query))
			list, err := m.st.ListNotes("")
			if err != nil {
				return nil, err
			}
			out := make([]broker.NoteSearchItem, 0, 20)
			for _, n := range list {
				if q != "" && !strings.Contains(strings.ToLower(n.Title), q) {
					continue
				}
				out = append(out, broker.NoteSearchItem{
					ID:       n.ID,
					Title:    n.Title,
					ParentID: n.ParentID,
					Locked:   n.Locked,
				})
				if len(out) >= 50 {
					break
				}
			}
			return map[string]any{"notes": out}, nil
		},
	)
}
