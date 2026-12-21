// Package hot implements the "热点雷达" (Hot Radar) module: multi-platform trending sampling,
// 7-day rank/heat time series, cross-platform clustering, keyword watch/block rules, and
// on-demand AI explanations.
package hot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"

	"github.com/go-chi/chi/v5"
)

const (
	firstRoundIn  = 20 * time.Second
	tickEvery     = time.Minute
	pruneEvery    = time.Hour
	sampleWorkers = 4
	fetchTimeout  = 45 * time.Second
	minInterval   = 600         // seconds; lists hardly change faster
	listStale     = 6 * 3600    // a source silent this long drops out of the rankings
	viewTTL       = time.Minute // "new" and "rising" move with the clock
	maxClusters   = 120
	aiWhyTTL      = 24 * time.Hour
	aiCommentsTTL = 6 * time.Hour
)

// NoteSink saves a hot topic cluster as a note (typically bridged to `notes.create.v1`).
type NoteSink interface {
	CreateFromMarkdown(parentID, title, md string) (any, error)
}

// TodoSink saves a hot topic as a read-later schedule todo (typically bridged to `schedule.create_todo.v1`).
type TodoSink interface {
	CreateTodo(title, desc string) (any, error)
}

// PageReader extracts readable pages (matches rss.Module), so AI can read what a topic links to.
type PageReader interface {
	ExtractPage(ctx context.Context, pageURL string) (string, error)
	HTMLToMarkdown(fragment, pageURL string) string
}

// Module implements module.Module, module.Migrator, module.Lifecycle, module.Summarizer,
// module.HomeContributor, and syncer.Provider.
type Module struct {
	st            *Store
	Events        *events.Bus
	AI            LLMStreamer
	Notes         NoteSink
	Todos         TodoSink
	Pages         PageReader
	ProxyResolver func(ctx context.Context) (string, error)

	breaker *httpx.HostBreaker

	mu        sync.Mutex
	notBefore map[string]time.Time // source or "reddit" → rate limited until
	fetching  map[string]bool

	clientMu  sync.Mutex
	direct    *http.Client
	proxied   *http.Client
	proxyAddr string

	viewMu  sync.Mutex
	viewKey string
	viewAt  time.Time
	view    []ClusterView

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
}

func New(wb *wbstore.Store) *Module {
	return NewWithStore(NewStore(wb))
}

func NewWithStore(st *Store) *Module {
	return &Module{
		st:        st,
		breaker:   httpx.NewHostBreaker(2, 5*time.Minute).WithMaxCooldown(6 * time.Hour),
		notBefore: map[string]time.Time{},
		fetching:  map[string]bool{},
		direct:    newHTTPClient(nil),
	}
}

func (m *Module) Store() *Store                  { return m.st }
func (m *Module) Migrations() []module.Migration { return Migrations() }
func (m *Module) SyncAdapter() syncer.Adapter    { return NewHotAdapter(m.st) }

func (m *Module) ID() string { return "hot" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "热点",
		Description:     "多平台热榜、趋势与 AI 解读",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
	}
}

func (m *Module) changed(summary string) {
	m.dropView()
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeHotChanged, Source: m.ID(), Summary: summary})
	}
}

// Start runs the 1-minute sampling loop and hourly cache cleanup until Stop/Close.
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
			m.sampleDue(stop)
			if time.Since(lastPrune) > pruneEvery {
				cfg, _ := m.st.GetHotSettings()
				if err := m.st.PruneHotCache(cfg.RetentionDays); err != nil {
					log.Printf("[hot] 清理缓存失败: %v", err)
				}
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

// Stop halts background sampling; Start may be called again later.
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

func newHTTPClient(proxy *url.URL) *http.Client {
	tr := &http.Transport{MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second}
	if proxy != nil {
		tr.Proxy = http.ProxyURL(proxy)
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: tr}
}

// httpClientFor returns the shared client: through proxyd for international sites while it is
// connected, direct otherwise.
func (m *Module) httpClientFor(ctx context.Context, intl bool) *http.Client {
	if !intl || m.ProxyResolver == nil {
		return m.direct
	}
	addr, err := m.ProxyResolver(ctx)
	if err != nil || addr == "" {
		return m.direct
	}
	m.clientMu.Lock()
	defer m.clientMu.Unlock()
	if m.proxied == nil || m.proxyAddr != addr {
		u, err := url.Parse("http://" + strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://"))
		if err != nil {
			return m.direct
		}
		if m.proxied != nil {
			m.proxied.CloseIdleConnections()
		}
		m.proxied, m.proxyAddr = newHTTPClient(u), addr
	}
	return m.proxied
}

// resolvedSources merges user-persisted overrides with BuiltinSources defaults.
func (m *Module) resolvedSources() []sourceView {
	saved, _ := m.st.ListHotSources()
	states, err := m.st.ListHotSourceStates()
	if err != nil {
		log.Printf("[hot] 读取数据源状态失败: %v", err)
	}
	byID := map[string]HotSourceConfig{}
	for _, s := range saved {
		byID[s.ID] = s
	}
	seen := map[string]bool{}
	var out []sourceView
	for i, b := range BuiltinSources() {
		seen[b.ID] = true
		cfg := HotSourceConfig{ID: b.ID, Enabled: b.DefaultEnabled, Sort: i}
		if ov, ok := byID[b.ID]; ok {
			cfg = ov
		}
		out = append(out, sourceView{Meta: b, Config: cfg, Health: m.breaker.Status(b.ID), State: states[b.ID]})
	}
	for _, ov := range saved {
		if seen[ov.ID] {
			continue
		}
		meta := MetaFor(ov.ID)
		out = append(out, sourceView{Meta: meta, Config: ov, Health: m.breaker.Status(ov.ID), State: states[ov.ID]})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Config.Sort != out[j].Config.Sort {
			return out[i].Config.Sort < out[j].Config.Sort
		}
		return out[i].Meta.ID < out[j].Meta.ID
	})
	return out
}

type sourceView struct {
	Meta   SourceMeta            `json:"meta"`
	Config HotSourceConfig `json:"config"`
	Health httpx.BreakerStatus   `json:"health"`
	State  HotSourceState  `json:"state"`
}

func (sv sourceView) interval() time.Duration {
	iv := sv.Config.IntervalS
	if iv <= 0 {
		iv = sv.Meta.DefaultInterval
	}
	return time.Duration(max(iv, minInterval)) * time.Second
}

// limitKey is what a rate limit applies to: all of Reddit shares one.
func limitKey(sourceID string) string {
	if strings.HasPrefix(sourceID, "reddit:") {
		return "reddit"
	}
	return sourceID
}

func (m *Module) limited(sourceID string, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return now.Before(m.notBefore[limitKey(sourceID)])
}

// dueSources picks the enabled sources to fetch now. Reddit answers about one anonymous request a
// minute, so each round takes only the subreddit that waited longest.
func (m *Module) dueSources(srcs []sourceView, now time.Time, all bool) []sourceView {
	var due []sourceView
	reddit := -1
	for _, sv := range srcs {
		id := sv.Config.ID
		if !sv.Config.Enabled || !m.breaker.Allow(id) || m.limited(id, now) {
			continue
		}
		// A minute of slack keeps a source on its rhythm when a tick fires slightly early.
		if since := now.Sub(time.Unix(sv.State.LastAttemptAt, 0)); !all && since >= 0 && since < sv.interval()-5*time.Second {
			continue
		}
		if limitKey(id) == "reddit" {
			if reddit >= 0 {
				if sv.State.LastAttemptAt < due[reddit].State.LastAttemptAt {
					due[reddit] = sv
				}
				continue
			}
			reddit = len(due)
		}
		due = append(due, sv)
	}
	return due
}

func (m *Module) sampleDue(stop <-chan struct{}) {
	due := m.dueSources(m.resolvedSources(), time.Now(), false)
	if len(due) == 0 {
		return
	}
	cfg, _ := m.st.GetHotSettings()
	ctx, cancel := context.WithTimeout(context.Background(), fetchTimeout)
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-ctx.Done():
		}
	}()
	m.fetchBatch(ctx, due, cfg.DailyHotBaseURL)
}

func (m *Module) fetchBatch(ctx context.Context, list []sourceView, dailyHotBase string) (okCount int, firstErr error) {
	if len(list) == 0 {
		return 0, nil
	}
	sem := make(chan struct{}, sampleWorkers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	for _, sv := range list {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			err := m.fetchOne(ctx, id, dailyHotBase)
			if err != nil {
				log.Printf("[hot] 抓取 %s 失败: %v", id, err)
			}
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				okCount++
			} else if firstErr == nil {
				firstErr = err
			}
		}(sv.Config.ID)
	}
	wg.Wait()
	// Failures change what the source list shows, too.
	m.changed("热榜数据已刷新")
	return okCount, firstErr
}

var errFetching = errors.New("正在抓取，请稍候")

func (m *Module) fetchOne(ctx context.Context, sourceID, dailyHotBase string) error {
	// One fetch per source at a time: a manual refresh must not double a scheduled sample.
	m.mu.Lock()
	if m.fetching[sourceID] {
		m.mu.Unlock()
		return errFetching
	}
	m.fetching[sourceID] = true
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		delete(m.fetching, sourceID)
		m.mu.Unlock()
	}()

	raw, err := m.fetchSource(ctx, sourceID, dailyHotBase)
	now := time.Now().UTC().Unix()
	items := hotItems(sourceID, raw, now)
	if err == nil && len(items) == 0 {
		err = errors.New("接口没有返回任何条目，可能已变更或需要登录")
	}
	if err != nil {
		if errors.Is(ctx.Err(), context.Canceled) {
			return err // the module is stopping; the source is not to blame
		}
		var se *statusError
		if errors.As(err, &se) && se.Code == http.StatusTooManyRequests {
			m.mu.Lock()
			m.notBefore[limitKey(sourceID)] = time.Now().Add(max(se.RetryAfter, time.Minute))
			m.mu.Unlock()
		}
		m.breaker.RecordFail(sourceID, err.Error())
		if serr := m.st.RecordHotFetchError(sourceID, now, err.Error()); serr != nil {
			log.Printf("[hot] 保存 %s 状态失败: %v", sourceID, serr)
		}
		return err
	}
	m.breaker.RecordOK(sourceID)
	if err := m.st.UpsertHotItemsAndSamples(items, now); err != nil {
		return err
	}
	return m.st.RecordHotFetchOK(sourceID, now, len(items))
}

// hotItems turns a fetched list into items sampled at ts, dropping untitled and repeated entries.
func hotItems(sourceID string, raw []RawItem, ts int64) []HotItem {
	items := make([]HotItem, 0, len(raw))
	seen := map[string]bool{}
	for i, r := range raw {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			continue
		}
		canon := CanonicalizeURL(r.URL)
		id := ItemID(sourceID, canon, title)
		if seen[id] {
			continue
		}
		seen[id] = true
		rank := r.Rank
		if rank == 0 {
			rank = i + 1
		}
		items = append(items, HotItem{
			ID: id, Source: sourceID, Title: title, URL: strings.TrimSpace(r.URL), CanonicalURL: canon,
			Desc: strings.TrimSpace(r.Desc), Extra: r.Extra,
			FirstSeen: ts, LastSeen: ts, LastRank: rank, LastHeat: r.Heat,
		})
	}
	return items
}

// onList returns the items on the current list of an enabled source that still answers.
func onList(items []HotItem, srcs []sourceView, now time.Time) []HotItem {
	okAt := map[string]int64{}
	for _, sv := range srcs {
		if sv.Config.Enabled && now.Unix()-sv.State.LastOKAt <= listStale {
			okAt[sv.Config.ID] = sv.State.LastOKAt
		}
	}
	out := make([]HotItem, 0, len(items))
	for _, it := range items {
		if at, ok := okAt[it.Source]; ok && it.LastSeen == at {
			out = append(out, it)
		}
	}
	return out
}

func (m *Module) dropView() {
	m.viewMu.Lock()
	m.view = nil
	m.viewMu.Unlock()
}

// clusters returns the current ranking. It is kept for a minute and rebuilt when samples, read marks,
// keywords or sources change; the latter two can also change through sync, so they are part of the key.
// Callers must not modify the result.
func (m *Module) clusters() ([]ClusterView, error) {
	now := time.Now()
	srcs := m.resolvedSources()
	keywords, err := m.st.ListHotKeywords()
	if err != nil {
		return nil, err
	}
	var key strings.Builder
	for _, sv := range srcs {
		if sv.Config.Enabled {
			fmt.Fprintf(&key, "%s@%d,", sv.Config.ID, sv.State.LastOKAt)
		}
	}
	for _, k := range keywords {
		key.WriteString(k.ID + ",")
	}

	m.viewMu.Lock()
	defer m.viewMu.Unlock()
	if age := now.Sub(m.viewAt); m.view != nil && m.viewKey == key.String() && age >= 0 && age < viewTTL {
		return m.view, nil
	}
	items, err := m.st.ListRecentHotItems(now.Unix() - listStale)
	if err != nil {
		return nil, err
	}
	samples, err := m.st.ListHotSamplesSince(now.Unix() - 24*3600)
	if err != nil {
		return nil, err
	}
	seen, err := m.st.ListHotSeen()
	if err != nil {
		return nil, err
	}
	merges, err := m.st.ListHotMerges()
	if err != nil {
		return nil, err
	}
	baseline := map[string]int64{}
	for _, sv := range srcs {
		baseline[sv.Config.ID] = sv.State.BaselineAt
	}
	in := clusterInput{Items: onList(items, srcs, now), Samples: samples, Keywords: keywords, Seen: seen, Merges: merges, Baseline: baseline, Now: now}
	groups := groupItems(in.Items, merges)
	if err := m.st.SetHotClusterIDs(assignClusterIDs(groups)); err != nil {
		return nil, err
	}
	m.view, m.viewKey, m.viewAt = rankClusters(groups, in), key.String(), now
	return m.view, nil
}

// clusterByID finds a topic on the lists, or rebuilds one that has dropped off from the cache.
func (m *Module) clusterByID(id string) (*ClusterView, error) {
	list, err := m.clusters()
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			c := list[i]
			return &c, nil
		}
	}
	items, err := m.st.ListHotClusterItems(id)
	if err != nil {
		return nil, err
	}
	if len(items) == 0 {
		return nil, ErrNotFound
	}
	ids := make([]string, len(items))
	for i := range items {
		ids[i] = items[i].ID
		if items[i].ClusterID != "" {
			id = items[i].ClusterID
		}
	}
	samples, err := m.st.ListHotItemSamples(ids, time.Now().Unix()-24*3600)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].ClusterID = id
	}
	out := rankClusters([][]HotItem{items}, clusterInput{Samples: samples, Now: time.Now()})
	c := out[0]
	c.OffList, c.Rising, c.IsNew, c.Persistent = true, false, false, false
	return &c, nil
}

// Summary implements module.Summarizer.
func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	clusters, err := m.clusters()
	if err != nil {
		return module.Summary{}, err
	}
	rising, matched := 0, 0
	for _, c := range clusters {
		if c.Rising {
			rising++
		}
		if len(c.MatchedKeywords) > 0 {
			matched++
		}
	}
	return module.Summary{
		ModuleID: m.ID(),
		Title:    "热点",
		Kind:     module.KindBuiltin,
		State:    module.ToneOK,
		Headline: fmt.Sprintf("%d 条上升中 · %d 条命中关键词", rising, matched),
		Metrics: []module.Metric{
			{Key: "rising", Label: "上升中", Value: fmt.Sprintf("%d", rising)},
			{Key: "matched", Label: "命中盯梢", Value: fmt.Sprintf("%d", matched)},
			{Key: "total", Label: "热点聚类", Value: fmt.Sprintf("%d", len(clusters))},
		},
		UpdatedAt: time.Now(),
	}, nil
}

// ---------------------------------------------------------------- HTTP Routes

func (m *Module) Mount(r chi.Router) {
	r.Get("/hot/aggregate", m.handleAggregate)
	r.Get("/hot/by-source", m.handleBySource)
	r.Get("/hot/cluster/{id}", m.handleCluster)
	r.Post("/hot/refresh", m.handleRefresh)
	r.Post("/hot/seen", m.handleMarkSeen)
	r.Get("/hot/search", m.handleSearch)
	r.Get("/hot/history", m.handleHistory)
	r.Post("/hot/ai/why", m.handleAIWhy)
	r.Post("/hot/ai/comments", m.handleAIComments)
	r.Get("/hot/ai/briefing", m.handleGetBriefing)
	r.Post("/hot/ai/briefing", m.handleAIBriefing)
	r.Post("/hot/ai/merge", m.handleAIMerge)
	r.Delete("/hot/ai/merge", m.handleClearMerge)
	r.Post("/hot/to-note", m.handleToNote)
	r.Post("/hot/to-todo", m.handleToTodo)

	r.Get("/hot/sources", m.handleListSources)
	r.Put("/hot/sources/{id}", m.handleUpsertSource)
	r.Delete("/hot/sources/{id}", m.handleDeleteSource)
	r.Put("/hot/sources/reorder", m.handleReorderSources)

	r.Get("/hot/keywords", m.handleListKeywords)
	r.Post("/hot/keywords", m.handleAddKeyword)
	r.Delete("/hot/keywords/{id}", m.handleDeleteKeyword)

	r.Get("/hot/settings", m.handleGetSettings)
	r.Put("/hot/settings", m.handleSaveSettings)
}

func (m *Module) handleAggregate(w http.ResponseWriter, r *http.Request) {
	cat := r.URL.Query().Get("category")
	risingOnly := r.URL.Query().Get("rising") == "1"
	matchedOnly := r.URL.Query().Get("matched") == "1"
	unseenOnly := r.URL.Query().Get("unseen") == "1"
	clusters, err := m.clusters()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := make([]ClusterView, 0, len(clusters))
	for _, c := range clusters {
		if cat == "tech" && c.Category != "tech" {
			continue
		}
		if cat == "general" && c.Category != "general" {
			continue
		}
		if risingOnly && !c.Rising {
			continue
		}
		if matchedOnly && len(c.MatchedKeywords) == 0 {
			continue
		}
		if unseenOnly && c.Seen {
			continue
		}
		out = append(out, c)
	}
	total := len(out)
	if total > maxClusters {
		out = out[:maxClusters]
	}
	// updated_at is the newest sample, not the time of this request.
	var updated int64
	var failing []string
	for _, sv := range m.resolvedSources() {
		if sv.Config.Enabled {
			updated = max(updated, sv.State.LastOKAt)
			if sv.State.LastError != "" {
				failing = append(failing, sv.Meta.Name)
			}
		}
	}
	merges, _ := m.st.ListHotMerges()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"clusters": out, "total": total, "unfiltered": len(clusters), "updated_at": updated, "failing": failing, "merged": len(merges) > 0,
	})
}

type listItem struct {
	HotItem
	Matched []string `json:"matched_keywords,omitempty"`
	Seen    bool     `json:"seen,omitempty"`
}

func (m *Module) handleBySource(w http.ResponseWriter, _ *http.Request) {
	// Building the ranking first gives every item its cluster ID, which opens the details.
	if _, err := m.clusters(); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	now := time.Now()
	srcs := m.resolvedSources()
	items, err := m.st.ListRecentHotItems(now.Unix() - listStale)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	keywords, err := m.st.ListHotKeywords()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	seen, err := m.st.ListHotSeen()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	watch, block := HotWords(keywords)
	bySrc := map[string][]listItem{}
	for _, it := range onList(items, srcs, now) {
		if len(HotMatches(it.Title, block)) == 0 {
			bySrc[it.Source] = append(bySrc[it.Source], listItem{HotItem: it, Matched: HotMatches(it.Title, watch), Seen: seen[it.ID]})
		}
	}
	type card struct {
		Source sourceView `json:"source"`
		Items  []listItem `json:"items"`
	}
	cards := make([]card, 0, len(srcs))
	for _, sv := range srcs {
		if !sv.Config.Enabled {
			continue
		}
		list := bySrc[sv.Config.ID]
		sort.SliceStable(list, func(i, j int) bool { return list[i].LastRank < list[j].LastRank })
		if len(list) > 20 {
			list = list[:20]
		}
		if list == nil {
			list = []listItem{}
		}
		cards = append(cards, card{Source: sv, Items: list})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cards": cards})
}

func (m *Module) writeClusterErr(w http.ResponseWriter, err error) {
	if errors.Is(err, ErrNotFound) {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("热点条目不存在或已过期"))
		return
	}
	httpx.WriteErr(w, http.StatusInternalServerError, err)
}

func (m *Module) handleCluster(w http.ResponseWriter, r *http.Request) {
	c, err := m.clusterByID(chi.URLParam(r, "id"))
	if err != nil {
		m.writeClusterErr(w, err)
		return
	}
	why, _ := m.st.GetHotAI(c.ID, "why", aiWhyTTL)
	var comments *HotAIEntry
	if c.HNItemID != "" {
		comments, _ = m.st.GetHotAI("hn:"+c.HNItemID, "comments", aiCommentsTTL)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cluster": c, "why": why, "comments": comments})
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	srcID := strings.TrimSpace(r.URL.Query().Get("source"))
	cfg, _ := m.st.GetHotSettings()
	srcs := m.resolvedSources()
	var targets []sourceView
	if srcID == "" {
		targets = m.dueSources(srcs, time.Now(), true)
	} else {
		for _, sv := range srcs {
			if sv.Config.ID == srcID {
				targets = append(targets, sv)
			}
		}
		if len(targets) == 0 {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("数据源不存在"))
			return
		}
		// Asking for one source retries it even while it cools down, but not against a rate limit.
		if m.limited(srcID, time.Now()) {
			httpx.WriteErr(w, http.StatusTooManyRequests, errors.New("平台限流中，请稍后再试"))
			return
		}
	}
	// Leaving the page must not turn into failures of the sources.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), fetchTimeout)
	defer cancel()
	ok, err := m.fetchBatch(ctx, targets, cfg.DailyHotBaseURL)
	if srcID != "" && err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "refreshed": ok, "total": len(targets)})
}

// handleMarkSeen marks whole topics as read: every item of the given clusters.
func (m *Module) handleMarkSeen(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil || len(in.IDs) == 0 || len(in.IDs) > 500 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误"))
		return
	}
	var items []string
	for _, id := range in.IDs {
		c, err := m.clusterByID(id)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		for _, it := range c.Items {
			items = append(items, it.ID)
		}
	}
	if err := m.st.MarkHotSeen(items...); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.dropView()
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleToNote(w http.ResponseWriter, r *http.Request) {
	if m.Notes == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("笔记模块不可用"))
		return
	}
	var in struct {
		Title     string   `json:"title"`
		URL       string   `json:"url"`
		Desc      string   `json:"desc"`
		Why       string   `json:"why"`
		Comments  string   `json:"comments"`
		Platforms []string `json:"platforms"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var md strings.Builder
	if in.URL != "" {
		fmt.Fprintf(&md, "> 来源：%s\n> 平台：%s\n\n", in.URL, strings.Join(in.Platforms, " · "))
	}
	if in.Desc != "" {
		md.WriteString(in.Desc + "\n\n")
	}
	if in.Why != "" {
		md.WriteString("## 为什么火\n\n" + in.Why + "\n\n")
	}
	if in.Comments != "" {
		md.WriteString("## 社区讨论总结\n\n" + in.Comments + "\n\n")
	}
	note, err := m.Notes.CreateFromMarkdown("", in.Title, md.String())
	if err != nil {
		if errors.Is(err, module.ErrModuleDisabled) {
			httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "module_disabled", "module": "notes"})
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, note)
}

func (m *Module) handleToTodo(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil || strings.TrimSpace(in.Title) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("标题不能为空"))
		return
	}
	title := "稍后读：" + strings.TrimSpace(in.Title)
	note := in.URL
	if m.Todos == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("日程模块不可用"))
		return
	}
	todo, err := m.Todos.CreateTodo(title, note)
	if errors.Is(err, module.ErrModuleDisabled) {
		httpx.WriteJSON(w, http.StatusConflict, map[string]any{"error": "module_disabled", "module": "schedule"})
		return
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, todo)
}

func (m *Module) handleListSources(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": m.resolvedSources()})
}

var customSourceRe = regexp.MustCompile(`^(reddit:\w{2,30}|dailyhot:[\w-]+(/[\w-]+)*(\?[\w=&-]+)?)$`)

// sourceParam returns the source ID of the path. chi hands out the raw segment, where the colon of
// "reddit:programming" is still escaped.
func sourceParam(r *http.Request) string {
	raw := chi.URLParam(r, "id")
	if id, err := url.PathUnescape(raw); err == nil {
		return id
	}
	return raw
}

func validSourceID(id string) bool { return MetaFor(id).Builtin || customSourceRe.MatchString(id) }

func (m *Module) handleUpsertSource(w http.ResponseWriter, r *http.Request) {
	id := sourceParam(r)
	var in HotSourceConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !validSourceID(id) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("数据源名称无效"))
		return
	}
	if in.IntervalS != 0 && (in.IntervalS < minInterval || in.IntervalS > 86400) {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("抓取间隔须在 10 分钟到 24 小时之间"))
		return
	}
	in.ID = id
	saved, err := m.st.UpsertHotSource(in)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("更新热点数据源")
	httpx.WriteJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteSource(w http.ResponseWriter, r *http.Request) {
	id := sourceParam(r)
	if MetaFor(id).Builtin {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("内置数据源不能删除，可以停用"))
		return
	}
	if err := m.st.DeleteHotSource(id); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("删除热点数据源")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleReorderSources(w http.ResponseWriter, r *http.Request) {
	var in struct {
		IDs []string `json:"ids"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cur := m.resolvedSources()
	byID := map[string]sourceView{}
	for _, sv := range cur {
		byID[sv.Config.ID] = sv
	}
	for i, id := range in.IDs {
		sv, ok := byID[id]
		if !ok || sv.Config.Sort == i {
			continue
		}
		cfg := sv.Config
		cfg.Sort = i
		if _, err := m.st.UpsertHotSource(cfg); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	m.changed("调整热点源排序")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": m.resolvedSources()})
}

func (m *Module) handleListKeywords(w http.ResponseWriter, _ *http.Request) {
	list, err := m.st.ListHotKeywords()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"keywords": list})
}

func (m *Module) handleAddKeyword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Word string `json:"word"`
		Kind string `json:"kind"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	kw, err := m.st.AddHotKeyword(in.Word, in.Kind)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("添加热点关键词")
	httpx.WriteJSON(w, http.StatusOK, kw)
}

func (m *Module) handleDeleteKeyword(w http.ResponseWriter, r *http.Request) {
	if err := m.st.DeleteHotKeyword(chi.URLParam(r, "id")); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("删除热点关键词")
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	cfg, err := m.st.GetHotSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, cfg)
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	var cfg HotSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&cfg); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SaveHotSettings(cfg); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("更新热点设置")
	m.handleGetSettings(w, r) // as stored
}
