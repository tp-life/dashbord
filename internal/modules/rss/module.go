// Package rss is the "阅读" module: RSS / Atom subscriptions, the curated Qiaomu channels and a
// bundled discovery catalogue. Feeds are fetched in the background into SQLite; summary-only
// articles are completed from their web page when opened.
package rss

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/events"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

const (
	tickEvery      = time.Minute
	firstRoundIn   = 20 * time.Second
	fetchWorkers   = 4
	maxBackoff     = 6 * time.Hour
	pruneEvery     = 6 * time.Hour
	qiaomuPageSize = 40
)

// Module implements module.Module and module.Summarizer.
type Module struct {
	st     *store.Store
	Events *events.Bus
	// AI generates translations, summaries and companion answers (nil disables them).
	AI *ai.Service
	// Notes receives articles saved as notes (nil disables it).
	Notes NoteSink
	// ProxyResolver returns proxyd's mixed HTTP/SOCKS5 address ("host:port") when enabled.
	ProxyResolver func(ctx context.Context) (string, error)
	client        *http.Client
	qiaomu        *qiaomuClient

	// Optional endpoint overrides for tests (default to official origins when empty).
	youtubeBaseURL string
	biliAPIBaseURL string
	biliWebBaseURL string
	rsshubBaseURL  string

	biliMu      sync.Mutex
	biliMixin   string
	biliCookie  string
	biliSessAt  time.Time

	mu       sync.Mutex
	inflight map[string]chan struct{} // feed id → closed when its fetch finishes
	cfg      store.RSSSettings
	cfgAt    time.Time

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
}

// New creates the module; call Start to run background fetching.
func New(st *store.Store) *Module {
	m := &Module{st: st, client: newClient(), inflight: map[string]chan struct{}{}}
	m.qiaomu = &qiaomuClient{m: m}
	return m
}

func (m *Module) ID() string { return "rss" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "阅读", Description: "RSS 订阅与乔木精选", Kind: module.KindBuiltin, Enabled: true, State: "ok"}
}

// settings returns the reader settings (cached briefly; refreshed on save).
func (m *Module) settings() store.RSSSettings {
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

func (m *Module) setSettings(cfg store.RSSSettings) {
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
	if !useProxy {
		return base
	}
	pu, _ := m.proxyURL(ctx)
	if pu == nil {
		return base
	}
	var tr *http.Transport
	if baseTr, ok := base.Transport.(*http.Transport); ok && baseTr != nil {
		tr = baseTr.Clone()
	} else {
		tr = &http.Transport{MaxIdleConnsPerHost: 8}
	}
	tr.Proxy = http.ProxyURL(pu)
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
func filterByRetention(list []store.RSSArticle, retention time.Duration) []store.RSSArticle {
	if retention <= 0 || len(list) == 0 {
		return list
	}
	cutoff := time.Now().UTC().Add(-retention)
	out := make([]store.RSSArticle, 0, len(list))
	for _, a := range list {
		if a.PublishedAt != nil && a.PublishedAt.UTC().Before(cutoff) {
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
	var due []store.RSSFeed
	for _, f := range feeds {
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
func (m *Module) fetchMany(ctx context.Context, feeds []store.RSSFeed) (added int, failed int) {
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
		m.Events.Publish(events.Event{Type: events.TypeRSSChanged, Source: m.ID(), Summary: summary})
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
func (m *Module) fetchFeed(ctx context.Context, f *store.RSSFeed) (int, error) {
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
	res := store.RSSFetchResult{ETag: f.ETag, LastModified: f.LastModified}
	var list []store.RSSArticle
	var err error
	switch f.Kind {
	case store.FeedKindVideoInbox:
		return 0, nil
	case store.FeedKindQiaomu:
		list, err = m.qiaomu.Entries(ctx, f.URL, qiaomuPageSize)
		if err == nil && f.Title == "" {
			if s, e := m.qiaomu.Source(ctx, f.URL); e == nil {
				res.Title, res.SiteURL = s.Name, s.SiteURL
			}
		}
	case store.FeedKindBilibili:
		if match := biliMidRe.FindStringSubmatch(f.URL); len(match) == 2 {
			var pf *parsedFeed
			if pf, err = m.fetchBilibiliChannel(ctx, match[1]); err == nil {
				enrichVideoArticles(pf.Articles)
				list, res.Title, res.SiteURL = pf.Articles, pf.Title, pf.SiteURL
			}
			break
		}
		var body []byte
		var resp *http.Response
		client := m.httpClientFor(ctx, shouldUseProxyForURL(f.URL))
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
	default:
		var body []byte
		var resp *http.Response
		useProxy := f.Kind == store.FeedKindYouTube || shouldUseProxyForURL(f.URL)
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
	var added []store.RSSArticle
	if err == nil && len(list) > 0 {
		if filtered := filterByRetention(list, retention); len(filtered) > 0 {
			added, err = m.st.UpsertRSSArticles(f.ID, filtered)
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
