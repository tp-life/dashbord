package broker

import (
	"context"
	"net/http"
	"time"

	"dashbord/internal/module"
	"dashbord/internal/sshkit"
	"dashbord/internal/store"
)

// Common request/response DTOs shared between capability providers and Broker-backed adapters.
// Using Broker adapters eliminates direct Go struct pointer wiring (notes ↔ collect ↔ rss ↔ books ↔ hot ↔ frp ↔ deploy)
// in cmd/dashbord/main.go while preserving 100% compatibility with existing module unit tests.

type NoteCreateRequest struct {
	ID        string `json:"id,omitempty"`
	ParentID  string `json:"parent_id,omitempty"`
	Title     string `json:"title"`
	Markdown  string `json:"markdown"`
	HTML      string `json:"html,omitempty"`
	SourceURL string `json:"source_url,omitempty"`
	Overwrite bool   `json:"overwrite,omitempty"`
	Source    string `json:"source,omitempty"`
}

type NoteAppendRequest struct {
	NoteID    string `json:"note_id"`
	Markdown  string `json:"markdown"`
	HTML      string `json:"html,omitempty"`
	SourceURL string `json:"source_url,omitempty"`
}

type NoteAppendResult struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ParentID  string    `json:"parent_id"`
	Locked    bool      `json:"locked"`
	UpdatedAt time.Time `json:"updated_at"`
}

type NoteDailyAppendRequest struct {
	Date      string `json:"date,omitempty"`
	Time      string `json:"time,omitempty"`
	Title     string `json:"title,omitempty"`
	URL       string `json:"url,omitempty"`
	Site      string `json:"site,omitempty"`
	Quote     string `json:"quote,omitempty"`
	QuoteHTML string `json:"quote_html,omitempty"`
	Note      string `json:"note,omitempty"`
	Markdown  string `json:"markdown,omitempty"`
}

type NoteDailyAppendResult struct {
	Date        string `json:"date"`
	Exists      bool   `json:"exists"`
	NoteID      string `json:"note_id"`
	Title       string `json:"title"`
	FolderTitle string `json:"folder_title"`
}

type NoteSearchRequest struct {
	Query    string `json:"query"`
	ParentID string `json:"parent_id,omitempty"`
	Tag      string `json:"tag,omitempty"`
}

type NoteSearchItem struct {
	ID        string    `json:"id"`
	Title     string    `json:"title"`
	ParentID  string    `json:"parent_id"`
	Locked    bool      `json:"locked"`
	Pinned    bool      `json:"pinned,omitempty"`
	Tags      []string  `json:"tags,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

type CollectQuickSaveRequest struct {
	store.CollectItemInput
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
	Item          *store.CollectItem  `json:"item"`
	Existed       bool                `json:"existed"`
	Duplicates    []store.CollectItem `json:"duplicates,omitempty"`
	SnapshotError string              `json:"snapshot_error,omitempty"`
}

type CollectLookupRequest struct {
	Sources       []string `json:"sources,omitempty"`
	RSSArticleIDs []string `json:"rss_article_ids,omitempty"`
	URL           string   `json:"url,omitempty"`
}

type CollectLookupResult struct {
	Found    map[string]string   `json:"found"`
	RSSFound map[string]string   `json:"rss_found,omitempty"`
	URLItems []store.CollectItem `json:"url_items,omitempty"`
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

type CollectLocalFileRequest struct {
	SHA string `json:"sha"`
}

type CollectLocalFileResult struct {
	Path  string `json:"path"`
	Found bool   `json:"found"`
}

type PageExtractRequest struct {
	URL  string `json:"url"`
	HTML string `json:"html,omitempty"`
}

type RSSArticleMarkdownRequest struct {
	ArticleID string `json:"article_id"`
	Version   string `json:"version,omitempty"`
}

type WarningSummaryResult struct {
	Text   string `json:"text"`
	Level  string `json:"level"`
	Status string `json:"status"`
	Found  bool   `json:"found"`
}

type WarningDetachRequest struct {
	NoteID   string `json:"note_id"`
	EmitSync bool   `json:"emit_sync"`
}

type EnsureCaddyLocalArg struct {
	Client *sshkit.Client
	Emit   func(string)
}

type UpsertWildcardDNSLocalArg struct {
	Host     *store.Host
	Client   *sshkit.Client
	Name     string
	Override string
	Emit     func(string)
}

func builtinCaller(id string) Caller {
	return Caller{ID: id, Kind: module.KindBuiltin, Internal: true}
}

// NoteSinkAdapter satisfies rss.NoteSink, collect.NoteSink, hot.NoteSink, and books.NoteSink via `notes.create.v1`.
type NoteSinkAdapter struct {
	Broker   *Broker
	CallerID string
}

func (b *Broker) NoteSinkFor(callerID string) *NoteSinkAdapter {
	b.DeclareConsumer(callerID, "notes.create.v1")
	return &NoteSinkAdapter{Broker: b, CallerID: callerID}
}

func (a *NoteSinkAdapter) CreateFromMarkdown(parentID, title, md string) (*store.Note, error) {
	return a.CreateFromMarkdownWithID("", parentID, title, md, false, "")
}

func (a *NoteSinkAdapter) CreateFromMarkdownWithID(id, parentID, title, md string, overwrite bool, source string) (*store.Note, error) {
	if a == nil || a.Broker == nil {
		return nil, module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "notes.create.v1", NoteCreateRequest{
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
	n, _ := res.(*store.Note)
	return n, nil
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
	b.DeclareConsumer(callerID, "rss.extract_page.v1")
	b.DeclareConsumer(callerID, "rss.html_to_markdown.v1")
	return &PageToolsAdapter{Broker: b, CallerID: callerID}
}

func (a *PageToolsAdapter) ExtractPage(ctx context.Context, pageURL string) (string, error) {
	if a == nil || a.Broker == nil {
		return "", module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(ctx, builtinCaller(a.CallerID), "rss.extract_page.v1", PageExtractRequest{URL: pageURL})
	if err != nil {
		return "", err
	}
	s, _ := res.(string)
	return s, nil
}

func (a *PageToolsAdapter) ExtractHTML(pageHTML, pageURL string) (string, error) {
	if a == nil || a.Broker == nil {
		return "", module.ErrModuleDisabled
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "rss.extract_html.v1", PageExtractRequest{URL: pageURL, HTML: pageHTML})
	if err != nil {
		return "", err
	}
	s, _ := res.(string)
	return s, nil
}

func (a *PageToolsAdapter) HTMLToMarkdown(fragment, pageURL string) string {
	if a == nil || a.Broker == nil {
		return ""
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "rss.html_to_markdown.v1", PageExtractRequest{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	s, _ := res.(string)
	return s
}

func (a *PageToolsAdapter) SanitizeHTML(fragment, pageURL string) string {
	if a == nil || a.Broker == nil {
		return ""
	}
	res, err := a.Broker.CallLocal(context.Background(), builtinCaller(a.CallerID), "rss.sanitize_html.v1", PageExtractRequest{URL: pageURL, HTML: fragment})
	if err != nil {
		return ""
	}
	s, _ := res.(string)
	return s
}

func (a *PageToolsAdapter) ClientFor(ctx context.Context, rawURL string) *http.Client {
	if a == nil || a.Broker == nil {
		return http.DefaultClient
	}
	res, err := a.Broker.CallLocal(ctx, builtinCaller(a.CallerID), "rss.http_client.v1", rawURL)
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
func (b *Broker) UpsertWildcardDNSFor(callerID string) func(ctx context.Context, h *store.Host, client *sshkit.Client, name, override string, emit func(string)) error {
	b.DeclareConsumer(callerID, "deploy.upsert_wildcard_dns.v1")
	return func(ctx context.Context, h *store.Host, client *sshkit.Client, name, override string, emit func(string)) error {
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
