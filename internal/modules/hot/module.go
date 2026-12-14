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
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/events"
	"dashbord/internal/httpx"
	"dashbord/internal/module"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const (
	firstRoundIn  = 20 * time.Second
	tickEvery     = time.Minute
	pruneEvery    = time.Hour
	sampleWorkers = 4
	aiWhyTTL      = 24 * time.Hour
	aiCommentsTTL = 6 * time.Hour
)

// NoteSink saves a hot topic cluster as a note (matches notes.Module.CreateFromMarkdown).
type NoteSink interface {
	CreateFromMarkdown(parentID, title, md string) (*store.Note, error)
}

// Module implements module.Module, module.Lifecycle, and module.Summarizer.
type Module struct {
	st            *store.Store
	Events        *events.Bus
	AI            *ai.Service
	Notes         NoteSink
	ProxyResolver func(ctx context.Context) (string, error)

	breaker *httpx.HostBreaker

	mu          sync.Mutex
	lastFetched map[string]time.Time
	stopMu      sync.Mutex
	stop        chan struct{}
	done        chan struct{}
}

func New(st *store.Store) *Module {
	return &Module{
		st:          st,
		breaker:     httpx.NewHostBreaker(2, 5*time.Minute).WithMaxCooldown(6 * time.Hour),
		lastFetched: map[string]time.Time{},
	}
}

func (m *Module) ID() string { return "hot" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "热点", Description: "多平台热榜、趋势与 AI 解读", Kind: module.KindBuiltin, Enabled: true, State: "ok"}
}

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeHotChanged, Source: m.ID(), Summary: summary})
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
				_ = m.st.PruneHotCache(cfg.RetentionDays)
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

func (m *Module) httpClientFor(ctx context.Context, intl bool) *http.Client {
	tr := &http.Transport{MaxIdleConnsPerHost: 8}
	if intl && m.ProxyResolver != nil {
		if addr, err := m.ProxyResolver(ctx); err == nil && addr != "" {
			if u, err := url.Parse("http://" + strings.TrimPrefix(strings.TrimPrefix(addr, "http://"), "https://")); err == nil {
				tr.Proxy = http.ProxyURL(u)
			}
		}
	}
	return &http.Client{Timeout: 15 * time.Second, Transport: tr}
}

// resolvedSources merges user-persisted overrides with BuiltinSources defaults.
func (m *Module) resolvedSources() []sourceView {
	saved, _ := m.st.ListHotSources()
	byID := map[string]store.HotSourceConfig{}
	for _, s := range saved {
		byID[s.ID] = s
	}
	seen := map[string]bool{}
	var out []sourceView
	for i, b := range BuiltinSources() {
		seen[b.ID] = true
		cfg := store.HotSourceConfig{ID: b.ID, Enabled: b.DefaultEnabled, Sort: i}
		if ov, ok := byID[b.ID]; ok {
			cfg = ov
		}
		out = append(out, sourceView{Meta: b, Config: cfg, Health: m.breaker.Status(b.ID)})
	}
	for _, ov := range saved {
		if seen[ov.ID] {
			continue
		}
		meta := MetaFor(ov.ID)
		out = append(out, sourceView{Meta: meta, Config: ov, Health: m.breaker.Status(ov.ID)})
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
	Config store.HotSourceConfig `json:"config"`
	Health httpx.BreakerStatus   `json:"health"`
}

func (m *Module) sampleDue(stop <-chan struct{}) {
	srcs := m.resolvedSources()
	cfg, _ := m.st.GetHotSettings()
	var due []sourceView
	now := time.Now()
	m.mu.Lock()
	for _, sv := range srcs {
		if !sv.Config.Enabled {
			continue
		}
		if !m.breaker.Allow(sv.Config.ID) {
			continue
		}
		iv := sv.Config.IntervalS
		if iv <= 0 {
			iv = sv.Meta.DefaultInterval
		}
		if last, ok := m.lastFetched[sv.Config.ID]; !ok || now.Sub(last) >= time.Duration(iv)*time.Second {
			due = append(due, sv)
		}
	}
	m.mu.Unlock()
	if len(due) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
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

func (m *Module) fetchBatch(ctx context.Context, list []sourceView, dailyHotBase string) int {
	sem := make(chan struct{}, sampleWorkers)
	var wg sync.WaitGroup
	var mu sync.Mutex
	okCount := 0
	for _, sv := range list {
		wg.Add(1)
		go func(sv sourceView) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			if err := m.fetchOne(ctx, sv.Config.ID, dailyHotBase); err != nil {
				log.Printf("[hot] 抓取 %s 失败: %v", sv.Config.ID, err)
				return
			}
			mu.Lock()
			okCount++
			mu.Unlock()
		}(sv)
	}
	wg.Wait()
	if okCount > 0 {
		m.changed("热榜数据已刷新")
	}
	return okCount
}

func (m *Module) fetchOne(ctx context.Context, sourceID, dailyHotBase string) error {
	rawItems, err := m.fetchSource(ctx, sourceID, dailyHotBase)
	m.mu.Lock()
	m.lastFetched[sourceID] = time.Now()
	m.mu.Unlock()
	if err != nil {
		m.breaker.RecordFail(sourceID, err.Error())
		return err
	}
	m.breaker.RecordOK(sourceID)
	nowUnix := time.Now().UTC().Unix()
	items := make([]store.HotItem, 0, len(rawItems))
	for i, r := range rawItems {
		title := strings.TrimSpace(r.Title)
		if title == "" {
			continue
		}
		canon := CanonicalizeURL(r.URL)
		items = append(items, store.HotItem{
			ID:           ItemID(sourceID, canon, title),
			Source:       sourceID,
			Title:        title,
			URL:          strings.TrimSpace(r.URL),
			CanonicalURL: canon,
			Desc:         strings.TrimSpace(r.Desc),
			Extra:        r.Extra,
			FirstSeen:    nowUnix,
			LastSeen:     nowUnix,
			LastRank:     i + 1,
			LastHeat:     r.Heat,
		})
	}
	return m.st.UpsertHotItemsAndSamples(items, nowUnix)
}

func (m *Module) buildClusters(now time.Time) ([]ClusterView, error) {
	// Include items seen within the last 6 hours.
	since := now.UTC().Add(-6 * time.Hour).Unix()
	items, err := m.st.ListRecentHotItems(since)
	if err != nil {
		return nil, err
	}
	samples, _ := m.st.ListHotSamplesSince(now.UTC().Add(-24 * time.Hour).Unix())
	keywords, _ := m.st.ListHotKeywords()
	seen, _ := m.st.ListHotSeen()
	// Filter to enabled sources only.
	enabledSrc := map[string]bool{}
	for _, sv := range m.resolvedSources() {
		if sv.Config.Enabled {
			enabledSrc[sv.Config.ID] = true
		}
	}
	activeItems := make([]store.HotItem, 0, len(items))
	for _, it := range items {
		if enabledSrc[it.Source] {
			activeItems = append(activeItems, it)
		}
	}
	return ClusterAndScore(activeItems, samples, keywords, seen, func(sid string) string {
		return MetaFor(sid).Category
	}, now), nil
}

// Summary implements module.Summarizer.
func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	clusters, err := m.buildClusters(time.Now())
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
	r.Post("/hot/seen/{id}", m.handleMarkSeen)
	r.Post("/hot/ai/why", m.handleAIWhy)
	r.Post("/hot/ai/comments", m.handleAIComments)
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
	clusters, err := m.buildClusters(time.Now())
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
		out = append(out, c)
	}
	if len(out) > 120 {
		out = out[:120]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"clusters": out, "updated_at": time.Now().UTC()})
}

func (m *Module) handleBySource(w http.ResponseWriter, _ *http.Request) {
	srcs := m.resolvedSources()
	since := time.Now().UTC().Add(-6 * time.Hour).Unix()
	items, _ := m.st.ListRecentHotItems(since)
	bySrc := map[string][]store.HotItem{}
	for _, it := range items {
		bySrc[it.Source] = append(bySrc[it.Source], it)
	}
	type card struct {
		Source sourceView      `json:"source"`
		Items  []store.HotItem `json:"items"`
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
			list = []store.HotItem{}
		}
		cards = append(cards, card{Source: sv, Items: list})
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cards": cards})
}

func (m *Module) handleCluster(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	clusters, err := m.buildClusters(time.Now())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for _, c := range clusters {
		if c.ID == id {
			why, _ := m.st.GetHotAI(id, "why", aiWhyTTL)
			var comments *store.HotAIEntry
			if c.HNItemID != "" {
				comments, _ = m.st.GetHotAI("hn:"+c.HNItemID, "comments", aiCommentsTTL)
			}
			httpx.WriteJSON(w, http.StatusOK, map[string]any{
				"cluster":  c,
				"why":      why,
				"comments": comments,
			})
			return
		}
	}
	httpx.WriteErr(w, http.StatusNotFound, errors.New("热点条目不存在或已过期"))
}

func (m *Module) handleRefresh(w http.ResponseWriter, r *http.Request) {
	srcID := strings.TrimSpace(r.URL.Query().Get("source"))
	cfg, _ := m.st.GetHotSettings()
	srcs := m.resolvedSources()
	var targets []sourceView
	for _, sv := range srcs {
		if srcID != "" {
			if sv.Config.ID == srcID {
				targets = append(targets, sv)
			}
		} else if sv.Config.Enabled {
			targets = append(targets, sv)
		}
	}
	ok := m.fetchBatch(r.Context(), targets, cfg.DailyHotBaseURL)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true, "refreshed": ok, "total": len(targets)})
}

func (m *Module) handleMarkSeen(w http.ResponseWriter, r *http.Request) {
	_ = m.st.MarkHotSeen(chi.URLParam(r, "id"))
	httpx.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleAIWhy(w http.ResponseWriter, r *http.Request) {
	if m.AI == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("未配置 AI 服务"))
		return
	}
	var in struct {
		ClusterID string   `json:"cluster_id"`
		Title     string   `json:"title"`
		Desc      string   `json:"desc"`
		URL       string   `json:"url"`
		Platforms []string `json:"platforms"`
		Force     bool     `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if !in.Force && in.ClusterID != "" {
		if cached, err := m.st.GetHotAI(in.ClusterID, "why", aiWhyTTL); err == nil && cached != nil {
			httpx.WriteJSON(w, http.StatusOK, cached)
			return
		}
	}
	prompt := fmt.Sprintf("热点标题：%s\n出现平台：%s\n简介：%s\n链接：%s\n\n请用 2-4 句简洁中文回答：\n1. 发生了什么？\n2. 为什么会在这些平台引起讨论？\n3. 值得关注的关键背景或争议点是什么？",
		in.Title, strings.Join(in.Platforms, ", "), in.Desc, in.URL)
	resp, err := m.AI.Stream(r.Context(), ai.Request{
		System:    "你是资深技术与行业分析编辑，擅长用简明、客观、信息密度高的中文解释热点事件为何走红。",
		Messages:  []ai.Message{{Role: "user", Content: prompt}},
		MaxTokens: 500,
	}, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	entry := store.HotAIEntry{TargetID: in.ClusterID, Kind: "why", Content: resp.Text, Model: resp.Model, CreatedAt: time.Now().UTC().Unix()}
	if in.ClusterID != "" {
		_ = m.st.SaveHotAI(entry)
	}
	httpx.WriteJSON(w, http.StatusOK, entry)
}

func (m *Module) handleAIComments(w http.ResponseWriter, r *http.Request) {
	if m.AI == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("未配置 AI 服务"))
		return
	}
	var in struct {
		HNItemID string `json:"hn_item_id"`
		Title    string `json:"title"`
		Force    bool   `json:"force"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil || strings.TrimSpace(in.HNItemID) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("缺少 hn_item_id"))
		return
	}
	key := "hn:" + in.HNItemID
	if !in.Force {
		if cached, err := m.st.GetHotAI(key, "comments", aiCommentsTTL); err == nil && cached != nil {
			httpx.WriteJSON(w, http.StatusOK, cached)
			return
		}
	}
	comments, err := FetchHNComments(r.Context(), m.httpClientFor(r.Context(), true), in.HNItemID)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	if len(comments) == 0 {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("该 HN 帖子暂无可总结的评论"))
		return
	}
	prompt := fmt.Sprintf("Hacker News 标题：%s\n\n以下是前 %d 条高赞评论：\n%s\n\n请用中文结构化总结：\n### 主要观点\n### 争议与反对声音\n### 值得延伸阅读的补充信息/链接",
		in.Title, len(comments), strings.Join(comments, "\n"))
	resp, err := m.AI.Stream(r.Context(), ai.Request{
		System:    "你是资深工程师，擅长提炼 Hacker News 评论区的高质量技术见解与核心争议。",
		Messages:  []ai.Message{{Role: "user", Content: prompt}},
		MaxTokens: 900,
	}, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	entry := store.HotAIEntry{TargetID: key, Kind: "comments", Content: resp.Text, Model: resp.Model, CreatedAt: time.Now().UTC().Unix()}
	_ = m.st.SaveHotAI(entry)
	httpx.WriteJSON(w, http.StatusOK, entry)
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
	note := in.URL
	todo, err := m.st.CreateScheduleTodo(store.ScheduleTodo{
		Title:       "稍后读：" + strings.TrimSpace(in.Title),
		Description: note,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeScheduleChanged, Source: m.ID(), Summary: "从热点加入稍后读待办"})
		m.Events.Publish(events.Event{Type: events.TypeTodosChanged, Source: m.ID(), Summary: "从热点加入稍后读待办"})
	}
	httpx.WriteJSON(w, http.StatusOK, todo)
}

func (m *Module) handleListSources(w http.ResponseWriter, _ *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"sources": m.resolvedSources()})
}

func (m *Module) handleUpsertSource(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in store.HotSourceConfig
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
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
	id := chi.URLParam(r, "id")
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
		if sv, ok := byID[id]; ok {
			cfg := sv.Config
			cfg.Sort = i
			_, _ = m.st.UpsertHotSource(cfg)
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
	var cfg store.HotSettings
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&cfg); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SaveHotSettings(cfg); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("更新热点设置")
	httpx.WriteJSON(w, http.StatusOK, cfg)
}
