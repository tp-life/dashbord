package rss

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/rss/contract"
)

// Capability payloads are defined by the rss contract package (dashbord/modules/rss/contract).
type (
	PageExtractRequest        = contract.PageReq
	RSSArticleMarkdownRequest = contract.ArticleMarkdownReq
	ArticleMarkdown           = contract.ArticleMarkdown
)

// RegisterCapabilities publishes RSS's readability, HTML-to-Markdown and article Markdown export
// capabilities (contract.ExtractPageV1, ExtractHTMLV1, HTMLToMarkdownV1, SanitizeHTMLV1,
// ArticleMarkdownV1, plus ListArticlesV1 and the local-only HTTPClientV1) and reader extension
// slots (`rss.article.actions`, `rss.article.inspector`).
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot(contract.ModuleID, module.SlotSpec{
		ID:          contract.SlotArticleActions,
		Title:       "阅读器文章顶栏动作槽",
		Kind:        "action",
		Description: "在文章阅读器顶部工具栏注入跨模块或自定义插件动作",
	})
	b.RegisterSlot(contract.ModuleID, module.SlotSpec{
		ID:          contract.SlotArticleInspector,
		Title:       "阅读器右侧伴读卡片槽",
		Kind:        "card",
		Description: "在文章阅读器宽屏侧栏注入受 Shadow DOM 隔离的上下文辅助卡片",
	})

	_ = contract.ExtractPageV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "抓取网页并提取可读正文",
		Description:     "通过代理感知的阅读器抓取网页并净化提取主文章 HTML（供收藏快照与热点全文摘要复用）",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "抓取网页并提取净化后的可读正文",
	}, func(ctx context.Context, _ broker.Caller, req contract.PageReq) (contract.HTMLRes, error) {
		htmlStr, err := m.ExtractPage(ctx, req.URL)
		if err != nil {
			return contract.HTMLRes{}, err
		}
		return contract.HTMLRes{HTML: htmlStr}, nil
	})

	_ = contract.ExtractHTMLV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "从原始 HTML 提取可读正文",
		Description:     "对浏览器扩展捕获的页面 HTML 运行可读性提取与安全净化",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "解析 HTML 片段提取可读正文",
	}, func(_ context.Context, _ broker.Caller, req contract.PageReq) (contract.HTMLRes, error) {
		htmlStr, err := m.ExtractHTML(req.HTML, req.URL)
		if err != nil {
			return contract.HTMLRes{}, err
		}
		return contract.HTMLRes{HTML: htmlStr}, nil
	})

	_ = contract.HTMLToMarkdownV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "净化 HTML 并转换为 Markdown",
		Description:     "补全相对链接、清洗危险标签并将 HTML 片段转换为干净的 Markdown",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "将 HTML 片段转换为 Markdown",
	}, func(_ context.Context, _ broker.Caller, req contract.PageReq) (contract.MarkdownRes, error) {
		return contract.MarkdownRes{Markdown: m.HTMLToMarkdown(req.HTML, req.URL)}, nil
	})

	_ = contract.SanitizeHTMLV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "安全净化 HTML 阅读片段",
		Description:     "清洗 HTML 中的脚本与不安全属性并标准化图片懒加载地址",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "安全净化 HTML 片段",
	}, func(_ context.Context, _ broker.Caller, req contract.PageReq) (contract.HTMLRes, error) {
		return contract.HTMLRes{HTML: m.SanitizeHTML(req.HTML, req.URL)}, nil
	})

	_ = contract.ArticleMarkdownV1.Provide(b, contract.ModuleID, module.CapabilitySpec{
		Title:           "导出阅读文章完整 Markdown",
		Description:     "按文章 ID 与指定版本（原文/译文/改写或视频 AI 章节摘要）导出带来源链接头的完整高质量 Markdown",
		Effect:          "read",
		Visibility:      "public",
		PermissionLabel: "按 ID 读取订阅文章并转换为完整 Markdown",
	}, func(ctx context.Context, _ broker.Caller, req contract.ArticleMarkdownReq) (contract.ArticleMarkdown, error) {
		aid := strings.TrimSpace(req.ArticleID)
		if aid == "" {
			return contract.ArticleMarkdown{}, errors.New("缺少 article_id")
		}
		md, err := m.markdown(ctx, aid, strings.TrimSpace(req.Version))
		if err != nil {
			return contract.ArticleMarkdown{}, err
		}
		return *md, nil
	})

	_ = b.Provide(
		contract.ModuleID,
		module.CapabilitySpec{
			ID:              contract.ListArticlesV1,
			Title:           "查询订阅源与文章列表",
			Description:     "按订阅源、分组、视图（unread / starred / later / all）或搜索词分页读取文章摘要，可选附带订阅源目录",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "查询阅读器文章与订阅源列表",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				FeedID       string `json:"feed_id,omitempty"`
				Folder       string `json:"folder,omitempty"`
				View         string `json:"view,omitempty"`
				Query        string `json:"query,omitempty"`
				Limit        int    `json:"limit,omitempty"`
				IncludeFeeds bool   `json:"include_feeds,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			f := RSSFilter{
				FeedID: strings.TrimSpace(req.FeedID),
				Folder: strings.TrimSpace(req.Folder),
				Query:  strings.TrimSpace(req.Query),
				Limit:  req.Limit,
			}
			if f.Limit <= 0 {
				f.Limit = 50
			}
			if f.Limit > 200 {
				f.Limit = 200
			}
			switch strings.TrimSpace(req.View) {
			case "unread":
				f.Unread = true
			case "starred":
				f.Starred = true
			case "later":
				f.Later = true
			}
			articles, err := m.st.ListRSSArticles(f)
			if err != nil {
				return nil, err
			}
			res := map[string]any{"articles": articles}
			if req.IncludeFeeds {
				if feeds, ferr := m.st.ListRSSFeeds(); ferr == nil {
					res["feeds"] = feeds
				}
			}
			return res, nil
		},
	)

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		module.CapabilitySpec{
			ID:          contract.HTTPClientV1,
			Title:       "获取代理路由感知的 HTTP 客户端",
			Description: "供编译期模块（收藏、书架）复用阅读器的域名分流与 proxyd 代理客户端",
			Effect:      "read",
			Visibility:  "compiled_only",
		},
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			rawURL, _ := arg.(string)
			return m.ClientFor(ctx, rawURL), nil
		},
	)
}
