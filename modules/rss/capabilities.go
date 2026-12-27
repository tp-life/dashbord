package rss

import (
	"context"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"

	"dashbord/modules/rss/contract"
)

// Capability payloads are defined by the rss contract package (dashbord/modules/rss/contract).
type (
	PageExtractRequest        = contract.PageReq
	RSSArticleMarkdownRequest = contract.ArticleMarkdownReq
	ArticleMarkdown           = contract.ArticleMarkdown
)

// RegisterCapabilities publishes RSS's readability, HTML-to-Markdown, article Markdown export,
// collect bridge and reading chat capabilities (declared in manifest.go) onto b.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}
	man := m.Manifest()
	m.provideCollectBridge(b, man)
	m.provideChats(b, man)

	for _, sl := range rssSlots {
		b.RegisterSlot(contract.ModuleID, sl)
	}

	_ = contract.ExtractPageV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ExtractPageV1.ID),
		func(ctx context.Context, _ broker.Caller, req contract.PageReq) (contract.HTMLRes, error) {
			htmlStr, err := m.ExtractPage(ctx, req.URL)
			if err != nil {
				return contract.HTMLRes{}, err
			}
			return contract.HTMLRes{HTML: htmlStr}, nil
		})

	_ = contract.ExtractHTMLV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ExtractHTMLV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.PageReq) (contract.HTMLRes, error) {
			htmlStr, err := m.ExtractHTML(req.HTML, req.URL)
			if err != nil {
				return contract.HTMLRes{}, err
			}
			return contract.HTMLRes{HTML: htmlStr}, nil
		})

	_ = contract.HTMLToMarkdownV1.Provide(b, contract.ModuleID, man.MustCapability(contract.HTMLToMarkdownV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.PageReq) (contract.MarkdownRes, error) {
			return contract.MarkdownRes{Markdown: m.HTMLToMarkdown(req.HTML, req.URL)}, nil
		})

	_ = contract.SanitizeHTMLV1.Provide(b, contract.ModuleID, man.MustCapability(contract.SanitizeHTMLV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.PageReq) (contract.HTMLRes, error) {
			return contract.HTMLRes{HTML: m.SanitizeHTML(req.HTML, req.URL)}, nil
		})

	_ = contract.ArticleMarkdownV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ArticleMarkdownV1.ID),
		func(ctx context.Context, _ broker.Caller, req contract.ArticleMarkdownReq) (contract.ArticleMarkdown, error) {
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

	_ = contract.ListArticlesV1.Provide(b, contract.ModuleID, man.MustCapability(contract.ListArticlesV1.ID),
		func(_ context.Context, _ broker.Caller, req contract.ListArticlesReq) (contract.ListArticlesRes, error) {
			return m.listArticlesCapability(req)
		})

	_ = b.ProvideWithLocal(
		contract.ModuleID,
		man.MustCapability(contract.HTTPClientV1),
		nil,
		func(ctx context.Context, _ broker.Caller, arg any) (any, error) {
			rawURL, _ := arg.(string)
			return m.ClientFor(ctx, rawURL), nil
		},
	)
}
