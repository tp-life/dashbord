package collect

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/collect/contract"
)

// Capability DTOs published by collect (re-exported as aliases by flagship internal/broker).

type CollectQuickSaveRequest struct {
	CollectItemInput
	RSSArticleID  string `json:"rss_article_id,omitempty"`
	Excerpt       string `json:"excerpt,omitempty"`
	Snapshot      bool   `json:"snapshot,omitempty"`
	SnapshotHTML  string `json:"snapshot_html,omitempty"`
	ExtractedHTML string `json:"extracted_html,omitempty"`
	PageHTML      string `json:"page_html,omitempty"`
	ContentHTML   string `json:"content_html,omitempty"`
	FetchMeta     bool   `json:"fetch_meta,omitempty"`
	AllowDup      bool   `json:"allow_dup,omitempty"`
	RemoveLater   bool   `json:"remove_later,omitempty"`
}

type CollectQuickSaveResult struct {
	Item          *CollectItem  `json:"item"`
	Existed       bool          `json:"existed"`
	Duplicates    []CollectItem `json:"duplicates,omitempty"`
	SnapshotError string        `json:"snapshot_error,omitempty"`
}

type CollectLookupRequest struct {
	Sources       []string `json:"sources,omitempty"`
	RSSArticleIDs []string `json:"rss_article_ids,omitempty"`
	URL           string   `json:"url,omitempty"`
}

type CollectLookupResult struct {
	Found    map[string]string `json:"found"`
	RSSFound map[string]string `json:"rss_found,omitempty"`
	URLItems []CollectItem     `json:"url_items,omitempty"`
}

type CollectCardRequest struct {
	ID string `json:"id"`
}

type CollectCardResult struct {
	Title   string `json:"title"`
	URL     string `json:"url"`
	Kind    string `json:"kind"`
	Note    string `json:"note"`
	Content string `json:"content"`
	Source  string `json:"source"`
	Found   bool   `json:"found"`
}

// RegisterCapabilities publishes collect's full-fidelity versioned capabilities
// (`collect.quick_save.v1`, `collect.lookup_sources.v1`, `collect.get_card.v1`, `collect.local_file.v1`)
// and extension slots (`collect.item.actions`).
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot("collect", module.SlotSpec{
		ID:          "collect.item.actions",
		Title:       "收藏条目详情动作槽",
		Kind:        "action",
		Description: "在收藏详情与批量菜单中注入跨模块或自定义插件动作",
	})

	_ = b.ProvideWithLocal(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.quick_save.v1",
			Title:           "完整写入收藏与网页快照",
			Description:     "支持链接/摘录/订阅文章幂等收藏、网页正文快照提取与图片本地化、格式化摘抄转 Markdown 及元数据补全",
			Effect:          "write",
			Visibility:      "public",
			PermissionLabel: "向收藏夹保存链接、摘抄或网页快照",
		},
		func(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
			var req CollectQuickSaveRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return m.quickSaveCapability(ctx, caller, req)
		},
		func(ctx context.Context, caller broker.Caller, arg any) (any, error) {
			req, ok := arg.(CollectQuickSaveRequest)
			if !ok {
				return nil, errors.New("invalid CollectQuickSaveRequest")
			}
			return m.quickSaveCapability(ctx, caller, req)
		},
	)

	_ = b.ProvideWithLocal(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.lookup_sources.v1",
			Title:           "查询收藏夹去重与已收藏状态",
			Description:     "按跨模块确定性来源键、本地订阅文章 ID 或标准化 URL 批量查询已收藏条目 ID",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "查询链接或来源键是否已在收藏夹中",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req CollectLookupRequest
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			return m.lookupCapability(req)
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(CollectLookupRequest)
			if !ok {
				return nil, errors.New("invalid CollectLookupRequest")
			}
			return m.lookupCapability(req)
		},
	)

	_ = b.ProvideWithLocal(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.get_card.v1",
			Title:           "读取收藏条目渲染卡片",
			Description:     "按收藏 ID 返回标题、链接、备注与摘要供笔记静态发布或跨模块引用使用",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取单条收藏摘要信息",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req CollectCardRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			title, u, kind, note, content, src, ok := m.GetCollectForRender(strings.TrimSpace(req.ID))
			return CollectCardResult{
				Title: title, URL: u, Kind: kind, Note: note, Content: content, Source: src, Found: ok,
			}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(CollectCardRequest)
			if !ok {
				return nil, errors.New("invalid CollectCardRequest")
			}
			title, u, kind, note, content, src, found := m.GetCollectForRender(strings.TrimSpace(req.ID))
			return CollectCardResult{
				Title: title, URL: u, Kind: kind, Note: note, Content: content, Source: src, Found: found,
			}, nil
		},
	)

	_ = b.Provide(
		"collect",
		module.CapabilitySpec{
			ID:              "collect.search.v1",
			Title:           "检索与筛选收藏夹条目",
			Description:     "支持按关键词与语法（tag: / kind: / site: / source:）、置顶、归档、类型及标签分页查询收藏条目",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "检索与筛选收藏夹条目列表",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Query       string `json:"query,omitempty"`
				Kind        string `json:"kind,omitempty"`
				TagID       string `json:"tag_id,omitempty"`
				TagName     string `json:"tag_name,omitempty"`
				Source      string `json:"source,omitempty"`
				Site        string `json:"site,omitempty"`
				Archived    string `json:"archived,omitempty"`
				Pinned      bool   `json:"pinned,omitempty"`
				Sort        string `json:"sort,omitempty"`
				Cursor      string `json:"cursor,omitempty"`
				Limit       int    `json:"limit,omitempty"`
				IncludeTags bool   `json:"include_tags,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			f := CollectFilter{
				Kind:     strings.TrimSpace(req.Kind),
				TagID:    strings.TrimSpace(req.TagID),
				TagName:  strings.TrimSpace(req.TagName),
				Source:   strings.TrimSpace(req.Source),
				Site:     strings.TrimSpace(req.Site),
				Archived: strings.TrimSpace(req.Archived),
				Pinned:   req.Pinned,
				Sort:     strings.TrimSpace(req.Sort),
				Cursor:   strings.TrimSpace(req.Cursor),
				Limit:    req.Limit,
			}
			if f.Limit <= 0 {
				f.Limit = 50
			}
			if f.Limit > 200 {
				f.Limit = 200
			}
			if strings.TrimSpace(req.Query) != "" {
				ParseCollectQuery(req.Query, &f)
			}
			items, nextCursor, err := m.st.ListCollectItems(f)
			if err != nil {
				return nil, err
			}
			res := map[string]any{
				"items":       items,
				"next_cursor": nextCursor,
			}
			if req.IncludeTags {
				if tags, terr := m.st.ListCollectTags(); terr == nil {
					res["tags"] = tags
				}
			}
			return res, nil
		},
	)

	_ = contract.LocalFileV1.Provide(b, m.ID(), module.CapabilitySpec{
		Title:           "定位本机已缓存收藏媒体文件",
		Description:     "供阅读、书架与素材中心按 SHA-256 寻址本机收藏音视频或文档文件（仅限编译期模块）",
		Effect:          "read",
		Visibility:      "compiled_only",
		RequiredHostCap: "file_browser",
	}, func(_ context.Context, _ broker.Caller, req contract.LocalFileReq) (contract.LocalFileRes, error) {
		p, found := m.LocalFile(req.SHA)
		return contract.LocalFileRes{Path: p, Found: found}, nil
	})

	_ = contract.GetItemV1.Provide(b, m.ID(), module.CapabilitySpec{
		Title:       "读取单条收藏元信息（内部）",
		Description: "供编译期同进程模块（阅读学媒体、书架与素材中心转存）按 ID 读取收藏的标题、链接、来源、元数据与文件信息（不含正文与快照）",
		Effect:      "read",
		Visibility:  "compiled_only",
	}, func(_ context.Context, _ broker.Caller, req contract.GetItemReq) (contract.GetItemRes, error) {
		it, err := m.st.GetCollectItem(strings.TrimSpace(req.ID))
		if errors.Is(err, ErrNotFound) {
			return contract.GetItemRes{}, nil
		}
		if err != nil {
			return contract.GetItemRes{}, err
		}
		return contract.GetItemRes{Found: true, Item: contractItem(it)}, nil
	})
}

// contractItem is the collect.get_item.v1 view of an item.
func contractItem(it *CollectItem) *contract.Item {
	out := &contract.Item{
		ID: it.ID, Kind: it.Kind, Title: it.Title, URL: it.URL, Note: it.Note,
		Source: it.Source, SourceLabel: it.SourceLabel, Meta: it.Meta, FileSHA256: it.FileSHA256,
	}
	if it.File != nil {
		out.FileName, out.FileMIME = it.File.Name, it.File.MIME
	}
	return out
}

func (m *Module) quickSaveCapability(ctx context.Context, caller broker.Caller, req CollectQuickSaveRequest) (CollectQuickSaveResult, error) {
	// 1. Native RSS article / RSS excerpt bridge (deterministic cross-device sync source + body snapshot).
	if aid := strings.TrimSpace(req.RSSArticleID); aid != "" {
		if m.RSS == nil {
			return CollectQuickSaveResult{}, module.ErrModuleDisabled
		}
		if strings.TrimSpace(req.Excerpt) != "" {
			in, err := m.RSS.ArticleExcerptCollect(aid, req.Excerpt)
			if err != nil {
				return CollectQuickSaveResult{}, err
			}
			if strings.TrimSpace(req.ContentHTML) != "" && m.Pages != nil {
				if md := strings.TrimSpace(m.Pages.HTMLToMarkdown(req.ContentHTML, in.URL)); md != "" {
					in.Content = md
					if in.Meta == nil {
						in.Meta = map[string]any{}
					}
					in.Meta["format"] = "markdown"
				}
			}
			if req.Note != "" {
				in.Note = req.Note
			}
			if len(req.Tags) > 0 {
				in.Tags = req.Tags
			}
			if req.Pinned {
				in.Pinned = true
			}
			it, existed, err := m.st.CreateCollectItem(in)
			if err != nil {
				return CollectQuickSaveResult{}, err
			}
			if req.RemoveLater {
				_ = m.RSS.ClearLater(aid)
			}
			if !existed {
				m.changed("收藏摘抄: " + it.Title)
			}
			return CollectQuickSaveResult{Item: it, Existed: existed}, nil
		}

		in, body, err := m.RSS.ArticleCollect(aid)
		if err != nil {
			return CollectQuickSaveResult{}, err
		}
		if req.Note != "" {
			in.Note = req.Note
		}
		if len(req.Tags) > 0 {
			in.Tags = req.Tags
		}
		if req.Pinned {
			in.Pinned = true
		}
		it, existed, err := m.st.CreateCollectItem(in)
		if err != nil {
			return CollectQuickSaveResult{}, err
		}
		if !existed && body != "" && len(body) <= CollectSnapshotMaxBytes {
			if err := m.st.SaveCollectSnapshot(it.ID, body); err == nil {
				if it.URL != "" {
					m.localizeSnapshotAsync(it.ID, it.URL)
				}
				if fresh, err := m.st.GetCollectItem(it.ID); err == nil {
					it = fresh
				}
			}
		}
		if req.RemoveLater {
			_ = m.RSS.ClearLater(aid)
		}
		if !existed {
			m.changed("收藏文章: " + it.Title)
			m.kickWorker()
		}
		return CollectQuickSaveResult{Item: it, Existed: existed}, nil
	}

	// 2. General full-fidelity collect flow (matching POST /api/collect/items).
	in := req.CollectItemInput
	if in.Meta == nil {
		in.Meta = map[string]any{}
	}
	laterArticle, _ := in.Meta["rss_article_id"].(string)
	delete(in.Meta, "rss_article_id")

	if in.Kind == "" {
		switch {
		case strings.TrimSpace(in.Content) != "" || strings.TrimSpace(req.ContentHTML) != "":
			in.Kind = CollectKindText
		case in.FileSHA256 != "" && strings.TrimSpace(in.URL) == "":
			in.Kind = CollectKindFile
		case strings.TrimSpace(in.URL) != "":
			in.Kind = DetectKind(in.URL)
		}
	}
	if in.Source == "" && caller.ID != "" {
		in.Source = caller.ID
	}

	// Normalized URL deduplication for non-excerpt links without a deterministic "<module>:<entity>" source.
	if !req.AllowDup && in.URL != "" && in.Kind != CollectKindText && in.FileSHA256 == "" && !strings.Contains(in.Source, ":") {
		if dups := linkDuplicates(m.st, in.URL); len(dups) > 0 {
			dup := dups[0]
			return CollectQuickSaveResult{
				Item:       &dup,
				Existed:    true,
				Duplicates: dups,
			}, nil
		}
	}

	// Formatted excerpt HTML -> clean Markdown with meta.format = "markdown".
	if in.Kind == CollectKindText && strings.TrimSpace(req.ContentHTML) != "" && m.Pages != nil {
		if md := strings.TrimSpace(m.Pages.HTMLToMarkdown(req.ContentHTML, in.URL)); md != "" {
			in.Content = md
			in.Meta["format"] = "markdown"
		}
	}

	// Optional remote page metadata enrichment (respects m.checkFetchable inside m.fetchMeta).
	if req.FetchMeta && in.URL != "" {
		metaCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		if meta, err := m.fetchMeta(metaCtx, in.URL); err == nil {
			applyMeta(&in, meta)
		}
		cancel()
	}

	if in.FileSHA256 != "" {
		if _, ok := in.Meta["origin_device"]; !ok && m.DeviceName != nil {
			in.Meta["origin_device"] = m.DeviceName()
		}
	}

	it, existed, err := m.st.CreateCollectItem(in)
	if err != nil {
		return CollectQuickSaveResult{}, err
	}

	var snapErr string
	if !existed {
		if rawSnap := strings.TrimSpace(req.SnapshotHTML); rawSnap != "" {
			body := rawSnap
			if m.Pages != nil {
				if sanitized := strings.TrimSpace(m.Pages.SanitizeHTML(rawSnap, it.URL)); sanitized != "" {
					body = sanitized
				}
			}
			if err := m.st.SaveCollectSnapshot(it.ID, body); err != nil {
				snapErr = err.Error()
			} else {
				if it.URL != "" {
					m.localizeSnapshotAsync(it.ID, it.URL)
				}
				if fresh, err := m.st.GetCollectItem(it.ID); err == nil {
					it = fresh
				}
			}
		} else if (req.Snapshot || strings.TrimSpace(req.PageHTML) != "" || strings.TrimSpace(req.ExtractedHTML) != "") && it.URL != "" && m.Pages != nil {
			var body string
			var sErr error
			if strings.TrimSpace(req.PageHTML) == "" && strings.TrimSpace(req.ExtractedHTML) == "" {
				sErr = m.checkFetchable(ctx, it.URL)
			}
			if sErr == nil {
				snapCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				body, sErr = m.snapshotBody(snapCtx, it.URL, req.PageHTML, req.ExtractedHTML)
				cancel()
			}
			if sErr == nil {
				sErr = m.st.SaveCollectSnapshot(it.ID, body)
			}
			if sErr == nil {
				m.localizeSnapshotAsync(it.ID, it.URL)
				if fresh, err := m.st.GetCollectItem(it.ID); err == nil {
					it = fresh
				}
			} else {
				snapErr = sErr.Error()
			}
		}
	}

	if req.RemoveLater && laterArticle != "" && m.RSS != nil {
		_ = m.RSS.ClearLater(laterArticle)
	}
	if !existed {
		m.changed("收藏: " + it.Title)
		m.kickWorker()
	}
	return CollectQuickSaveResult{
		Item:          it,
		Existed:       existed,
		SnapshotError: snapErr,
	}, nil
}

func (m *Module) lookupCapability(req CollectLookupRequest) (CollectLookupResult, error) {
	out := CollectLookupResult{
		Found: map[string]string{},
	}
	if len(req.Sources) > 0 {
		found, err := m.st.LookupCollectSources(req.Sources)
		if err != nil {
			return out, err
		}
		if found != nil {
			out.Found = found
		}
	}
	if len(req.RSSArticleIDs) > 0 && m.RSS != nil {
		srcByArticle := make(map[string]string, len(req.RSSArticleIDs))
		sources := make([]string, 0, len(req.RSSArticleIDs))
		for _, aid := range req.RSSArticleIDs {
			aid = strings.TrimSpace(aid)
			if aid == "" {
				continue
			}
			if src, err := m.RSS.ArticleSource(aid); err == nil && src != "" {
				srcByArticle[aid] = src
				sources = append(sources, src)
			}
		}
		rssFound := map[string]string{}
		if len(sources) > 0 {
			found, err := m.st.LookupCollectSources(sources)
			if err != nil {
				return out, err
			}
			for aid, src := range srcByArticle {
				if id := found[src]; id != "" {
					rssFound[aid] = id
				}
			}
		}
		out.RSSFound = rssFound
	}
	if u := strings.TrimSpace(req.URL); u != "" {
		items, err := m.st.FindCollectByURL(u)
		if err != nil {
			return out, err
		}
		out.URLItems = items
	}
	return out, nil
}
