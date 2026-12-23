package broker

import (
	"context"
	"net/http"

	"github.com/tp-life/workbench/module"

	modcollect "dashbord/modules/collect"
	moddeploy "dashbord/modules/deploy"
	hostmodel "dashbord/modules/hostkit/model"
	"dashbord/modules/hostkit/sshkit"
	notescontract "dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
	modwarnings "dashbord/modules/warnings"
)

// Common request/response DTOs shared between capability providers and Broker-backed adapters.
// Using Broker adapters eliminates direct Go struct pointer wiring (notes ↔ collect ↔ rss ↔ books ↔ hot ↔ frp ↔ deploy)
// in cmd/dashbord/main.go while preserving 100% compatibility with existing module unit tests.

// Notes and rss payloads are defined by their contract packages.
type (
	NoteCreateRequest      = notescontract.CreateReq
	NoteAppendRequest      = notescontract.AppendReq
	NoteAppendResult       = notescontract.AppendRes
	NoteDailyAppendRequest = notescontract.DailyAppendReq
	NoteDailyAppendResult  = notescontract.DailyAppendRes
	NoteSearchRequest      = notescontract.SearchReq
	NoteSearchItem         = notescontract.SearchItem
)

type (
	CollectQuickSaveRequest = modcollect.CollectQuickSaveRequest
	CollectQuickSaveResult  = modcollect.CollectQuickSaveResult
	CollectLookupRequest    = modcollect.CollectLookupRequest
	CollectLookupResult     = modcollect.CollectLookupResult
	CollectCardRequest      = modcollect.CollectCardRequest
	CollectCardResult       = modcollect.CollectCardResult
	CollectLocalFileRequest = modcollect.CollectLocalFileRequest
	CollectLocalFileResult  = modcollect.CollectLocalFileResult
)

type (
	PageExtractRequest        = rsscontract.PageReq
	RSSArticleMarkdownRequest = rsscontract.ArticleMarkdownReq
)

type (
	WarningSummaryResult = modwarnings.WarningSummaryResult
	WarningDetachRequest = modwarnings.WarningDetachRequest
)

// Deploy capability arguments are defined by modules/deploy.
type (
	EnsureCaddyLocalArg       = moddeploy.EnsureCaddyLocalArg
	UpsertWildcardDNSLocalArg = moddeploy.UpsertWildcardDNSLocalArg
)

func builtinCaller(id string) Caller {
	return Caller{ID: id, Kind: module.KindBuiltin, Internal: true}
}

// NoteSinkAdapter satisfies rss.NoteSink, collect.NoteSink, hot.NoteSink, and books.NoteSink via `notes.create.v1`.
type NoteSinkAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) NoteSinkFor(callerID string) *NoteSinkAdapter {
	notescontract.CreateV1.Consume(b.Broker, callerID)
	return &NoteSinkAdapter{Broker: b, CallerID: callerID}
}

func (a *NoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (*notescontract.Note, error) {
	return a.CreateFromMarkdownWithID("", parentID, title, md, false, "")
}

func (a *NoteSinkAdapter) CreateFromMarkdownWithID(id, parentID, title, md string, overwrite bool, source string) (*notescontract.Note, error) {
	if a == nil || a.Broker == nil {
		return nil, module.ErrModuleDisabled
	}
	n, err := notescontract.CreateV1.Invoke(context.Background(), a.Broker.Broker, a.CallerID, NoteCreateRequest{
		ID:        id,
		ParentID:  parentID,
		Title:     title,
		Markdown:  md,
		Overwrite: overwrite,
		Source:    source,
	})
	if err != nil {
		return nil, err
	}
	return &n, nil
}

// CollectSourceAdapter satisfies notes.CollectSource via `collect.get_card.v1`.
type CollectSourceAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) CollectSourceFor(callerID string) *CollectSourceAdapter {
	b.DeclareConsumer(callerID, "collect.get_card.v1")
	return &CollectSourceAdapter{Broker: b, CallerID: callerID}
}

func (a *CollectSourceAdapter) GetCollectForRender(id string) (title, url, kind, note, content, source string, ok bool) {
	if a == nil || a.Broker == nil {
		return "", "", "", "", "", "", false
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "collect.get_card.v1", CollectCardRequest{ID: id})
	if err != nil {
		return "", "", "", "", "", "", false
	}
	card, valid := res.(CollectCardResult)
	if !valid || !card.Found {
		return "", "", "", "", "", "", false
	}
	return card.Title, card.URL, card.Kind, card.Note, card.Content, card.Source, true
}

// CollectFilesAdapter satisfies rss.CollectFiles and books.CollectFiles via `collect.local_file.v1`.
type CollectFilesAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) CollectFilesFor(callerID string) *CollectFilesAdapter {
	b.DeclareConsumer(callerID, "collect.local_file.v1")
	return &CollectFilesAdapter{Broker: b, CallerID: callerID}
}

func (a *CollectFilesAdapter) LocalFile(sha string) (string, bool) {
	if a == nil || a.Broker == nil {
		return "", false
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "collect.local_file.v1", CollectLocalFileRequest{SHA: sha})
	if err != nil {
		return "", false
	}
	out, valid := res.(CollectLocalFileResult)
	if !valid || !out.Found {
		return "", false
	}
	return out.Path, true
}

// PageToolsAdapter satisfies collect.PageTools and hot.PageReader via `rss.*` capabilities.
type PageToolsAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) PageToolsFor(callerID string) *PageToolsAdapter {
	rsscontract.ExtractPageV1.Consume(b.Broker, callerID)
	rsscontract.HTMLToMarkdownV1.Consume(b.Broker, callerID)
	return &PageToolsAdapter{Broker: b, CallerID: callerID}
}

func (a *PageToolsAdapter) ExtractPage(ctx context.Context, pageURL string) (string, error) {
	if a == nil || a.Broker == nil {
		return "", module.ErrModuleDisabled
	}
	res, err := rsscontract.ExtractPageV1.Invoke(ctx, a.Broker.Broker, a.CallerID, PageExtractRequest{URL: pageURL})
	if err != nil {
		return "", err
	}
	return res.HTML, nil
}

func (a *PageToolsAdapter) ExtractHTML(pageHTML, pageURL string) (string, error) {
	if a == nil || a.Broker == nil {
		return "", module.ErrModuleDisabled
	}
	res, err := rsscontract.ExtractHTMLV1.Invoke(context.Background(), a.Broker.Broker, a.CallerID, PageExtractRequest{URL: pageURL, HTML: pageHTML})
	if err != nil {
		return "", err
	}
	return res.HTML, nil
}

func (a *PageToolsAdapter) HTMLToMarkdown(fragment, pageURL string) string {
	if a == nil || a.Broker == nil {
		return ""
	}
	res, err := rsscontract.HTMLToMarkdownV1.Invoke(context.Background(), a.Broker.Broker, a.CallerID, PageExtractRequest{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	return res.Markdown
}

func (a *PageToolsAdapter) SanitizeHTML(fragment, pageURL string) string {
	if a == nil || a.Broker == nil {
		return ""
	}
	res, err := rsscontract.SanitizeHTMLV1.Invoke(context.Background(), a.Broker.Broker, a.CallerID, PageExtractRequest{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	return res.HTML
}

func (a *PageToolsAdapter) ClientFor(ctx context.Context, rawURL string) *http.Client {
	if a == nil || a.Broker == nil {
		return http.DefaultClient
	}
	res, err := a.Broker.CallLocal(ctx, builtinCaller(a.CallerID), rsscontract.HTTPClientV1, rawURL)
	if err != nil {
		return http.DefaultClient
	}
	if c, ok := res.(*http.Client); ok && c != nil {
		return c
	}
	return http.DefaultClient
}

// WarningSourceAdapter satisfies notes.WarningSource and note-purge detachment via `warnings.*` capabilities.
type WarningSourceAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) WarningSourceFor(callerID string) *WarningSourceAdapter {
	b.DeclareConsumer(callerID, "warnings.get_summary.v1")
	b.DeclareConsumer(callerID, "warnings.detach_note.v1")
	return &WarningSourceAdapter{Broker: b, CallerID: callerID}
}

func (a *WarningSourceAdapter) GetSummaryForRender(id string) (text, level, status string, ok bool) {
	if a == nil || a.Broker == nil {
		return "", "", "", false
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "warnings.get_summary.v1", id)
	if err != nil {
		return "", "", "", false
	}
	w, valid := res.(WarningSummaryResult)
	if !valid || !w.Found {
		return "", "", "", false
	}
	return w.Text, w.Level, w.Status, true
}

func (a *WarningSourceAdapter) DetachNote(noteID string, emitSync bool) {
	if a == nil || a.Broker == nil {
		return
	}
	_, _ = a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "warnings.detach_note.v1", WarningDetachRequest{
		NoteID:   noteID,
		EmitSync: emitSync,
	})
}

// EnsureCaddyFor returns a Broker-routed function calling `deploy.ensure_caddy.v1`.
func (b *Broker) EnsureCaddyFor(callerID string) func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
	b.DeclareConsumer(callerID, "deploy.ensure_caddy.v1")
	return func(ctx context.Context, client *sshkit.Client, emit func(string)) error {
		_, err := b.CallLocal(ctx, builtinCaller(callerID), "deploy.ensure_caddy.v1", EnsureCaddyLocalArg{
			Client: client,
			Emit:   emit,
		})
		return err
	}
}

// UpsertWildcardDNSFor returns a Broker-routed function calling `deploy.upsert_wildcard_dns.v1`.
func (b *Broker) UpsertWildcardDNSFor(callerID string) func(ctx context.Context, h *hostmodel.Host, client *sshkit.Client, name, override string, emit func(string)) error {
	b.DeclareConsumer(callerID, "deploy.upsert_wildcard_dns.v1")
	return func(ctx context.Context, h *hostmodel.Host, client *sshkit.Client, name, override string, emit func(string)) error {
		_, err := b.CallLocal(ctx, builtinCaller(callerID), "deploy.upsert_wildcard_dns.v1", UpsertWildcardDNSLocalArg{
			Host:     h,
			Client:   client,
			Name:     name,
			Override: override,
			Emit:     emit,
		})
		return err
	}
}
