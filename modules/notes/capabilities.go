package notes

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
)

// Capability payloads are defined by the notes contract package (dashbord/modules/notes/contract).
type (
	NoteCreateRequest      = contract.CreateReq
	NoteAppendRequest      = contract.AppendReq
	NoteAppendResult       = contract.AppendRes
	NoteDailyAppendRequest = contract.DailyAppendReq
	NoteDailyAppendResult  = contract.DailyAppendRes
	NoteSearchRequest      = contract.SearchReq
	NoteSearchItem         = contract.SearchItem
	NoteListItem           = contract.ListItem
	NoteMarkdownResponse   = contract.MarkdownRes
)

// contractNote is n in the contract's note shape (the same JSON as Note).
func contractNote(n *Note) contract.Note {
	if n == nil {
		return contract.Note{}
	}
	return contract.Note{
		ID: n.ID, ParentID: n.ParentID, Title: n.Title, Icon: n.Icon, Content: n.Content,
		Pinned: n.Pinned, SortOrder: n.SortOrder, AIExclude: n.AIExclude, Tags: n.Tags,
		Locked: n.Locked, Unlocked: n.Unlocked, Excerpt: n.Excerpt, DeletedAt: n.DeletedAt,
		TrashBatch: n.TrashBatch, TrashDevice: n.TrashDevice, RevisionCount: n.RevisionCount,
		CreatedAt: n.CreatedAt, UpdatedAt: n.UpdatedAt,
	}
}

// RegisterCapabilities publishes notes' versioned capabilities (contract.CreateV1, AppendV1,
// AppendDailyV1, SearchV1, ListV1, GetMarkdownV1) and the frontend slots notes owns onto b.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	for _, sl := range notesSlots {
		b.RegisterSlot(contract.ModuleID, sl)
	}

	_ = contract.CreateV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "从 Markdown 或 HTML 新建笔记",
		Description:     "将文章、摘录或外部摘要保存为新笔记（支持服务端 HTML 转 Markdown、父目录加密校验与多端幂等 ID）",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "新建笔记（无法读取既有加密笔记）",
	}, func(ctx context.Context, _ broker.Caller, req contract.CreateReq) (contract.Note, error) {
		n, err := m.createNoteCapability(ctx, b, req)
		if err != nil {
			return contract.Note{}, err
		}
		return contractNote(n), nil
	})

	_ = contract.AppendV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "向既有笔记追加段落",
		Description:     "向未加锁且上级目录未加密的目标笔记末尾安全追加 Markdown 或净化后的 HTML 段落（串行防并发覆盖，自动记录修订快照）",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "向未加锁笔记末尾追加内容（不返回既有正文）",
	}, func(ctx context.Context, _ broker.Caller, req contract.AppendReq) (contract.AppendRes, error) {
		return m.appendNoteCapability(ctx, b, req)
	})

	_ = contract.AppendDailyV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "向每日笔记追加闪记或摘录",
		Description:     "按闪记模板将摘抄（Markdown 或 HTML）、来源链接、时间戳与个人批注追加至指定日期的每日笔记，多端离线自动合并至同一篇笔记",
		Effect:          "write",
		Visibility:      "public",
		PermissionLabel: "向每日笔记追加闪记或摘录（多端自动合并）",
	}, func(ctx context.Context, _ broker.Caller, req contract.DailyAppendReq) (contract.DailyAppendRes, error) {
		return m.appendDailyCapability(ctx, b, req)
	})

	_ = contract.SearchV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "按标题或标签检索笔记目录",
		Description:     "按关键词、父页面或标签检索活跃笔记元信息（自动过滤回收站，加锁笔记不暴露标签且绝不返回任何笔记正文）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按标题或标签搜索笔记列表（不含正文）",
	}, func(_ context.Context, _ broker.Caller, req contract.SearchReq) (contract.SearchRes, error) {
		return m.searchCapability(req)
	})

	_ = contract.ListV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "列出活跃笔记元信息（内部）",
		Description: "供编译期同进程模块（如日程 AI 记忆、项目文档树）枚举活跃笔记元数据（含 ai_exclude 继承与加锁状态）；include_content 时附带未加锁且未排除 AI 的正文",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.ListReq) (contract.ListRes, error) {
		return m.listCapability(req)
	})

	_ = contract.GetMarkdownV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "获取单篇未加锁笔记正文（内部）",
		Description: "供编译期同进程模块读取未加锁且未开启 AI 排除的笔记正文",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.GetMarkdownReq) (contract.MarkdownRes, error) {
		return m.getMarkdownCapability(req)
	})

	_ = contract.MetaV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "按 ID 读取笔记元信息（内部）",
		Description: "供编译期同进程模块（收藏、预警、行情）解析弱引用的笔记标题、是否存在与关联笔记列表；不含正文",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.MetaReq) (contract.MetaRes, error) {
		list, err := m.st.NotesMeta(req.IDs, req.IncludeTrashed)
		if err != nil {
			return contract.MetaRes{}, err
		}
		out := contract.MetaRes{Notes: make([]contract.Note, 0, len(list))}
		for i := range list {
			out.Notes = append(out.Notes, contractNote(&list[i]))
		}
		return out, nil
	})

	_ = contract.ScanContentV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "扫描含指定标记的笔记正文（内部）",
		Description: "供编译期同进程模块（如收藏）重建自己在笔记中的引用索引：返回正文包含标记的未加锁笔记",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.ScanContentReq) (contract.ScanContentRes, error) {
		list, err := m.st.ScanNoteContent(req.Contains, req.IncludeTrashed)
		if err != nil {
			return contract.ScanContentRes{}, err
		}
		out := contract.ScanContentRes{Notes: make([]contract.NoteBody, 0, len(list))}
		for _, n := range list {
			out.Notes = append(out.Notes, contract.NoteBody{ID: n.ID, Content: n.Content})
		}
		return out, nil
	})

	_ = contract.DecryptLockV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:       "用密码解密加锁笔记正文（内部）",
		Description: "供编译期同进程模块（如日程 AI 记忆）用用户保存的通用解锁密码读取加锁笔记正文；密码错误时返回错误",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.DecryptLockReq) (contract.DecryptLockRes, error) {
		return m.decryptLockCapability(req)
	})
}

// notesSlots are the frontend extension slots notes owns (contributed to by other modules' web
// setup; listed here so the capability topology shows them).
var notesSlots = []module.SlotSpec{
	{ID: contract.SlotToolbarActions, Title: "笔记编辑器工具栏操作", Kind: "action", Description: "在当前打开笔记的顶部操作栏注入跨模块或自定义插件动作"},
	{ID: contract.SlotEditorSlash, Title: "笔记斜杠命令菜单", Kind: "slash-command", Description: "在 Markdown 编辑器输入 / 时注入动态引用块或结构化模板"},
	{ID: contract.SlotContentBlock, Title: "笔记内嵌区块", Kind: "block", Description: "其他模块在笔记正文中渲染的引用块（文章、收藏、行情、预警等），模块关闭时原样保留"},
	{ID: contract.SlotEditorSelection, Title: "笔记选区动作", Kind: "selection-action", Description: "选中正文后浮出的跨模块动作"},
}

func (m *Module) searchCapability(req contract.SearchReq) (contract.SearchRes, error) {
	q := strings.ToLower(strings.TrimSpace(req.Query))
	parentFilter := strings.TrimSpace(req.ParentID)
	tagFilter := strings.ToLower(strings.TrimSpace(req.Tag))
	list, err := m.st.ListNotes("")
	if err != nil {
		return contract.SearchRes{}, err
	}
	out := make([]contract.SearchItem, 0, 20)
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
		item := contract.SearchItem{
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
	return contract.SearchRes{Notes: out}, nil
}

func (m *Module) listCapability(req contract.ListReq) (contract.ListRes, error) {
	list, err := m.st.ListNotes("")
	if err != nil {
		return contract.ListRes{}, err
	}
	excluded, _ := m.st.ListAIExcludedNoteIDs()
	var bodies map[string]string
	if req.IncludeContent {
		full, err := m.st.ListNotesForExport()
		if err != nil {
			return contract.ListRes{}, err
		}
		bodies = make(map[string]string, len(full))
		for _, n := range full {
			bodies[n.ID] = n.Content
		}
	}
	out := make([]contract.ListItem, 0, len(list))
	for _, n := range list {
		if n.DeletedAt != nil {
			continue
		}
		it := contract.ListItem{
			ID:        n.ID,
			Title:     n.Title,
			ParentID:  n.ParentID,
			Locked:    n.Locked,
			AIExclude: n.AIExclude || excluded[n.ID],
			UpdatedAt: n.UpdatedAt,
			Icon:      n.Icon,
			Pinned:    n.Pinned,
			SortOrder: n.SortOrder,
			Excerpt:   n.Excerpt,
		}
		if req.IncludeContent && !it.Locked && !it.AIExclude {
			it.Content = bodies[n.ID]
		}
		out = append(out, it)
	}
	return contract.ListRes{Notes: out}, nil
}

func (m *Module) decryptLockCapability(req contract.DecryptLockReq) (contract.DecryptLockRes, error) {
	id := strings.TrimSpace(req.ID)
	l, err := m.st.GetNoteLock(id)
	if err != nil {
		return contract.DecryptLockRes{}, err
	}
	if l == nil {
		return contract.DecryptLockRes{}, errors.New("笔记未加密")
	}
	plain, err := DecryptNoteLock(id, l, req.Password)
	if err != nil {
		return contract.DecryptLockRes{}, err
	}
	return contract.DecryptLockRes{ID: id, Content: plain}, nil
}

func (m *Module) getMarkdownCapability(req contract.GetMarkdownReq) (contract.MarkdownRes, error) {
	n, err := m.st.GetNote(strings.TrimSpace(req.ID))
	if err != nil {
		return contract.MarkdownRes{}, err
	}
	excluded, _ := m.st.ListAIExcludedNoteIDs()
	isExcl := n.AIExclude || excluded[n.ID]
	content := n.Content
	if n.Locked || isExcl {
		content = ""
	}
	return contract.MarkdownRes{
		ID:        n.ID,
		Title:     n.Title,
		Content:   content,
		Locked:    n.Locked,
		AIExclude: isExcl,
		UpdatedAt: n.UpdatedAt,
	}, nil
}

func convertHTMLViaBroker(ctx context.Context, b *broker.Broker, htmlFragment, sourceURL string) string {
	htmlFragment = strings.TrimSpace(htmlFragment)
	if htmlFragment == "" || b == nil {
		return ""
	}
	res, err := rsscontract.HTMLToMarkdownV1.Invoke(ctx, b, contract.ModuleID, rsscontract.PageReq{
		URL:  strings.TrimSpace(sourceURL),
		HTML: htmlFragment,
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(res.Markdown)
}

func (m *Module) createNoteCapability(ctx context.Context, b *broker.Broker, req NoteCreateRequest) (*Note, error) {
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
	return m.createFromMarkdown(req.ID, req.ParentID, req.Title, strings.TrimSpace(req.Icon), md, req.Overwrite, req.Source)
}

func (m *Module) appendNoteCapability(ctx context.Context, b *broker.Broker, req NoteAppendRequest) (NoteAppendResult, error) {
	noteID := strings.TrimSpace(req.NoteID)
	if noteID == "" {
		return NoteAppendResult{}, errors.New("缺少 note_id")
	}
	cur, err := m.st.GetNote(noteID)
	if err != nil {
		return NoteAppendResult{}, err
	}
	if cur.Locked {
		return NoteAppendResult{}, errors.New("目标笔记已加密锁定，不能通过能力总线直接追加")
	}
	if cur.ParentID != "" {
		if anc, err := m.st.FindLockedAncestor(cur.ParentID); err == nil && anc != nil {
			return NoteAppendResult{}, errors.New("上级笔记已加密锁定，不能通过能力总线直接追加")
		}
	}
	md := req.Markdown
	if strings.TrimSpace(md) == "" && strings.TrimSpace(req.HTML) != "" {
		md = convertHTMLViaBroker(ctx, b, req.HTML, req.SourceURL)
		if md == "" {
			return NoteAppendResult{}, errors.New("无法转换 HTML 片段（请确认阅读模块已启用或直接传入 markdown）")
		}
	}
	out, err := m.Append(nil, noteID, md)
	if err != nil {
		return NoteAppendResult{}, err
	}
	// Never return the note's existing content: callers may hold an append-only grant.
	return NoteAppendResult{
		ID:        out.ID,
		Title:     out.Title,
		ParentID:  out.ParentID,
		Locked:    out.Locked,
		UpdatedAt: out.UpdatedAt,
	}, nil
}

func (m *Module) appendDailyCapability(ctx context.Context, b *broker.Broker, req NoteDailyAppendRequest) (NoteDailyAppendResult, error) {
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
		return NoteDailyAppendResult{}, errors.New("目标日期的每日笔记已加密锁定，请在面板中解锁后再追加")
	}
	if err != nil {
		return NoteDailyAppendResult{}, err
	}
	cfg, _ := m.st.GetNotesSettings()
	return NoteDailyAppendResult{
		Date:        f.Date,
		Exists:      true,
		NoteID:      n.ID,
		Title:       n.Title,
		FolderTitle: cfg.DailyFolderTitleOr(),
	}, nil
}
