package rss

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dashbord/internal/broker"
	"dashbord/internal/module"
)

// RegisterCapabilities publishes RSS's readability, HTML-to-Markdown, and article Markdown export
// capabilities (`rss.extract_page.v1`, `rss.extract_html.v1`, `rss.html_to_markdown.v1`,
// `rss.sanitize_html.v1`, `rss.article_markdown.v1`, `rss.http_client.v1`) and reader extension
// slots (`rss.article.actions`, `rss.article.inspector`).
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	b.RegisterSlot("rss", module.SlotSpec{
		ID:          "rss.article.actions",
		Title:       "阅读器文章顶栏动作槽",
		Kind:        "action",
		Description: "在文章阅读器顶部工具栏注入跨模块或自定义插件动作",
	})
	b.RegisterSlot("rss", module.SlotSpec{
		ID:          "rss.article.inspector",
		Title:       "阅读器右侧伴读卡片槽",
		Kind:        "card",
		Description: "在文章阅读器宽屏侧栏注入受 Shadow DOM 隔离的上下文辅助卡片",
	})

	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:              "rss.extract_page.v1",
			Title:           "抓取网页并提取可读正文",
			Description:     "通过代理感知的阅读器抓取网页并净化提取主文章 HTML（供收藏快照与热点全文摘要复用）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "抓取网页并提取净化后的可读正文",
		},
		func(ctx context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.PageExtractRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			htmlStr, err := m.ExtractPage(ctx, req.URL)
			if err != nil {
				return nil, err
			}
			return map[string]any{"html": htmlStr}, nil
		},
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.PageExtractRequest)
			if !ok {
				return nil, errors.New("invalid PageExtractRequest")
			}
			return m.ExtractPage(ctx, req.URL)
		},
	)

	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:              "rss.extract_html.v1",
			Title:           "从原始 HTML 提取可读正文",
			Description:     "对浏览器扩展捕获的页面 HTML 运行可读性提取与安全净化",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "解析 HTML 片段提取可读正文",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.PageExtractRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			htmlStr, err := m.ExtractHTML(req.HTML, req.URL)
			if err != nil {
				return nil, err
			}
			return map[string]any{"html": htmlStr}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.PageExtractRequest)
			if !ok {
				return nil, errors.New("invalid PageExtractRequest")
			}
			return m.ExtractHTML(req.HTML, req.URL)
		},
	)

	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:              "rss.html_to_markdown.v1",
			Title:           "净化 HTML 并转换为 Markdown",
			Description:     "补全相对链接、清洗危险标签并将 HTML 片段转换为干净的 Markdown",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "将 HTML 片段转换为 Markdown",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.PageExtractRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return map[string]any{"markdown": m.HTMLToMarkdown(req.HTML, req.URL)}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.PageExtractRequest)
			if !ok {
				return nil, errors.New("invalid PageExtractRequest")
			}
			return m.HTMLToMarkdown(req.HTML, req.URL), nil
		},
	)

	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:              "rss.sanitize_html.v1",
			Title:           "安全净化 HTML 阅读片段",
			Description:     "清洗 HTML 中的脚本与不安全属性并标准化图片懒加载地址",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "安全净化 HTML 片段",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.PageExtractRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			return map[string]any{"html": m.SanitizeHTML(req.HTML, req.URL)}, nil
		},
		func(_ context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.PageExtractRequest)
			if !ok {
				return nil, errors.New("invalid PageExtractRequest")
			}
			return m.SanitizeHTML(req.HTML, req.URL), nil
		},
	)

	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:              "rss.article_markdown.v1",
			Title:           "导出阅读文章完整 Markdown",
			Description:     "按文章 ID 与指定版本（原文/译文/改写或视频 AI 章节摘要）导出带来源链接头的完整高质量 Markdown",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "按 ID 读取订阅文章并转换为完整 Markdown",
		},
		func(ctx context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req broker.RSSArticleMarkdownRequest
			if err := json.Unmarshal(raw, &req); err != nil {
				return nil, err
			}
			aid := strings.TrimSpace(req.ArticleID)
			if aid == "" {
				return nil, errors.New("缺少 article_id")
			}
			return m.markdown(ctx, aid, strings.TrimSpace(req.Version))
		},
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			req, ok := arg.(broker.RSSArticleMarkdownRequest)
			if !ok {
				return nil, errors.New("invalid RSSArticleMarkdownRequest")
			}
			aid := strings.TrimSpace(req.ArticleID)
			if aid == "" {
				return nil, errors.New("缺少 article_id")
			}
			return m.markdown(ctx, aid, strings.TrimSpace(req.Version))
		},
	)

	_ = b.ProvideWithLocal(
		"rss",
		module.CapabilitySpec{
			ID:          "rss.http_client.v1",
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
