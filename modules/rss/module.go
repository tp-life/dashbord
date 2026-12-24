// Package rss is the "阅读" module: RSS / Atom subscriptions, the curated Qiaomu channels and a
// bundled discovery catalogue. Feeds are fetched in the background into SQLite; summary-only
// articles are completed from their web page when opened.
package rss

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"

	bookscontract "dashbord/modules/books/contract"
	collectcontract "dashbord/modules/collect/contract"
	notescontract "dashbord/modules/notes/contract"
)

const (
	tickEvery      = time.Minute
	firstRoundIn   = 20 * time.Second
	fetchWorkers   = 4
	maxBackoff     = 6 * time.Hour
	pruneEvery     = 6 * time.Hour
	indexBatch     = 50
	qiaomuPageSize = 40
)

// Module implements module.Module and module.Summarizer.
type Module struct {
	st     *Store
	Events *events.Bus
	// AI generates translations, summaries and companion answers (nil disables them).
	AI LLMStreamer
	// Broker is the capability bus: articles are saved as notes through notes.create.v1 (the
	// "save as note" action is unavailable while notes is off); collect items and files come from
	// collect.get_item.v1 / collect.local_file.v1 and book highlights from books.highlights.v1.
	Broker *broker.Broker
	// Tokens verifies inbound push webhook bearer tokens (optional host bridge).
	Tokens TokenVerifier
	// ProxyResolver returns proxyd's mixed HTTP/SOCKS5 address ("host:port") when enabled.
	ProxyResolver func(ctx context.Context) (string, error)
	// PublicOnly, when returning true, blocks loopback/private/metadata outbound fetches (server mode).
	PublicOnly func() bool
	client     *http.Client
	qiaomu     *qiaomuClient

	// Optional endpoint override for tests (default to official origin when empty).
	youtubeBaseURL string

	mu       sync.Mutex
	inflight map[string]chan struct{} // feed id → closed when its fetch finishes
	cfg      RSSSettings
	cfgAt    time.Time

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
}

// New creates the rss module backed by the host kernel's *wbstore.Store.
func New(wb *wbstore.Store) *Module {
	return NewWithStore(NewStore(wb))
}

// NewWithStore creates the rss module using a pre-configured *Store.
func NewWithStore(st *Store) *Module {
	m := &Module{st: st, client: newClient(), inflight: map[string]chan struct{}{}}
	m.qiaomu = &qiaomuClient{m: m}
	return m
}

// Store returns the rss module's store.
func (m *Module) Store() *Store { return m.st }

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the rss module's multi-device sync adapter.
func (m *Module) SyncAdapter() syncer.Adapter { return NewRSSAdapter(m.st) }

func (m *Module) ID() string { return "rss" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ID: m.ID(), Title: "阅读", Description: "RSS 订阅与乔木精选", Kind: module.KindBuiltin, Enabled: true, State: "ok",
		Consumes: []module.ConsumedCapability{
			{ID: notescontract.CreateV1.ID, Optional: true},
			{ID: collectcontract.GetItemV1.ID, Optional: true},
			{ID: collectcontract.LocalFileV1.ID, Optional: true},
			{ID: collectcontract.RSSSourcesV1.ID, Optional: true},
			{ID: bookscontract.HighlightsV1.ID, Optional: true},
		},
	}
}

// settings returns the reader settings (cached briefly; refreshed on save).
func (m *Module) settings() RSSSettings {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cfgAt.IsZero() || time.Since(m.cfgAt) > time.Minute {
		cfg, err := m.st.GetRSSSettings()
		if err != nil {
			log.Printf("[rss] 读取设置失败: %v", err)
		}
		m.cfg, m.cfgAt = cfg, time.Now()
	}
	return m.cfg
}

func (m *Module) setSettings(cfg RSSSettings) {
	m.mu.Lock()
	m.cfg, m.cfgAt = cfg, time.Now()
	m.mu.Unlock()
}

func (m *Module) proxyURL(ctx context.Context) (*url.URL, string) {
	if m.ProxyResolver == nil {
		return nil, ""
	}
	addr, err := m.ProxyResolver(ctx)
	if err != nil {
		return nil, ""
	}
	addr = strings.TrimSpace(addr)
	if addr == "" {
		return nil, ""
	}
	raw := addr
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	pu, err := url.Parse(raw)
	if err != nil || pu.Host == "" {
		return nil, ""
	}
	return pu, pu.String()
}

func (m *Module) httpClientFor(ctx context.Context, useProxy bool) *http.Client {
	base := m.client
	if base == nil {
		base = newClient()
	}
	pubOnly := m.PublicOnly != nil && m.PublicOnly()
	var pu *url.URL
	if useProxy {
		pu, _ = m.proxyURL(ctx)
	}
	if pu == nil && !pubOnly {
		return base
	}
	var tr *http.Transport
	if baseTr, ok := base.Transport.(*http.Transport); ok && baseTr != nil {
		tr = baseTr.Clone()
	} else {
		tr = &http.Transport{MaxIdleConnsPerHost: 8}
	}
	if pu != nil {
		tr.Proxy = http.ProxyURL(pu)
	} else if pubOnly {
		tr.Proxy = nil
		tr.DialContext = (&net.Dialer{
			Timeout:   10 * time.Second,
			KeepAlive: 30 * time.Second,
			Control:   httpx.PublicOnlyControl(nil),
		}).DialContext
	}
	c := *base
	c.Transport = tr
	return &c
}

func shouldUseProxyForURL(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "youtube.com" || strings.HasSuffix(host, ".youtube.com") ||
		host == "youtu.be" ||
		host == "youtube-nocookie.com" || strings.HasSuffix(host, ".youtube-nocookie.com") ||
		host == "rsshub.app" || strings.HasSuffix(host, ".rsshub.app")
}

// Start runs the fetch loop until Stop/Close. Idempotent and safe to restart.
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.stopMu.Unlock()
	go func() {
		defer close(done)
		first := time.NewTimer(firstRoundIn)
		defer first.Stop()
		select {
		case <-stop:
			return
		case <-first.C:
		}
		t := time.NewTicker(tickEvery)
		defer t.Stop()
		lastPrune := time.Time{}
		for {
			m.fetchDue()
			m.indexBodies(stop)
			if time.Since(lastPrune) > pruneEvery {
				m.prune()
				lastPrune = time.Now()
			}
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
}

// Stop halts the background fetch loop; Start may be called again later.
func (m *Module) Stop() {
	m.stopMu.Lock()
	stop, done := m.stop, m.done
	m.stop, m.done = nil, nil
	m.stopMu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

func (m *Module) ctx() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	m.stopMu.Lock()
	stop := m.stop
	m.stopMu.Unlock()
	if stop != nil {
		go func() {
			select {
			case <-stop:
				cancel()
			case <-ctx.Done():
			}
		}()
	}
	return ctx, cancel
}

func (m *Module) prune() {
	days := m.settings().RetentionDays
	if n, err := m.st.PruneRSS(time.Duration(days) * 24 * time.Hour); err != nil {
		log.Printf("[rss] 清理文章失败: %v", err)
	} else if n > 0 {
		log.Printf("[rss] 已清理 %d 篇旧文章", n)
		m.changed(fmt.Sprintf("已清理 %d 篇旧文章", n))
	}
}

// filterByRetention drops feed entries whose publish timestamp is already older than retention,
// preventing articles deleted by PruneRSS from being re-inserted on subsequent refreshes.
// The newest `keep` entries stay whatever their age.
func filterByRetention(list []RSSArticle, retention time.Duration, keep int) []RSSArticle {
	if retention <= 0 || len(list) == 0 {
		return list
	}
	cutoff := time.Now().UTC().Add(-retention)
	if keep > 0 {
		list = slices.Clone(list)
		at := func(a RSSArticle) time.Time {
			if a.PublishedAt == nil {
				return time.Now()
			}
			return *a.PublishedAt
		}
		slices.SortStableFunc(list, func(a, b RSSArticle) int { return at(b).Compare(at(a)) })
	}
	out := make([]RSSArticle, 0, len(list))
	for i, a := range list {
		if i >= keep && a.PublishedAt != nil && a.PublishedAt.UTC().Before(cutoff) {
			continue
		}
		out = append(out, a)
	}
	return out
}

// fetchDue fetches every feed whose next fetch time has come.
func (m *Module) fetchDue() {
	feeds, err := m.st.ListRSSFeeds()
	if err != nil {
		log.Printf("[rss] 读取订阅失败: %v", err)
		return
	}
	now := time.Now()
	var due []RSSFeed
	for _, f := range feeds {
		if f.Kind == FeedKindPush || f.Kind == FeedKindVideoInbox {
			continue // nothing to fetch; would otherwise announce a refresh every tick
		}
		if f.NextFetchAt == nil || !f.NextFetchAt.After(now) {
			due = append(due, f)
		}
	}
	if len(due) == 0 {
		return
	}
	ctx, cancel := m.ctx()
	defer cancel()
	m.fetchMany(ctx, due)
}

// fetchMany fetches feeds with a few workers and announces the change once.
func (m *Module) fetchMany(ctx context.Context, feeds []RSSFeed) (added int, failed int) {
	var wg sync.WaitGroup
	var mu sync.Mutex
	sem := make(chan struct{}, fetchWorkers)
	for i := range feeds {
		f := feeds[i]
		wg.Add(1)
		sem <- struct{}{}
		go func() {
			defer wg.Done()
			defer func() { <-sem }()
			n, err := m.fetchFeed(ctx, &f)
			mu.Lock()
			added += n
			if err != nil {
				failed++
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	m.changed(fmt.Sprintf("已刷新 %d 个订阅，新文章 %d 篇", len(feeds), added))
	return added, failed
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeRSSChanged, Source: m.ID(), Summary: summary})
	}
}

// firstFetchKeep is how many entries a feed's first fetch keeps regardless of the retention.
const firstFetchKeep = 20

// indexBodies brings the full-text index up to date, in small batches so the cache stays available.
func (m *Module) indexBodies(stop <-chan struct{}) {
	for {
		n, err := m.st.IndexRSSBodies(indexBatch, searchText)
		if err != nil {
			log.Printf("[rss] 更新正文索引失败: %v", err)
		}
		if err != nil || n < indexBatch {
			return
		}
		select {
		case <-stop:
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func backoff(errCount int, interval time.Duration) time.Duration {
	d := interval
	for i := 0; i < errCount && d < maxBackoff; i++ {
		d *= 2
	}
	return min(d, maxBackoff)
}

// fetchFeed fetches one feed (waiting for a fetch already in progress instead of starting
// another) and stores new articles. It returns the number of new articles.
func (m *Module) fetchFeed(ctx context.Context, f *RSSFeed) (int, error) {
	m.mu.Lock()
	if ch, ok := m.inflight[f.ID]; ok {
		m.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
		}
		return 0, nil
	}
	ch := make(chan struct{})
	m.inflight[f.ID] = ch
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.inflight, f.ID)
		m.mu.Unlock()
		close(ch)
	}()

	cfg := m.settings()
	interval := time.Duration(cfg.RefreshMinutes) * time.Minute
	retention := time.Duration(cfg.RetentionDays) * 24 * time.Hour
	res := RSSFetchResult{ETag: f.ETag, LastModified: f.LastModified}
	var list []RSSArticle
	var err error
	switch f.Kind {
	case FeedKindPush:
		// Written by external programs through /api/inbound; nothing to fetch.
		return 0, nil
	case FeedKindVideoInbox, FeedKindBilibili:
		// Legacy Bilibili video feeds are no longer fetched; users can remove them from their list.
		return 0, nil
	case FeedKindQiaomu:
		list, err = m.qiaomu.Entries(ctx, f.URL, qiaomuPageSize)
		if err == nil && f.Title == "" {
			if s, e := m.qiaomu.Source(ctx, f.URL); e == nil {
				res.Title, res.SiteURL = s.Name, s.SiteURL
			}
		}
	default:
		var body []byte
		var resp *http.Response
		useProxy := f.Kind == FeedKindYouTube || shouldUseProxyForURL(f.URL)
		client := m.httpClientFor(ctx, useProxy)
		body, resp, err = get(ctx, client, f.URL, f.ETag, f.LastModified, feedAccept, maxFeedBytes)
		if errors.Is(err, errNotModified) {
			err = nil
			break
		}
		if err == nil {
			res.ETag, res.LastModified = resp.Header.Get("ETag"), resp.Header.Get("Last-Modified")
			var pf *parsedFeed
			if pf, err = parseFeed(body, f.URL); err == nil {
				enrichVideoArticles(pf.Articles)
				list, res.Title, res.SiteURL = pf.Articles, pf.Title, pf.SiteURL
			}
		}
	}
	if ctx.Err() != nil {
		return 0, ctx.Err()
	}
	var added []RSSArticle
	if err == nil && len(list) > 0 {
		// A rarely updated blog may have nothing within the retention: a new subscription still shows
		// its latest entries. Only on the first fetch, or pruned articles would keep coming back.
		keep := 0
		if f.LastFetchedAt == nil {
			keep = firstFetchKeep
		}
		if filtered := filterByRetention(list, retention, keep); len(filtered) > 0 {
			added, err = m.storeArticles(f.ID, filtered)
		}
	}
	if err != nil {
		res.Err = err
		res.Next = time.Now().Add(backoff(f.ErrorCount+1, interval))
	} else {
		res.Next = time.Now().Add(interval)
	}
	if e := m.st.RecordRSSFetch(f.ID, res); e != nil {
		log.Printf("[rss] 记录抓取结果失败: %v", e)
	}
	return len(added), err
}

// Summary implements module.Summarizer.
func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	c, err := m.st.RSSCounts()
	if err != nil {
		return module.Summary{}, err
	}
	s := module.Summary{State: module.ToneOK, Alerts: []module.Alert{}}
	switch {
	case c.Feeds == 0:
		s.State = module.ToneMuted
		s.Headline = "还没有订阅"
	case c.Unread == 0:
		s.Headline = "全部读完了"
	default:
		s.Headline = fmt.Sprintf("%d 篇未读", c.Unread)
	}
	failedTone := module.Tone("")
	if c.Failed > 0 {
		failedTone = module.ToneWarn
		s.Alerts = append(s.Alerts, module.Alert{
			ID: "rss.failed", Severity: module.ToneWarn,
			Title:  fmt.Sprintf("%d 个订阅抓取失败", c.Failed),
			Detail: "打开订阅管理查看错误原因",
			Link:   &module.Link{Module: m.ID(), Tab: "feeds"},
		})
	}
	s.Metrics = []module.Metric{
		{Key: "unread", Label: "未读", Value: strconv.Itoa(c.Unread)},
		{Key: "feeds", Label: "订阅", Value: strconv.Itoa(c.Feeds)},
		{Key: "starred", Label: "收藏", Value: strconv.Itoa(c.Starred)},
		{Key: "failed", Label: "抓取失败", Value: strconv.Itoa(c.Failed), Tone: failedTone},
	}
	return s, nil
}
