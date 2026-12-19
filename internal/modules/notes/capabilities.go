package notes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

// RegisterCapabilities publishes notes' full-fidelity versioned capabilities
// (`notes.create.v1`, `notes.append.v1`, `notes.append_daily.v1`, `notes.search.v1`)
// and extension slots (`notes.toolbar.actions`, `notes.editor.slash`) onto Broker.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot("notes", module.SlotSpec{
		ID:          "notes.toolbar.actions",
		Title:       "笔记编辑器工具栏操作",
		Kind:        "action",
		Description: "在当前打开笔记的顶部操作栏注入跨模块或自定义插件动作",
	})
	b.RegisterSlot("notes", module.SlotSpec{
		ID:          "notes.editor.slash",
		Title:       "笔记斜杠命令菜单",
		Kind:        "slash-command",
		Description: "在 Markdown 编辑器输入 / 时注入动态引用块或结构化模板",
	})

	_ = b.ProvideWithLocal(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.create.v1",
			Title:           "从 Markdown 或 HTML 新建笔记",
			Description:     "将文章、摘录或外部摘要保存为新笔记（支持服务端 HTML 转 Markdown、父目录加密校验与多端幂等 ID）",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "新建笔记（无法读取既有加密笔记）",
		},
		func(ctx context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteCreateRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return m.createNoteCapability(ctx, b, req)
		},
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.NoteCreateRequest)
			if !ok {
				return nil, errors.New("invalid NoteCreateRequest")
			}
			return m.createNoteCapability(ctx, b, req)
		},
	)

	_ = b.ProvideWithLocal(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.append.v1",
			Title:           "向既有笔记追加段落",
			Description:     "向未加锁且上级目录未加密的目标笔记末尾安全追加 Markdown 或净化后的 HTML 段落（串行防并发覆盖，自动记录修订快照）",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "向未加锁笔记末尾追加内容（不返回既有正文）",
		},
		func(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteAppendRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return m.appendNoteCapability(ctx, b, caller, req)
		},
		func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.NoteAppendRequest)
			if !ok {
				return nil, errors.New("invalid NoteAppendRequest")
			}
			return m.appendNoteCapability(ctx, b, caller, req)
		},
	)

	_ = b.ProvideWithLocal(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.append_daily.v1",
			Title:           "向每日笔记追加闪记或摘录",
			Description:     "按闪记模板将摘抄（Markdown 或 HTML）、来源链接、时间戳与个人批注追加至指定日期的每日笔记，多端离线自动合并至同一篇笔记",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "向每日笔记追加闪记或摘录（多端自动合并）",
		},
		func(ctx context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteDailyAppendRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return m.appendDailyCapability(ctx, b, req)
		},
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.NoteDailyAppendRequest)
			if !ok {
				return nil, errors.New("invalid NoteDailyAppendRequest")
			}
			return m.appendDailyCapability(ctx, b, req)
		},
	)

	_ = b.Provide(
		"notes",
		module.CapabilitySpec{
			ID:              "notes.search.v1",
			Title:           "按标题或标签检索笔记目录",
			Description:     "按关键词、父页面或标签检索活跃笔记元信息（自动过滤回收站，加锁笔记不暴露标签且绝不返回任何笔记正文）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按标题或标签搜索笔记列表（不含正文）",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.NoteSearchRequest
			if len(raw) > 0 {
				_ = json.Unmarshal(raw, &req)
			}
			q := strings.ToLower(strings.TrimSpace(req.Query))
			parentFilter := strings.TrimSpace(req.ParentID)
			tagFilter := strings.ToLower(strings.TrimSpace(req.Tag))
			list, err := m.st.ListNotes("")
			if err != nil {
				return nil, err
			}
			out := make([]broker.NoteSearchItem, 0, 20)
			for _, n := range list {
				if n.DeletedAt != nil {
					continue
				}
				if parentFilter != "" && n.ParentID != parentFilter {
					continue
				}
				if q != "" && !strings.Contains(strings.ToLower(n.Title), q) {
					continue
				}
				if tagFilter != "" {
					if n.Locked {
						continue
					}
					matchedTag := false
					for _, t := range n.Tags {
						if strings.ToLower(strings.TrimSpace(t)) == tagFilter {
							matchedTag = true
							break
						}
					}
					if !matchedTag {
						continue
					}
				}
				item := broker.NoteSearchItem{
					ID:        n.ID,
					Title:     n.Title,
					ParentID:  n.ParentID,
					Locked:    n.Locked,
					Pinned:    n.Pinned,
					UpdatedAt: n.UpdatedAt,
				}
				if !n.Locked && len(n.Tags) > 0 {
					item.Tags = n.Tags
				}
				out = append(out, item)
				if len(out) >= 50 {
					break
				}
			}
			return map[string]any{"notes": out}, nil
		},
	)
}

func convertHTMLViaBroker(ctx context.Context, b *broker.Broker, htmlFragment, sourceURL string) string {
	htmlFragment = strings.TrimSpace(htmlFragment)
	if htmlFragment == "" || b == nil {
		return ""
	}
	res, err := b.CallLocal(
		ctx,
		broker.Caller{ID: "notes", Kind: module.KindBuiltin, Internal: true},
		"rss.html_to_markdown.v1",
		broker.PageExtractRequest{URL: strings.TrimSpace(sourceURL), HTML: htmlFragment},
	)
	if err != nil {
		return ""
	}
	md, _ := res.(string)
	return strings.TrimSpace(md)
}

func (m *Module) createNoteCapability(ctx context.Context, b *broker.Broker, req broker.NoteCreateRequest) (*store.Note, error) {
	if req.ParentID != "" {
		if anc, err := m.st.FindLockedAncestor(req.ParentID); err == nil && anc != nil {
			return nil, errors.New("不能向已加锁目录写入笔记")
		}
	}
	md := req.Markdown
	if strings.TrimSpace(md) == "" && strings.TrimSpace(req.HTML) != "" {
		converted := convertHTMLViaBroker(ctx, b, req.HTML, req.SourceURL)
		if converted == "" {
			return nil, errors.New("无法转换 HTML 正文（请确认阅读模块已启用或直接传入 markdown）")
		}
		if u := strings.TrimSpace(req.SourceURL); u != "" && (strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://")) {
			label := strings.TrimSpace(req.Source)
			if label == "" {
				label = u
			}
			md = fmt.Sprintf("> 来源：[%s](%s)\n\n%s", label, u, converted)
		} else {
			md = converted
		}
	}
	return m.CreateFromMarkdownWithID(req.ID, req.ParentID, req.Title, md, req.Overwrite, req.Source)
}

func (m *Module) appendNoteCapability(ctx context.Context, b *broker.Broker, caller broker.Caller, req broker.NoteAppendRequest) (any, error) {
	noteID := strings.TrimSpace(req.NoteID)
	if noteID == "" {
		return nil, errors.New("缺少 note_id")
	}
	cur, err := m.st.GetNote(noteID)
	if err != nil {
		return nil, err
	}
	if cur.Locked {
		return nil, errors.New("目标笔记已加密锁定，不能通过能力总线直接追加")
	}
	if cur.ParentID != "" {
		if anc, err := m.st.FindLockedAncestor(cur.ParentID); err == nil && anc != nil {
			return nil, errors.New("上级笔记已加密锁定，不能通过能力总线直接追加")
		}
	}
	md := req.Markdown
	if strings.TrimSpace(md) == "" && strings.TrimSpace(req.HTML) != "" {
		md = convertHTMLViaBroker(ctx, b, req.HTML, req.SourceURL)
		if md == "" {
			return nil, errors.New("无法转换 HTML 片段（请确认阅读模块已启用或直接传入 markdown）")
		}
	}
	out, err := m.Append(nil, noteID, md)
	if err != nil {
		return nil, err
	}
	if caller.Internal {
		return out, nil
	}
	// Never return pre-existing note Content to external plugins/connectors holding append-only grants.
	return broker.NoteAppendResult{
		ID:        out.ID,
		Title:     out.Title,
		ParentID:  out.ParentID,
		Locked:    out.Locked,
		UpdatedAt: out.UpdatedAt,
	}, nil
}

func (m *Module) appendDailyCapability(ctx context.Context, b *broker.Broker, req broker.NoteDailyAppendRequest) (broker.NoteDailyAppendResult, error) {
	quote := req.Quote
	if strings.TrimSpace(quote) == "" && strings.TrimSpace(req.QuoteHTML) != "" {
		quote = convertHTMLViaBroker(ctx, b, req.QuoteHTML, req.URL)
	}
	f := FlashNote{
		Date:     req.Date,
		Time:     req.Time,
		Title:    req.Title,
		URL:      req.URL,
		Site:     req.Site,
		Quote:    quote,
		Note:     req.Note,
		Markdown: req.Markdown,
	}
	n, err := m.AppendFlashNote(nil, &f)
	if errors.Is(err, errLocked) {
		return broker.NoteDailyAppendResult{}, errors.New("目标日期的每日笔记已加密锁定，请在面板中解锁后再追加")
	}
	if err != nil {
		return broker.NoteDailyAppendResult{}, err
	}
	cfg, _ := m.st.GetNotesSettings()
	return broker.NoteDailyAppendResult{
		Date:        f.Date,
		Exists:      true,
		NoteID:      n.ID,
		Title:       n.Title,
		FolderTitle: cfg.DailyFolderTitleOr(),
	}, nil
}
