// Package collect implements the 收藏 module: links, text excerpts, videos,
// audio and files with tags, short remarks, web snapshots, note bridging and optional encrypted file
// content sync.
//
// Multi-device sync (AGENTS.md 1.1-2): own sync module "collect" (internal/syncer/adapters/collect.go).
// File content goes through a separate optional channel (blobs.go); machine-local preferences
// (CollectLocalKey) are excluded from sync.
package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"math/rand/v2"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	notescontract "dashbord/modules/notes/contract"
	rsscontract "dashbord/modules/rss/contract"
)

// CreatedNote is the note summary collect answers with after saving an item as a note.
type CreatedNote struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
}

// RSSBridge decouples collect from the reader/RSS module's tables and article operations.
// When nil (standalone host without RSS), RSS bridge endpoints degrade gracefully.
type RSSBridge interface {
	MigrateStarred() (int, error)
	ArticleSource(articleID string) (string, error)
	ArticleForSource(source, rawURL, title string) (string, error)
	ArticleCollect(articleID string) (CollectItemInput, string, error)
	ArticleExcerptCollect(articleID, content string) (CollectItemInput, error)
	ClearLater(articleID string) error
}

// PageTools is provided by the reader module: readable-article extraction and proxy-aware clients.
type PageTools interface {
	ExtractPage(ctx context.Context, pageURL string) (string, error)
	ExtractHTML(pageHTML, pageURL string) (string, error)
	HTMLToMarkdown(fragment, pageURL string) string
	// SanitizeHTML cleans a readable fragment the browser extension already extracted (site
	// extractors), resolving relative URLs against pageURL.
	SanitizeHTML(fragment, pageURL string) string
	ClientFor(ctx context.Context, rawURL string) *http.Client
}

// Module implements module.Module, module.Lifecycle and module.Summarizer.
type Module struct {
	st     *Store
	Events *events.Bus
	// Broker reaches notes (save as note, notes.create.v1); nil disables saving.
	Broker  *broker.Broker
	Pages   PageTools
	RSS     RSSBridge
	Blobs   BlobChannel
	AI      LLMStreamer
	DataDir string
	// PublicOnly reports whether metadata fetches must refuse private addresses (server mode).
	PublicOnly func() bool
	// DeviceName labels files uploaded here ("此文件只在 <设备> 上").
	DeviceName func() string
	// WriteExtensionZip streams the optional browser extension bundle zip (flagship only).
	WriteExtensionZip func(w io.Writer) error

	fetchMu sync.Mutex
	stopMu  sync.Mutex
	stop    chan struct{}
	done    chan struct{}
	pullMu  sync.Mutex
	pulling map[string]chan struct{}
	// imageSem limits background snapshot-image downloads to two snapshots at a time.
	imageSem chan struct{}
	kick     chan struct{}
	lastGC   time.Time
	links    linkChecker
}

// New creates the module backed by the host kernel's *wbstore.Store.
func New(wb *wbstore.Store, dataDir string) *Module {
	return NewWithStore(NewStore(wb), dataDir)
}

// NewWithStore creates the module using a pre-configured collect *Store (e.g. with note hooks).
func NewWithStore(st *Store, dataDir string) *Module {
	return &Module{st: st, DataDir: dataDir, pulling: map[string]chan struct{}{}, kick: make(chan struct{}, 1), imageSem: make(chan struct{}, 2)}
}

// Store returns the collect module's store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the collect module's multi-device sync adapter.
func (m *Module) SyncAdapter() syncer.Adapter { return NewCollectAdapter(m.st) }

func (m *Module) ID() string { return "collect" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "收藏", Description: "链接、摘抄、视频、音频与文件收藏", Kind: module.KindBuiltin, Enabled: true, State: "ok",
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.CreateV1.ID, Optional: true},
			{ID: notescontract.MetaV1.ID, Optional: true},
			{ID: notescontract.ScanContentV1.ID, Optional: true},
			{ID: rsscontract.ArticleRefV1.ID, Optional: true},
			{ID: rsscontract.FindArticleV1.ID, Optional: true},
			{ID: rsscontract.StarredArticlesV1.ID, Optional: true},
			{ID: rsscontract.ClearLaterV1.ID, Optional: true},
			{ID: rsscontract.ExtractPageV1.ID, Optional: true},
			{ID: rsscontract.ExtractHTMLV1.ID, Optional: true},
			{ID: rsscontract.HTMLToMarkdownV1.ID, Optional: true},
			{ID: rsscontract.SanitizeHTMLV1.ID, Optional: true},
			{ID: rsscontract.HTTPClientV1, Optional: true},
		},
		Subscribes: []string{notescontract.EventPurged, notescontract.EventRefsChanged}}
}

func (m *Module) Close() error {
	m.stopLinkCheck()
	m.Stop()
	return nil
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeCollectChanged, Source: m.ID(), Summary: summary})
	}
}

func (m *Module) blobDir() string { return filepath.Join(m.DataDir, "collect", "blobs") }

// Summary reports counts for the workbench.
func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	c, err := m.st.CountCollect()
	if err != nil {
		return module.Summary{}, err
	}
	week := 0
	if items, _, err := m.st.ListCollectItems(CollectFilter{Sort: "created_plain", Limit: 200, Archived: "all"}); err == nil {
		since := time.Now().AddDate(0, 0, -7)
		for _, it := range items {
			if it.CreatedAt.After(since) {
				week++
			}
		}
	}
	headline := "还没有收藏"
	if c.All > 0 {
		headline = fmt.Sprintf("共 %d 条收藏，本周新增 %d 条", c.All, week)
	}
	return module.Summary{
		ModuleID: m.ID(), Title: "收藏", Kind: module.KindBuiltin, State: module.ToneOK, Headline: headline, UpdatedAt: time.Now().UTC(),
		Metrics: []module.Metric{
			{Key: "all", Label: "全部", Value: strconv.Itoa(c.All)},
			{Key: "week", Label: "本周新增", Value: strconv.Itoa(week)},
			{Key: "pinned", Label: "置顶", Value: strconv.Itoa(c.Pinned)},
		},
	}, nil
}

// Mount registers /api/collect routes.
func (m *Module) Mount(r chi.Router) {
	r.Route("/collect", func(r chi.Router) {
		r.Get("/items", m.handleList)
		r.Post("/items", m.handleCreate)
		r.Post("/items/batch", m.handleBatch)
		r.Get("/items/{id}", m.handleGet)
		r.Patch("/items/{id}", m.handleUpdate)
		r.Delete("/items/{id}", m.handleDelete)
		r.Post("/items/{id}/refresh-meta", m.handleRefreshMeta)
		r.Get("/items/{id}/snapshot", m.handleGetSnapshot)
		r.Post("/items/{id}/snapshot", m.handleSaveSnapshot)
		r.Delete("/items/{id}/snapshot", m.handleDeleteSnapshot)
		r.Post("/items/{id}/to-note", m.handleToNote)
		r.Post("/synthesize-note", m.handleSynthesizeNote)
		r.Post("/items/{id}/merge", m.handleMergeInto)
		r.Post("/items/{id}/restore", m.handleRestore)
		r.Post("/import", m.handleImport)
		r.Get("/export", m.handleExport)
		r.Get("/link-check", m.handleLinkCheck)
		r.Post("/link-check", m.handleStartLinkCheck)
		r.Delete("/link-check", m.handleCancelLinkCheck)
		r.Get("/trash", m.handleTrash)
		r.Delete("/trash", m.handleEmptyTrash)
		r.Delete("/trash/{id}", m.handlePurge)
		r.Get("/items/{id}/rss-article", m.handleItemRSSArticle)
		r.Get("/counts", m.handleCounts)
		r.Get("/review", m.handleReview)
		r.Get("/lookup", m.handleLookup)
		r.Post("/lookup", m.handleLookupBatch)
		r.Post("/lookup/rss", m.handleLookupRSS)
		r.Post("/from-rss/{articleID}", m.handleFromRSS)
		r.Post("/from-rss/{articleID}/excerpt", m.handleFromRSSExcerpt)
		r.Get("/tags", m.handleTags)
		r.Post("/tags", m.handleCreateTag)
		r.Put("/tags/order", m.handleReorderTags)
		r.Patch("/tags/{id}", m.handleUpdateTag)
		r.Delete("/tags/{id}", m.handleDeleteTag)
		r.Post("/tags/{id}/merge", m.handleMergeTag)
		r.Post("/fetch-meta", m.handleFetchMeta)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handlePutSettings)
		r.Post("/blobs", m.handleUpload)
		r.Get("/blobs/{sha}", m.handleBlob)
		r.Post("/blobs/{sha}/pull", m.handlePullBlob)
		r.Get("/files/status", m.handleFilesStatus)
		r.Get("/extension.zip", m.handleExtensionZip)
		m.mountAI(r)
	})
}

func decode(w http.ResponseWriter, r *http.Request, dest any) error {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(dest); err != nil {
		return fmt.Errorf("请求格式错误: %w", err)
	}
	return nil
}

func writeErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		httpx.WriteErr(w, http.StatusNotFound, errors.New("收藏不存在或已被删除"))
	case errors.Is(err, ErrCollectTagTaken):
		httpx.WriteErr(w, http.StatusConflict, errors.New("已有同名标签，可以合并到已有标签"))
	case errors.Is(err, ErrCollectInvalid), errors.Is(err, errBadRequest):
		httpx.WriteErr(w, http.StatusBadRequest, err)
	case errors.Is(err, module.ErrModuleDisabled):
		httpx.WriteErr(w, http.StatusConflict, errors.New("笔记模块已停用"))
	default:
		httpx.WriteErr(w, http.StatusInternalServerError, err)
	}
}

var errBadRequest = errors.New("bad request")

// ---------------------------------------------------------------- items

func (m *Module) handleList(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f := CollectFilter{
		Kind: q.Get("kind"), TagID: q.Get("tag"), Source: q.Get("source"), Archived: q.Get("archived"),
		Pinned: q.Get("pinned") == "1", Sort: q.Get("sort"), Cursor: q.Get("cursor"),
		Link: q.Get("link"), NoSnap: q.Get("no_snapshot") == "1",
	}
	f.Limit, _ = strconv.Atoi(q.Get("limit"))
	ParseCollectQuery(q.Get("q"), &f)
	items, next, err := m.st.ListCollectItems(f)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next": next})
}

func (m *Module) handleGet(w http.ResponseWriter, r *http.Request) {
	it, err := m.st.GetCollectItem(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, it)
}

type createBody struct {
	CollectItemInput
	Snapshot    bool `json:"snapshot"`     // also save the readable page body
	FetchMeta   bool `json:"fetch_meta"`   // fill missing title / site / cover from the page
	AllowDup    bool `json:"allow_dup"`    // create even when the URL is already collected
	RemoveLater bool `json:"remove_later"` // drop the RSS view-later flag of meta.rss_article_id
	// PageHTML is the page as the browser extension sees it; with Snapshot the readable body is
	// extracted from it instead of downloading the URL (works for pages behind a login).
	PageHTML string `json:"page_html"`
	// ContentHTML is a formatted selection (text excerpts): stored as Markdown so links, emphasis,
	// lists, code and images survive; meta.format = "markdown" tells the UI to render it.
	ContentHTML string `json:"content_html"`
	// ExtractedHTML is the readable body a site extractor in the extension pulled from the rendered
	// page (X threads, WeChat, Zhihu, GitHub): sanitized and stored as is, skipping readability.
	ExtractedHTML string `json:"extracted_html"`
}

// maxPageHTML caps a browser-captured page sent along with a save.
const maxPageHTML = 6 << 20

// minExtractedRunes is the plain-text length below which an extension-extracted body is treated as
// a miss (falls back to readability), unless it carries an image.
const minExtractedRunes = 20

// snapshotBody returns the readable body for a snapshot: the extension's extracted body when it is
// usable, else readability over the captured HTML, else by downloading the page.
func (m *Module) snapshotBody(ctx context.Context, pageURL, pageHTML, extractedHTML string) (string, error) {
	if strings.TrimSpace(extractedHTML) != "" {
		if body := m.Pages.SanitizeHTML(extractedHTML, pageURL); usableExtracted(body) {
			return body, nil
		}
	}
	if strings.TrimSpace(pageHTML) != "" {
		return m.Pages.ExtractHTML(pageHTML, pageURL)
	}
	return m.Pages.ExtractPage(ctx, pageURL)
}

func (m *Module) handleCreate(w http.ResponseWriter, r *http.Request) {
	var b createBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxPageHTML+(1<<20))).Decode(&b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	in := b.CollectItemInput
	if in.Meta == nil {
		in.Meta = map[string]any{}
	}
	// The local article ID is machine-specific: use it for the view-later flag, never store it.
	laterArticle, _ := in.Meta["rss_article_id"].(string)
	delete(in.Meta, "rss_article_id")
	// Duplicate links: only for link-like items with a manual source (excerpts may quote one page many
	// times; deterministic sources such as "rss:…" converge on one item by ID instead).
	if !b.AllowDup && in.URL != "" && in.Kind != "text" && in.FileSHA256 == "" && !strings.Contains(in.Source, ":") {
		if dups := linkDuplicates(m.st, in.URL); len(dups) > 0 {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "已收藏过这个链接", "duplicates": dups})
			return
		}
	}
	if in.Kind == CollectKindText && strings.TrimSpace(b.ContentHTML) != "" && m.Pages != nil {
		if md := strings.TrimSpace(m.Pages.HTMLToMarkdown(b.ContentHTML, in.URL)); md != "" {
			in.Content = md
			in.Meta["format"] = "markdown"
		}
	}
	if b.FetchMeta && in.URL != "" {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		if meta, err := m.fetchMeta(ctx, in.URL); err == nil {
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
		writeErr(w, err)
		return
	}
	resp := map[string]any{"existed": existed}
	if !existed && b.Snapshot && it.URL != "" && m.Pages != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		body, err := m.snapshotBody(ctx, it.URL, b.PageHTML, b.ExtractedHTML)
		cancel()
		if err == nil {
			err = m.st.SaveCollectSnapshot(it.ID, body)
		}
		if err == nil {
			m.localizeSnapshotAsync(it.ID, it.URL)
		} else {
			// The item itself is saved; tell the user the page body is not.
			resp["snapshot_error"] = err.Error()
		}
		if fresh, err := m.st.GetCollectItem(it.ID); err == nil {
			it = fresh
		}
	}
	if b.RemoveLater && laterArticle != "" && m.RSS != nil {
		_ = m.RSS.ClearLater(laterArticle)
	}
	if !existed {
		m.changed("收藏: " + it.Title)
		m.kickWorker()
	}
	resp["item"] = it
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (m *Module) handleUpdate(w http.ResponseWriter, r *http.Request) {
	var p CollectItemPatch
	if err := decode(w, r, &p); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	it, err := m.st.UpdateCollectItem(chi.URLParam(r, "id"), p)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("更新收藏: " + it.Title)
	httpx.WriteJSON(w, http.StatusOK, it)
}

func (m *Module) handleDelete(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteCollectItem(chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("收藏移入回收站")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleBatch(w http.ResponseWriter, r *http.Request) {
	var b CollectBatch
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	n, err := m.st.BatchCollect(b)
	if n > 0 || err == nil {
		// Items changed before a failure are saved: open pages must refresh either way.
		m.changed(fmt.Sprintf("批量操作 %d 条收藏", n))
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"changed": n})
}

// handleMergeInto merges note and tags of item {id} into target and deletes {id} (duplicate resolution).
func (m *Module) handleMergeInto(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Target string `json:"target"`
	}
	if err := decode(w, r, &b); err != nil || b.Target == "" {
		writeErr(w, fmt.Errorf("%w: 需要目标收藏", errBadRequest))
		return
	}
	if b.Target == chi.URLParam(r, "id") {
		writeErr(w, fmt.Errorf("%w: 不能合并到自身", errBadRequest))
		return
	}
	src, err := m.st.GetCollectItem(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	dst, err := m.st.GetCollectItem(b.Target)
	if err != nil {
		writeErr(w, err)
		return
	}
	it, err := mergeInto(m.st, dst, src.Note, src.TagIDs)
	if err != nil {
		writeErr(w, err)
		return
	}
	if err := m.moveAttachments(src, dst); err != nil {
		writeErr(w, err)
		return
	}
	if err := m.st.DeleteCollectItem(src.ID); err != nil {
		writeErr(w, err)
		return
	}
	if fresh, err := m.st.GetCollectItem(dst.ID); err == nil {
		it = fresh
	}
	m.changed("合并收藏: " + it.Title)
	httpx.WriteJSON(w, http.StatusOK, it)
}

// moveAttachments carries what mergeInto does not: the web snapshot (when dst has none) and the links
// to notes made from src.
func (m *Module) moveAttachments(src, dst *CollectItem) error {
	if src.HasSnapshot && !dst.HasSnapshot {
		body, err := m.st.GetCollectSnapshot(src.ID)
		if err != nil {
			return err
		}
		if err := m.st.SaveCollectSnapshot(dst.ID, body); err != nil {
			return err
		}
	}
	for _, l := range src.NoteLinks {
		if l.Kind != CollectLinkDerived {
			continue
		}
		if err := m.st.AddCollectDerivedNote(dst.ID, l.NoteID); err != nil {
			return err
		}
	}
	return nil
}

func mergeInto(st *Store, dst *CollectItem, note string, tagIDs []string) (*CollectItem, error) {
	p := CollectItemPatch{}
	note = strings.TrimSpace(note)
	if note != "" && !strings.Contains(dst.Note, note) {
		merged := strings.TrimSpace(dst.Note + "\n" + note)
		p.Note = &merged
	}
	all := append(append([]string{}, dst.TagIDs...), tagIDs...)
	p.TagIDs = &all
	return st.UpdateCollectItem(dst.ID, p)
}

func (m *Module) handleCounts(w http.ResponseWriter, _ *http.Request) {
	c, err := m.st.CountCollect()
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, c)
}

// handleReview returns one older item chosen deterministically per day ("随机回顾"). shuffle=1 picks
// another one at random, never the item named by exclude (unless it is the only candidate).
func (m *Module) handleReview(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	// The cutoff moves once a day so the daily pick does not change while the day goes on.
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	ids, err := m.st.CollectReviewIDs(today.AddDate(0, 0, -14))
	if err != nil {
		writeErr(w, err)
		return
	}
	seed, _ := strconv.ParseUint(now.Format("20060102"), 10, 64)
	if r.URL.Query().Get("shuffle") == "1" {
		seed = uint64(now.UnixNano())
		if exclude := r.URL.Query().Get("exclude"); len(ids) > 1 {
			ids = slices.DeleteFunc(ids, func(id string) bool { return id == exclude })
		}
	}
	if len(ids) == 0 {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"item": nil})
		return
	}
	rng := rand.New(rand.NewPCG(seed, 0x9e3779b97f4a7c15))
	it, err := m.st.GetCollectItem(ids[rng.IntN(len(ids))])
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"item": it})
}

func (m *Module) handleLookup(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if u := q.Get("url"); u != "" {
		items, err := m.st.FindCollectByURL(u)
		if err != nil {
			writeErr(w, err)
			return
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
		return
	}
	src := q.Get("source")
	found, err := m.st.LookupCollectSources([]string{src})
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"id": found[src]})
}

func (m *Module) handleLookupBatch(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Sources []string `json:"sources"`
	}
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	found, err := m.st.LookupCollectSources(b.Sources)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"found": found})
}

// ---------------------------------------------------------------- RSS bridge

// handleLookupRSS maps local RSS article IDs to their collect item IDs (for the reader's buttons).
func (m *Module) handleLookupRSS(w http.ResponseWriter, r *http.Request) {
	var b struct {
		ArticleIDs []string `json:"article_ids"`
	}
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	if m.RSS == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"found": map[string]string{}})
		return
	}
	srcByArticle := map[string]string{}
	var sources []string
	for _, aid := range b.ArticleIDs {
		if src, err := m.RSS.ArticleSource(aid); err == nil {
			srcByArticle[aid] = src
			sources = append(sources, src)
		}
	}
	found, err := m.st.LookupCollectSources(sources)
	if err != nil {
		writeErr(w, err)
		return
	}
	out := map[string]string{}
	for aid, src := range srcByArticle {
		if id := found[src]; id != "" {
			out[aid] = id
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"found": out})
}

// handleItemRSSArticle returns the local RSS article an rss:* item was collected from, so the UI can
// open it in the reader instead of the original page. 404 when this device does not have the article.
func (m *Module) handleItemRSSArticle(w http.ResponseWriter, r *http.Request) {
	if m.RSS == nil {
		writeErr(w, ErrNotFound)
		return
	}
	it, err := m.st.GetCollectItem(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	aid, err := m.RSS.ArticleForSource(it.Source, it.URL, it.Title)
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"article_id": aid})
}

// handleFromRSS collects an RSS article (deterministic ID, snapshot of its body).
func (m *Module) handleFromRSS(w http.ResponseWriter, r *http.Request) {
	if m.RSS == nil {
		writeErr(w, module.ErrModuleDisabled)
		return
	}
	var b struct {
		Note        string   `json:"note"`
		Tags        []string `json:"tags"`
		RemoveLater bool     `json:"remove_later"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&b)
	aid := chi.URLParam(r, "articleID")
	in, body, err := m.RSS.ArticleCollect(aid)
	if err != nil {
		writeErr(w, err)
		return
	}
	in.Note, in.Tags = b.Note, b.Tags
	it, existed, err := m.st.CreateCollectItem(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !existed && body != "" && len(body) <= CollectSnapshotMaxBytes {
		_ = m.st.SaveCollectSnapshot(it.ID, body)
		it, _ = m.st.GetCollectItem(it.ID)
	}
	if b.RemoveLater {
		_ = m.RSS.ClearLater(aid)
	}
	if !existed {
		m.changed("收藏文章: " + it.Title)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"item": it, "existed": existed})
}

// handleFromRSSExcerpt collects a selected passage from an RSS article as a text excerpt.
// Each excerpt gets its own UUID so one article can yield multiple excerpts without colliding with
// collecting the whole article.
func (m *Module) handleFromRSSExcerpt(w http.ResponseWriter, r *http.Request) {
	if m.RSS == nil {
		writeErr(w, module.ErrModuleDisabled)
		return
	}
	var b struct {
		Content string   `json:"content"`
		Note    string   `json:"note"`
		Tags    []string `json:"tags"`
	}
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	aid := chi.URLParam(r, "articleID")
	in, err := m.RSS.ArticleExcerptCollect(aid, b.Content)
	if err != nil {
		writeErr(w, err)
		return
	}
	in.Note, in.Tags = b.Note, b.Tags
	it, existed, err := m.st.CreateCollectItem(in)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !existed {
		m.changed("收藏摘抄: " + it.Title)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"item": it, "existed": existed})
}

// ---------------------------------------------------------------- snapshot / meta / note

func (m *Module) handleGetSnapshot(w http.ResponseWriter, r *http.Request) {
	body, err := m.st.GetCollectSnapshot(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"html": m.resolveSnapshotImages(r.Context(), body)})
}

func (m *Module) handleSaveSnapshot(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	it, err := m.st.GetCollectItem(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if it.URL == "" || m.Pages == nil {
		writeErr(w, fmt.Errorf("%w: 这条收藏没有可保存的网页", errBadRequest))
		return
	}
	// Optional {"page_html": "...", "extracted_html": "..."}: the page as captured by the browser
	// extension, and the body its site extractor pulled out.
	var in struct {
		PageHTML      string `json:"page_html"`
		ExtractedHTML string `json:"extracted_html"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2*maxPageHTML+(1<<16))).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
			return
		}
	}
	if in.PageHTML == "" && in.ExtractedHTML == "" {
		if err := m.checkFetchable(r.Context(), it.URL); err != nil {
			writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
	defer cancel()
	body, err := m.snapshotBody(ctx, it.URL, in.PageHTML, in.ExtractedHTML)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	if err := m.st.SaveCollectSnapshot(id, body); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("保存网页快照")
	m.localizeSnapshotAsync(id, it.URL)
	out, _ := m.st.GetCollectItem(id)
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleDeleteSnapshot(w http.ResponseWriter, r *http.Request) {
	if err := m.st.SaveCollectSnapshot(chi.URLParam(r, "id"), ""); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("删除网页快照")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleRefreshMeta(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	it, err := m.st.GetCollectItem(id)
	if err != nil {
		writeErr(w, err)
		return
	}
	if it.URL == "" {
		writeErr(w, fmt.Errorf("%w: 这条收藏没有链接", errBadRequest))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	meta, err := m.fetchMeta(ctx, it.URL)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	merge := map[string]any{}
	for k, v := range meta.metaMap() {
		merge[k] = v
	}
	p := CollectItemPatch{MetaMerge: merge}
	if (it.Title == "" || it.Title == it.URL) && meta.Title != "" {
		p.Title = &meta.Title
	}
	out, err := m.st.UpdateCollectItem(id, p)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("更新收藏元数据")
	httpx.WriteJSON(w, http.StatusOK, out)
}

func (m *Module) handleFetchMeta(w http.ResponseWriter, r *http.Request) {
	var b struct {
		URL string `json:"url"`
	}
	if err := decode(w, r, &b); err != nil || strings.TrimSpace(b.URL) == "" {
		writeErr(w, fmt.Errorf("%w: 需要链接", errBadRequest))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	meta, err := m.fetchMeta(ctx, b.URL)
	dups := linkDuplicates(m.st, b.URL)
	resp := map[string]any{"kind": DetectKind(b.URL), "duplicates": dups}
	if err == nil {
		resp["title"] = meta.Title
		resp["meta"] = meta.metaMap()
	} else {
		resp["error"] = err.Error()
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// handleToNote creates a note from an item and records a derived link.
func (m *Module) handleToNote(w http.ResponseWriter, r *http.Request) {
	if m.Broker == nil {
		writeErr(w, module.ErrModuleDisabled)
		return
	}
	var b struct {
		ParentID string `json:"parent_id"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&b)
	it, err := m.st.GetCollectItem(chi.URLParam(r, "id"))
	if err != nil {
		writeErr(w, err)
		return
	}
	title := it.Title
	if title == "" {
		title = "收藏笔记"
	}
	md := NoteMarkdown(it)
	if body := m.snapshotMarkdown(it.ID); body != "" {
		md = strings.TrimRight(md, "\n") + "\n\n## 正文\n\n" + body + "\n"
	}
	n, err := m.createNote(r.Context(), b.ParentID, title, md)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.st.RebuildCollectNoteEmbeds(n.ID, n.Content)
	if err := m.st.AddCollectDerivedNote(it.ID, n.ID); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("收藏转为笔记: " + title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"note": n})
}

// NoteMarkdown renders the note template for an item.
func NoteMarkdown(it *CollectItem) string {
	var b strings.Builder
	body := strings.TrimSpace(it.Content)
	if body != "" {
		for _, line := range strings.Split(body, "\n") {
			b.WriteString("> " + line + "\n")
		}
		b.WriteString("\n")
	}
	switch {
	case it.URL != "":
		label := it.Title
		if label == "" {
			label = it.URL
		}
		fmt.Fprintf(&b, "来源：[%s](%s)\n\n", escapeMDLink(label), it.URL)
	case it.SourceLabel != "":
		fmt.Fprintf(&b, "来源：%s\n\n", it.SourceLabel)
	}
	fmt.Fprintf(&b, "<div data-collect=\"%s\"></div>\n\n", html.EscapeString(it.ID))
	if note := strings.TrimSpace(it.Note); note != "" {
		b.WriteString(note + "\n")
	}
	return b.String()
}

func escapeMDLink(s string) string {
	return strings.NewReplacer("[", "\\[", "]", "\\]").Replace(s)
}

// GetCollectForRender resolves an item for published notes (static card; no file content or player).
func (m *Module) GetCollectForRender(id string) (title, url, kind, note, content, source string, ok bool) {
	it, err := m.st.GetCollectItem(id)
	if err != nil {
		return "", "", "", "", "", "", false
	}
	return it.Title, it.URL, it.Kind, it.Note, it.Content, it.SourceLabel, true
}

// ---------------------------------------------------------------- tags

func (m *Module) handleTags(w http.ResponseWriter, _ *http.Request) {
	tags, err := m.st.ListCollectTags()
	if err != nil {
		writeErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, tags)
}

func (m *Module) handleCreateTag(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Name  string `json:"name"`
		Color string `json:"color"`
	}
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	t, err := m.st.CreateCollectTag(b.Name, b.Color)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("新建收藏标签: " + t.Name)
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (m *Module) handleUpdateTag(w http.ResponseWriter, r *http.Request) {
	var p CollectTagPatch
	if err := decode(w, r, &p); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	id := chi.URLParam(r, "id")
	t, err := m.st.UpdateCollectTag(id, p)
	if errors.Is(err, ErrCollectTagTaken) && p.Name != nil {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{
			"error": "已有同名标签", "merge_into": CollectTagID(*p.Name),
		})
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("更新收藏标签: " + t.Name)
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (m *Module) handleDeleteTag(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteCollectTag(chi.URLParam(r, "id")); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("删除收藏标签")
	w.WriteHeader(http.StatusNoContent)
}

func (m *Module) handleMergeTag(w http.ResponseWriter, r *http.Request) {
	var b struct {
		Into string `json:"into"`
	}
	if err := decode(w, r, &b); err != nil || b.Into == "" {
		writeErr(w, fmt.Errorf("%w: 需要目标标签", errBadRequest))
		return
	}
	t, err := m.st.MergeCollectTag(chi.URLParam(r, "id"), b.Into)
	if err != nil {
		writeErr(w, err)
		return
	}
	m.changed("合并收藏标签")
	httpx.WriteJSON(w, http.StatusOK, t)
}

func (m *Module) handleReorderTags(w http.ResponseWriter, r *http.Request) {
	var b struct {
		IDs []string `json:"ids"`
	}
	if err := decode(w, r, &b); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	if err := m.st.ReorderCollectTags(b.IDs); err != nil {
		writeErr(w, err)
		return
	}
	m.changed("调整收藏标签顺序")
	w.WriteHeader(http.StatusNoContent)
}

// ---------------------------------------------------------------- settings (machine-local)

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, m.settingsView(r.Context()))
}

func (m *Module) settingsView(ctx context.Context) map[string]any {
	c := m.st.GetCollectLocalSettings()
	channel := ""
	if m.Blobs == nil {
		channel = "未启用同步引擎"
	} else if _, err := m.Blobs.OpenBlobStore(ctx); err != nil {
		channel = err.Error()
	}
	return map[string]any{"settings": c, "sync_available": channel == "", "sync_unavailable_reason": channel}
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var c CollectLocalSettings
	if err := decode(w, r, &c); err != nil {
		writeErr(w, fmt.Errorf("%w: %v", errBadRequest, err))
		return
	}
	if c.SyncFiles {
		if m.Blobs == nil {
			writeErr(w, fmt.Errorf("%w: 需要先配置多端同步", errBadRequest))
			return
		}
		if _, err := m.Blobs.OpenBlobStore(r.Context()); err != nil {
			writeErr(w, fmt.Errorf("%w: 需要先配置并启用多端同步（%v）", errBadRequest, err))
			return
		}
	}
	if _, err := m.st.SaveCollectLocalSettings(c); err != nil {
		writeErr(w, err)
		return
	}
	m.kickWorker()
	httpx.WriteJSON(w, http.StatusOK, m.settingsView(r.Context()))
}

// linkDuplicates returns the non-excerpt items already saved for url (normalized).
func linkDuplicates(st *Store, url string) []CollectItem {
	all, _ := st.FindCollectByURL(url)
	out := []CollectItem{}
	for _, it := range all {
		if it.Kind != "text" && it.FileSHA256 == "" {
			out = append(out, it)
		}
	}
	return out
}

// handleExtensionZip serves the bundled browser extension for "load unpacked" installs.
func (m *Module) handleExtensionZip(w http.ResponseWriter, _ *http.Request) {
	if m.WriteExtensionZip == nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未配置浏览器扩展安装包"))
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="dashbord-extension.zip"`)
	if err := m.WriteExtensionZip(w); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
	}
}

// usableExtracted reports whether an extension-extracted body has enough content to keep.
func usableExtracted(body string) bool {
	if strings.Contains(body, "<img") || strings.Contains(body, "<video") {
		return true
	}
	return len([]rune(strings.TrimSpace(stripTagsRe.ReplaceAllString(body, " ")))) >= minExtractedRunes
}

var stripTagsRe = regexp.MustCompile(`<[^>]*>`)
