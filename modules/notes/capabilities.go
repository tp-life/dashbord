// 笔记对外能力由所有者核对目标和用途。外部格式转换先于本地事务执行，避免占用连接等待能力回调。
package notes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/notes/contract"
)

// 本模块用本地协议类型解码外部消息。调用方只需遵循版本化消息格式。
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

// contractNote 接收 n（笔记指针），返回对外消息，无外部错误。空指针只产生零值，核对标记由创建入口单独设置。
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

// RegisterCapabilities 向 b（*broker.Broker，宿主能力总线）登记笔记能力与插槽，无返回值。
// 总线缺席时跳过，提供者缺席由消费方按协议降级。原生目录能力不注册 HTTP 处理器。
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	_ = broker.Cap[tutorQuery, tutorText](tutorExcerptID).Provide(b, m.ID(), m.Manifest().MustCapability(tutorExcerptID), m.tutorExcerpt)
	b.DeclareConsumer(m.ID(), decisionTasksV1)
	m.lookupDecision = taskLookup(b)
	// 周报能力只能在当前进程调用。权限和版本由笔记仓储在实际读取及写入时再次核实。
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(reviewReadV1), nil, m.readReview)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(reviewWriteV1), nil, m.writeReview)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(knowledgeSelectionV1), nil, m.readKnowledgeSelection)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(knowledgeQueryV2), nil, m.queryKnowledge)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(knowledgeCreateV1), nil, m.createKnowledge)
	_ = b.ProvideWithLocal(m.ID(), man.MustCapability(subtreeV1), nil, m.readSubtree)
	for _, sl := range notesSlots {
		b.RegisterSlot(contract.ModuleID, sl)
	}

	// 创建处理器接收 ctx（调用上下文）、宿主已鉴权的调用者和 req（创建请求）。只有提交成功才返回核对结果。
	_ = contract.CreateV1.Provide(b, contract.ModuleID, man.MustCapability(contract.CreateV1.ID),
		func(ctx context.Context, _ broker.Caller, req contract.CreateReq) (contract.Note, error) {
			n, err := m.createNoteCapability(ctx, b, req)
			if err != nil {
				return contract.Note{}, err
			}
			result := contractNote(n)
			result.VerifiedCreate = req.VerifyCreate
			return result, nil
		})

	// 追加处理器复用相同调用上下文，只返回不含原文的结果或条件冲突、存储错误。
	_ = contract.AppendV1.Provide(b, contract.ModuleID, man.MustCapability(contract.AppendV1.ID),
		func(ctx context.Context, _ broker.Caller, req contract.AppendReq) (contract.AppendRes, error) {
			return m.appendNoteCapability(ctx, b, req)
		})

	_ = contract.AppendDailyV1.Provide(b, contract.ModuleID, man.MustCapability(contract.AppendDailyV1.ID),
		func(ctx context.Context, _ broker.Caller, req contract.DailyAppendReq) (contract.DailyAppendRes, error) {
			return m.appendDailyCapability(ctx, b, req)
		})

	// 聚合器使用专门的授权协议，避免扩大原有公开元数据能力的读取范围。
	// 请求和返回均由本模块定义，调用者通过 JSON 适配，不导入业务类型。
	query := broker.Cap[NoteQueryReq, NoteQueryRes]("notes.query.v1")
	_ = query.Provide(b, contract.ModuleID, man.MustCapability(query.ID),
		func(ctx context.Context, caller broker.Caller, req NoteQueryReq) (NoteQueryRes, error) {
			if caller.ID != "search" || !caller.Internal {
				return NoteQueryRes{}, errors.New("仅工作台检索可调用全文能力")
			}
			req.IncludeTrash = false
			return m.st.QueryNotes(ctx, req)
		})
	_ = contract.SearchV1.Provide(b, contract.ModuleID, man.MustCapability(contract.SearchV1.ID),
		// ctx 控制查询取消，调用身份由总线授权。req（contract.SearchReq）指定用途，返回目录或查询错误。
		func(ctx context.Context, _ broker.Caller, req contract.SearchReq) (contract.SearchRes, error) {
			if req.LinkableOnly {
				return m.st.linkableNotes(ctx, req)
			}
			return m.searchCapability(req)
		})

	_ = contract.ListV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ListV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.ListReq) (contract.ListRes, error) {
			return m.listCapability(req)
		})

	_ = contract.GetMarkdownV1.Provide(b, contract.ModuleID, man.MustCapability(contract.GetMarkdownV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.GetMarkdownReq) (contract.MarkdownRes, error) {
			return m.getMarkdownCapability(req)
		})

	_ = contract.MetaV1.Provide(b, contract.ModuleID, man.MustCapability(contract.MetaV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.MetaReq) (contract.MetaRes, error) {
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

	_ = contract.ScanContentV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ScanContentV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.ScanContentReq) (contract.ScanContentRes, error) {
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

	_ = contract.DecryptLockV1.Provide(b, contract.ModuleID, man.MustCapability(contract.DecryptLockV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.DecryptLockReq) (contract.DecryptLockRes, error) {
			return m.decryptLockCapability(req)
		})

	listDigests := broker.Cap[NoteDigestsListReq, NoteDigestsListRes]("notes.list_digests.v1")
	_ = listDigests.Provide(b, contract.ModuleID, man.MustCapability(listDigests.ID),
		func(_ context.Context, _ broker.Caller, req NoteDigestsListReq) (NoteDigestsListRes, error) {
			return m.listDigestsCapability(req)
		})

	upsertDigest := broker.Cap[NoteDigestUpsertReq, NoteDigestUpsertRes]("notes.upsert_digest.v1")
	_ = upsertDigest.Provide(b, contract.ModuleID, man.MustCapability(upsertDigest.ID),
		func(_ context.Context, _ broker.Caller, req NoteDigestUpsertReq) (NoteDigestUpsertRes, error) {
			return m.upsertDigestCapability(req)
		})

	deleteDigests := broker.Cap[NoteDigestsDeleteReq, NoteDigestsDeleteRes]("notes.delete_digests.v1")
	_ = deleteDigests.Provide(b, contract.ModuleID, man.MustCapability(deleteDigests.ID),
		func(_ context.Context, _ broker.Caller, req NoteDigestsDeleteReq) (NoteDigestsDeleteRes, error) {
			return m.deleteDigestsCapability(req)
		})
}

type NoteDigestsListReq struct {
	Limit         int  `json:"limit,omitempty"`
	IncludeLocked bool `json:"include_locked,omitempty"`
}

type NoteDigestsListRes struct {
	Digests []NoteDigestRecord `json:"digests"`
}

type NoteDigestUpsertReq struct {
	Digest NoteDigestRecord `json:"digest"`
}

type NoteDigestUpsertRes struct {
	OK bool `json:"ok"`
}

type NoteDigestsDeleteReq struct {
	NoteIDs []string `json:"note_ids"`
}

type NoteDigestsDeleteRes struct {
	Deleted int `json:"deleted"`
}

func (m *Module) listDigestsCapability(req NoteDigestsListReq) (NoteDigestsListRes, error) {
	all, err := m.st.ListNoteDigests(0)
	if err != nil {
		return NoteDigestsListRes{}, err
	}
	protMap, _ := m.st.EffectiveProtectionMap()
	out := make([]NoteDigestRecord, 0, len(all))
	for _, d := range all {
		if p, ok := protMap[d.NoteID]; ok {
			if p.Trashed || p.EffectiveAIExclude {
				continue
			}
			if !req.IncludeLocked && (d.SourceLocked || p.EffectiveLocked) {
				continue
			}
		} else if !req.IncludeLocked && d.SourceLocked {
			continue
		}
		out = append(out, d)
		if req.Limit > 0 && len(out) >= req.Limit {
			break
		}
	}
	return NoteDigestsListRes{Digests: out}, nil
}

func (m *Module) upsertDigestCapability(req NoteDigestUpsertReq) (NoteDigestUpsertRes, error) {
	if strings.TrimSpace(req.Digest.NoteID) == "" {
		return NoteDigestUpsertRes{}, errors.New("missing note_id")
	}
	if protMap, err := m.st.EffectiveProtectionMap(); err == nil {
		if p, ok := protMap[req.Digest.NoteID]; ok && (p.Trashed || p.EffectiveAIExclude) {
			return NoteDigestUpsertRes{OK: false}, nil
		}
	}
	if err := m.st.UpsertNoteDigest(req.Digest); err != nil {
		return NoteDigestUpsertRes{}, err
	}
	return NoteDigestUpsertRes{OK: true}, nil
}

func (m *Module) deleteDigestsCapability(req NoteDigestsDeleteReq) (NoteDigestsDeleteRes, error) {
	deleted, err := m.st.DeleteNoteDigests(req.NoteIDs)
	if err != nil {
		return NoteDigestsDeleteRes{}, err
	}
	if deleted > 0 {
		m.st.notifyDigestsChanged(req.NoteIDs, false)
	}
	return NoteDigestsDeleteRes{Deleted: deleted}, nil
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
	protMap, _ := m.st.EffectiveProtectionMap()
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
		prot := protMap[n.ID]
		effLocked := n.Locked || prot.EffectiveLocked
		effAIExcl := n.AIExclude || prot.EffectiveAIExclude
		excerpt := n.Excerpt
		if effLocked || effAIExcl {
			excerpt = ""
		}
		it := contract.ListItem{
			ID:        n.ID,
			Title:     n.Title,
			ParentID:  n.ParentID,
			Locked:    effLocked,
			AIExclude: effAIExcl,
			UpdatedAt: n.UpdatedAt,
			Icon:      n.Icon,
			Pinned:    n.Pinned,
			SortOrder: n.SortOrder,
			Excerpt:   excerpt,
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
	prot, _ := m.st.NoteProtection(n.ID)
	effLocked := n.Locked || prot.EffectiveLocked
	isExcl := n.AIExclude || prot.EffectiveAIExclude
	content := n.Content
	title := n.Title
	if effLocked || isExcl || prot.Trashed {
		content = ""
		title = ""
	}
	return contract.MarkdownRes{
		ID:        n.ID,
		Title:     title,
		Content:   content,
		Locked:    effLocked,
		AIExclude: isExcl,
		UpdatedAt: n.UpdatedAt,
	}, nil
}

func convertHTMLViaBroker(ctx context.Context, b *broker.Broker, htmlFragment, sourceURL string) string {
	htmlFragment = strings.TrimSpace(htmlFragment)
	if htmlFragment == "" || b == nil {
		return ""
	}
	res, err := extRSSHTMLToMarkdown.Invoke(ctx, b, contract.ModuleID, extRSSPageReq{
		URL:  strings.TrimSpace(sourceURL),
		HTML: htmlFragment,
	})
	if err != nil {
		return ""
	}
	return strings.TrimSpace(res.Markdown)
}

// createNoteCapability 接收 ctx（调用期限）、b（格式转换总线）和 req（新建或显式覆盖请求）。
// 返回已确认的笔记或转换、授权、冲突及持久化错误。转换期间目录权限可能变化，必须在实际写入时复核。
func (m *Module) createNoteCapability(ctx context.Context, b *broker.Broker, req NoteCreateRequest) (*Note, error) {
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
	return m.saveCapabilityMarkdown(ctx, req, md)
}

// appendNoteCapability 接收 ctx（调用期限）、b（可选格式转换总线）和 req（目标、正文及可选的预期版本）。
// 返回不含原文的追加回执，转换、权限、版本或写入失败返回错误，不自动重试。
func (m *Module) appendNoteCapability(ctx context.Context, b *broker.Broker, req NoteAppendRequest) (NoteAppendResult, error) {
	noteID := strings.TrimSpace(req.NoteID)
	if noteID == "" {
		return NoteAppendResult{}, errors.New("缺少 note_id")
	}
	md := req.Markdown
	if req.Conditional != nil {
		// 两种载荷互斥。不能把并发检查失败的版本当成无条件追加，更不能在转换失败后改用另一份正文。
		if req.Conditional.ExpectedUpdatedAt.IsZero() || req.Markdown != "" || req.HTML != "" {
			return NoteAppendResult{}, errors.New("条件追加需要有效版本和唯一正文")
		}
		md = req.Conditional.Markdown
	}
	if strings.TrimSpace(md) == "" && strings.TrimSpace(req.HTML) != "" {
		md = convertHTMLViaBroker(ctx, b, req.HTML, req.SourceURL)
		if md == "" {
			return NoteAppendResult{}, errors.New("无法转换 HTML 片段（请确认阅读模块已启用或直接传入 markdown）")
		}
	}
	// 追加和版本核对必须共用写事务。相同版本的两次请求至多成功一次，拒绝时不保存修订或改变出站。
	var out *Note
	// 接收 scoped（当前事务中的笔记模块），返回核权、写入或取消错误，事务由外层提交或回滚。
	err := m.withCaptureTransaction(func(scoped *Module) error {
		if err := visibleKnowledge(ctx, scoped.st.db, noteID); err != nil {
			return err
		}
		if req.Conditional != nil {
			var current time.Time
			if err := scoped.st.db.QueryRowContext(ctx, "SELECT updated_at FROM notes_pages WHERE id=?", noteID).Scan(&current); err != nil {
				return err
			}
			if !current.Equal(req.Conditional.ExpectedUpdatedAt) {
				return errors.New("笔记已变化，请核对原文后再追加")
			}
		}
		var err error
		out, err = scoped.Append(nil, noteID, md)
		if err != nil {
			return err
		}
		return ctx.Err()
	})
	if err != nil {
		return NoteAppendResult{}, err
	}
	// 追加权限不授予读取原文的权限，回执只能返回展示字段和新版本。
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
		CaptureID: req.CaptureID,
		Date:      req.Date,
		Time:      req.Time,
		Title:     req.Title,
		URL:       req.URL,
		Site:      req.Site,
		Quote:     quote,
		Note:      req.Note,
		Markdown:  req.Markdown,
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
