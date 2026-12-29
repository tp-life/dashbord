// Package market is the 行情 module: A 股 (Tencent / Eastmoney) and crypto spot + perpetual
// contracts (Binance, OKX as fallback). Nothing is polled in the background: quotes are fetched on
// request and memoised for a few seconds, so traffic only flows while a page shows them.
package market

import (
	"context"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/module"
	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// Default lists shown while a board has no starred symbols.
var (
	defaultCN = []string{"cn:sh000001", "cn:sz399001", "cn:sz399006", "cn:sh000300", "cn:sh000688", "cn:bj899050"}
	// The index strip above a starred A 股 list.
	cnIndexStrip  = []string{"cn:sh000001", "cn:sz399001", "cn:sz399006"}
	defaultHK     = []string{"hk:00700", "hk:09988", "hk:03690", "hk:01810", "hk:09888", "hk:00981", "hk:HSI", "hk:HSTECH"}
	hkIndexStrip  = []string{"hk:HSI", "hk:HSTECH", "hk:HSCEI"}
	defaultUS     = []string{"us:AAPL", "us:NVDA", "us:MSFT", "us:GOOG", "us:AMZN", "us:TSLA", "us:META", "us:.IXIC", "us:.INX"}
	usIndexStrip  = []string{"us:.INX", "us:.IXIC", "us:.DJI"}
	defaultCrypto = []string{
		"bn:spot:BTCUSDT", "bn:spot:ETHUSDT", "bn:spot:SOLUSDT", "bn:spot:BNBUSDT", "bn:spot:XRPUSDT", "bn:spot:DOGEUSDT",
		"bn:perp:BTCUSDT", "bn:perp:ETHUSDT",
	}
)

const (
	quoteTTL     = 2 * time.Second
	sparkWorkers = 4
	sparkPoints  = 60
)

// Module implements module.Module, module.Migrator, module.Lifecycle, module.Summarizer,
// module.HomeContributor, and syncer.Provider.
type Module struct {
	st     *Store
	Events *events.Bus
	// AI writes the 「AI 解读」 of an instrument (nil disables it).
	AI LLMStreamer
	// Broker reaches notes (new instrument notes, notes.create.v1) and rss (matching 阅读 articles
	// on an instrument's news tab, rss.list_articles.v1). Nil disables both.
	Broker *broker.Broker

	cn    *cnClient
	net   *cryptoNet
	cache *ttlCache

	aiMu    sync.Mutex
	aiCache map[string]aiCacheEntry

	summaryMu         sync.RWMutex
	summaryCache      map[string]Quote
	summaryCacheAt    time.Time
	summaryRefreshing atomic.Bool

	stopMu sync.Mutex
	stop   chan struct{}
	done   chan struct{}
}

// New creates the module. proxy resolves proxyd's mixed proxy address (nil: always direct).
// Call Start to run the background cache prune and price alert loops.
func New(wb *wbstore.Store, proxy func(ctx context.Context) (string, error)) *Module {
	return NewWithStore(NewStore(wb), proxy)
}

func NewWithStore(st *Store, proxy func(ctx context.Context) (string, error)) *Module {
	n := newCryptoNet()
	n.Resolve = proxy
	return &Module{
		st:    st,
		cn:    newCNClient(),
		net:   n,
		cache: newCache(),
	}
}

func (m *Module) Store() *Store                  { return m.st }
func (m *Module) Migrations() []module.Migration { return Migrations() }
func (m *Module) SyncAdapter() syncer.Adapter    { return NewMarketAdapter(m.st) }

func (m *Module) ID() string { return "market" }

// Start starts the background cache pruning and price alert loops. Idempotent and restartable.
func (m *Module) Start() {
	m.stopMu.Lock()
	if m.stop != nil {
		m.stopMu.Unlock()
		return
	}
	stop, done := make(chan struct{}), make(chan struct{})
	m.stop, m.done = stop, done
	m.stopMu.Unlock()
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		m.pruneLoop(stop)
	}()
	go func() {
		defer wg.Done()
		m.alertLoop(stop)
	}()
	go func() {
		wg.Wait()
		close(done)
	}()
}

// Stop halts background polling and price alerts; Start may be called again later.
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

func (m *Module) pruneLoop(stop <-chan struct{}) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			m.cache.prune(7 * time.Hour)
			m.pruneAICache(24 * time.Hour)
		}
	}
}

func (m *Module) Close() error {
	m.Stop()
	return nil
}

// OnProxyChange makes the next crypto request resolve the proxyd address again.
func (m *Module) OnProxyChange() { m.net.Invalidate() }

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: TypeMarketChanged, Source: m.ID(), Summary: summary})
	}
}

// ---------------------------------------------------------------- quotes

// quotes fetches quotes for refs, keyed by ref. Sources are queried concurrently; errors of one
// source do not hide the others' results. A Binance failure falls back to the same pair on OKX.
func (m *Module) quotes(ctx context.Context, refs []Ref) (map[string]Quote, []string) {
	groups := map[string][]Ref{}
	for _, r := range refs {
		k := r.Exchange + ":" + r.Kind
		if r.isEquity() {
			k = r.Exchange
		}
		groups[k] = append(groups[k], r)
	}
	var (
		mu   sync.Mutex
		wg   sync.WaitGroup
		out  = map[string]Quote{}
		errs []string
	)
	addErr := func(err error) {
		mu.Lock()
		errs = append(errs, err.Error())
		mu.Unlock()
	}
	for key, rs := range groups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			syms := make([]string, len(rs))
			for i, r := range rs {
				syms[i] = r.Symbol
			}
			sort.Strings(syms)
			got, err := m.fetchGroup(ctx, key, syms)
			if err != nil && key == exBN+":"+kindSpot || err != nil && key == exBN+":"+kindPerp {
				// Fallback: same pairs on OKX.
				var alt []string
				back := map[string]string{}
				for _, r := range rs {
					if o, ok := r.okxEquivalent(); ok {
						alt = append(alt, o.Symbol)
						back[o.Symbol] = r.Symbol
					}
				}
				kind := strings.TrimPrefix(key, exBN+":")
				if og, oerr := m.fetchGroup(ctx, exOKX+":"+kind, alt); oerr == nil {
					got = map[string]Quote{}
					for inst, q := range og {
						orig := back[inst]
						q.Ref, q.Exchange = exBN+":"+kind+":"+orig, exBN
						got[orig] = q
					}
					err = nil
				}
			}
			if err != nil {
				addErr(err)
			}
			mu.Lock()
			for _, r := range rs {
				if q, ok := got[r.Symbol]; ok {
					q.Ref = r.Raw
					out[r.Raw] = q
				}
			}
			mu.Unlock()
		}()
	}
	wg.Wait()
	return out, errs
}

// fetchGroup fetches one source's symbols through the short-lived cache.
func (m *Module) fetchGroup(ctx context.Context, key string, syms []string) (map[string]Quote, error) {
	if len(syms) == 0 {
		return map[string]Quote{}, nil
	}
	v, _, _, err := m.cache.get("q:"+key+":"+strings.Join(syms, ","), quoteTTL, func() (any, error) {
		var (
			res map[string]Quote
			err error
		)
		switch key {
		case exCN, exHK, exUS:
			res, err = m.cn.quotes(ctx, syms)
		case exBN + ":" + kindSpot:
			res, err = m.binanceSpotQuotes(ctx, syms)
		case exBN + ":" + kindPerp:
			res, err = m.binancePerpQuotes(ctx, syms)
		case exOKX + ":" + kindSpot:
			res, err = m.okxQuotes(ctx, kindSpot, syms)
		case exOKX + ":" + kindPerp:
			res, err = m.okxQuotes(ctx, kindPerp, syms)
		default:
			return nil, fmt.Errorf("未知数据源 %s", key)
		}
		if err != nil && len(res) == 0 {
			return nil, err
		}
		return res, nil
	})
	if v == nil {
		return nil, err
	}
	return v.(map[string]Quote), err
}

func parseRefs(raw []string) []Ref {
	var out []Ref
	seen := map[string]bool{}
	for _, s := range raw {
		r, err := ParseRef(s)
		if err != nil || seen[r.Raw] {
			continue
		}
		seen[r.Raw] = true
		out = append(out, r)
	}
	return out
}

// BoardQuotes is the home-card / list payload of one board.
type BoardQuotes struct {
	Board string `json:"board"`
	// Starred is false when Items is the default list (nothing starred yet).
	Starred bool    `json:"starred"`
	Items   []Quote `json:"items"`
	// Indices is the A 股 index strip (only with a starred list).
	Indices []Quote `json:"indices,omitempty"`
	// Status is the A 股 session (pre | auction | open | lunch | closed | holiday).
	Status string `json:"status,omitempty"`
	// Route is how crypto exchanges were reached: proxyd | direct.
	Route string `json:"route,omitempty"`
	// Stale is true when a live fetch failed and cached quotes were returned as fallback.
	Stale     bool      `json:"stale,omitempty"`
	Errors    []string  `json:"errors,omitempty"`
	FetchedAt time.Time `json:"fetched_at"`
}

func (m *Module) boardQuotes(ctx context.Context, board string) (BoardQuotes, error) {
	watch, err := m.st.ListMarketWatch(board)
	if err != nil {
		return BoardQuotes{}, err
	}
	resp := BoardQuotes{Board: board, Starred: len(watch) > 0, Items: []Quote{}, FetchedAt: time.Now()}
	var list []string
	names := map[string]string{}
	groups := map[string]string{}
	if len(watch) > 0 {
		for _, w := range watch {
			list = append(list, w.Ref)
			names[w.Ref] = w.Name
			groups[w.Ref] = w.Group
		}
	} else {
		switch board {
		case MarketBoardCN:
			list = defaultCN
		case MarketBoardHK:
			list = defaultHK
		case MarketBoardUS:
			list = defaultUS
		default:
			list = defaultCrypto
		}
	}
	var strip []string
	switch board {
	case MarketBoardCN:
		strip = cnIndexStrip
	case MarketBoardHK:
		strip = hkIndexStrip
	case MarketBoardUS:
		strip = usIndexStrip
	}
	refs := parseRefs(list)
	fetch := refs
	if len(strip) > 0 {
		fetch = append(append([]Ref{}, refs...), parseRefs(strip)...)
	}
	got, errs := m.quotes(ctx, fetch)
	resp.Errors = errs
	resp.Stale = len(errs) > 0 && len(got) > 0
	for _, r := range refs {
		q, ok := got[r.Raw]
		if !ok {
			q = Quote{Ref: r.Raw, Exchange: r.Exchange, Kind: r.Kind, Name: names[r.Raw], Code: r.Symbol}
			if q.Name == "" {
				q.Name = r.defaultName()
			}
			if r.isEquity() {
				q.Code = r.Symbol[2:]
			} else {
				_, q.Quote = r.pair()
			}
		}
		q.Group = groups[r.Raw]
		resp.Items = append(resp.Items, q)
	}
	if len(strip) > 0 && resp.Starred {
		for _, r := range parseRefs(strip) {
			if q, ok := got[r.Raw]; ok {
				resp.Indices = append(resp.Indices, q)
			}
		}
	}
	// Only trust an index quote's date for holiday detection when the live fetch succeeded;
	// a stale quote left over from yesterday must not misclassify a trading day as a holiday.
	indexTime := func(ref string) time.Time {
		if len(errs) > 0 {
			return time.Time{}
		}
		return got[ref].Time
	}
	switch board {
	case MarketBoardCN:
		resp.Status = sessionStatus(time.Now(), indexTime("cn:sh000001"))
	case MarketBoardHK:
		resp.Status = hkSessionStatus(time.Now(), indexTime("hk:HSI"))
	case MarketBoardUS:
		resp.Status = usSessionStatus(time.Now(), indexTime("us:.INX"))
	default:
		resp.Route = m.net.route()
	}
	return resp, nil
}

// cnStatus returns the current A 股 session using the cached 上证 quote time.
func (m *Module) cnStatus(ctx context.Context) string {
	got, errs := m.quotes(ctx, parseRefs([]string{"cn:sh000001"}))
	if len(errs) > 0 {
		return sessionStatus(time.Now(), time.Time{})
	}
	return sessionStatus(time.Now(), got["cn:sh000001"].Time)
}

func (m *Module) hkStatus(ctx context.Context) string {
	got, errs := m.quotes(ctx, parseRefs([]string{"hk:HSI"}))
	if len(errs) > 0 {
		return hkSessionStatus(time.Now(), time.Time{})
	}
	return hkSessionStatus(time.Now(), got["hk:HSI"].Time)
}

func (m *Module) usStatus(ctx context.Context) string {
	got, errs := m.quotes(ctx, parseRefs([]string{"us:.INX"}))
	if len(errs) > 0 {
		return usSessionStatus(time.Now(), time.Time{})
	}
	return usSessionStatus(time.Now(), got["us:.INX"].Time)
}

func (m *Module) equityStatus(ctx context.Context, exchange string) string {
	switch exchange {
	case exHK:
		return m.hkStatus(ctx)
	case exUS:
		return m.usStatus(ctx)
	default:
		return m.cnStatus(ctx)
	}
}

// ---------------------------------------------------------------- charts

func (m *Module) intraday(ctx context.Context, r Ref) (Intraday, error) {
	return m.intradayDays(ctx, r, 1)
}

func (m *Module) intradayDays(ctx context.Context, r Ref, days int) (Intraday, error) {
	if days >= 5 && r.isEquity() {
		status := m.equityStatus(ctx, r.Exchange)
		tag := sessionTag(time.Now(), r.Exchange, status)
		ttl := 45 * time.Second
		if !sessionLive(status) {
			ttl = 10 * time.Minute
		}
		v, _, _, err := m.cache.getTag("intraday5:"+r.Raw, tag, ttl, func() (any, error) {
			return m.cn.intraday5(ctx, r)
		})
		if v == nil {
			return Intraday{}, err
		}
		return v.(Intraday), nil
	}
	ttl := 20 * time.Second
	tag := ""
	if r.isEquity() {
		status := m.equityStatus(ctx, r.Exchange)
		tag = sessionTag(time.Now(), r.Exchange, status)
		if !sessionLive(status) {
			ttl = 5 * time.Minute
		}
	}
	v, _, _, err := m.cache.getTag("intraday:"+r.Raw, tag, ttl, func() (any, error) {
		if r.isEquity() {
			return m.cn.intraday(ctx, r)
		}
		bars, _, err := m.cryptoKline(ctx, r, "5m", 0, 288)
		if err != nil {
			return nil, err
		}
		out := Intraday{Ref: r.Raw, Source: "binance", Points: make([]Point, 0, len(bars))}
		if r.Exchange == exOKX {
			out.Source = "okx"
		}
		if len(bars) > 0 {
			out.PrevClose = bars[0].Open
			out.Start = bars[0].T
			out.End = bars[0].T + int64(24*time.Hour/time.Millisecond)
		}
		for _, b := range bars {
			out.Points = append(out.Points, Point{T: b.T, Price: b.Close, Volume: b.Volume})
		}
		return out, nil
	})
	if v == nil {
		return Intraday{}, err
	}
	return v.(Intraday), nil
}

// cryptoKline fetches crypto bars, falling back from Binance to OKX.
func (m *Module) cryptoKline(ctx context.Context, r Ref, period string, before int64, limit int) ([]Candle, string, error) {
	if r.Exchange == exOKX {
		bars, err := m.okxKline(ctx, r, period, before, limit)
		return bars, "okx", err
	}
	bars, err := m.binanceKline(ctx, r, period, before, limit)
	if err == nil {
		return bars, "binance", nil
	}
	if o, ok := r.okxEquivalent(); ok {
		if bars, oerr := m.okxKline(ctx, o, period, before, limit); oerr == nil {
			return bars, "okx", nil
		}
	}
	return nil, "", err
}

// KlineResult is one page of bars, oldest first.
type KlineResult struct {
	Ref    string   `json:"ref"`
	Period string   `json:"period"`
	Adjust string   `json:"adjust,omitempty"`
	Bars   []Candle `json:"bars"`
	Source string   `json:"source"`
	// More is false when the source has no older bars.
	More bool `json:"more"`
}

func (m *Module) kline(ctx context.Context, r Ref, period string, before int64) (KlineResult, error) {
	return m.klineAdjusted(ctx, r, period, "qfq", before)
}

func (m *Module) klineAdjusted(ctx context.Context, r Ref, period, adjust string, before int64) (KlineResult, error) {
	limit := 300
	ttl := 15 * time.Second
	if before > 0 {
		ttl = 30 * time.Minute
	}
	adj := ""
	if r.isEquity() && !isEquityMinutePeriod(period) {
		adj = normalizeAdjust(adjust)
	}
	key := fmt.Sprintf("kline:%s:%s:%s:%d", r.Raw, period, adj, before)
	v, _, _, err := m.cache.get(key, ttl, func() (any, error) {
		var (
			bars []Candle
			src  string
			err  error
		)
		if r.isEquity() {
			bars, src, err = m.cn.kline(ctx, r, period, adj, before, limit)
		} else {
			bars, src, err = m.cryptoKline(ctx, r, period, before, limit)
		}
		if err != nil {
			return nil, err
		}
		if before > 0 { // drop overlap with what the client already has
			kept := bars[:0]
			for _, b := range bars {
				if b.T < before {
					kept = append(kept, b)
				}
			}
			bars = kept
		}
		hasMore := len(bars) >= limit/3*2 || (src == "okx" && len(bars) >= 60)
		if r.isEquity() && isEquityMinutePeriod(period) && r.Exchange != exCN {
			hasMore = false
		}
		return KlineResult{Ref: r.Raw, Period: period, Adjust: adj, Bars: bars, Source: src, More: hasMore}, nil
	})
	if v == nil {
		return KlineResult{}, err
	}
	return v.(KlineResult), nil
}

// sparks returns small price series for the home rows: today's 分时 for equities, the last 24 h
// (hourly) for crypto. Series are cached far longer than quotes.
func (m *Module) sparks(ctx context.Context, refs []Ref) map[string][]float64 {
	out := map[string][]float64{}
	var mu sync.Mutex
	sem := make(chan struct{}, sparkWorkers)
	var wg sync.WaitGroup
	exStatus := map[string]string{}
	now := time.Now()
	for _, r := range refs {
		if r.isEquity() {
			if _, ok := exStatus[r.Exchange]; !ok {
				exStatus[r.Exchange] = m.equityStatus(ctx, r.Exchange)
			}
		}
	}
	for _, r := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ttl := 5 * time.Minute
			tag := ""
			if r.isEquity() {
				status := exStatus[r.Exchange]
				tag = sessionTag(now, r.Exchange, status)
				if sessionLive(status) {
					ttl = time.Minute
				}
			}
			v, _, _, _ := m.cache.getTag("spark:"+r.Raw, tag, ttl, func() (any, error) {
				var series []float64
				if r.isEquity() {
					d, err := m.cn.intraday(ctx, r)
					if err != nil {
						return nil, err
					}
					for _, p := range d.Points {
						series = append(series, p.Price)
					}
				} else {
					bars, _, err := m.cryptoKline(ctx, r, "1h", 0, 24)
					if err != nil {
						return nil, err
					}
					for _, b := range bars {
						series = append(series, b.Close)
					}
				}
				return downsample(series, sparkPoints), nil
			})
			if v != nil {
				mu.Lock()
				out[r.Raw] = v.([]float64)
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return out
}

func downsample(v []float64, n int) []float64 {
	if len(v) <= n {
		return v
	}
	out := make([]float64, 0, n)
	step := float64(len(v)-1) / float64(n-1)
	for i := 0; i < n; i++ {
		out = append(out, v[int(math.Round(float64(i)*step))])
	}
	return out
}

// ---------------------------------------------------------------- summary

const summaryQuoteTTL = 15 * time.Second

func (m *Module) summaryQuotes() map[string]Quote {
	m.summaryMu.RLock()
	cached := m.summaryCache
	age := time.Since(m.summaryCacheAt)
	m.summaryMu.RUnlock()

	if len(cached) == 0 || age >= summaryQuoteTTL {
		m.refreshSummaryQuotesAsync()
	}
	return cached
}

func (m *Module) refreshSummaryQuotesAsync() {
	if !m.summaryRefreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer m.summaryRefreshing.Store(false)
		ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
		defer cancel()
		got, _ := m.quotes(ctx, parseRefs([]string{"cn:sh000001", "bn:spot:BTCUSDT"}))
		if len(got) == 0 {
			return
		}
		m.summaryMu.Lock()
		hadPrev := len(m.summaryCache) > 0
		m.summaryCache = got
		m.summaryCacheAt = time.Now()
		m.summaryMu.Unlock()
		if !hadPrev && m.Events != nil {
			m.Events.Publish(events.Event{Type: "summary.invalidate", Source: m.ID()})
		}
	}()
}

func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	s := module.Summary{ModuleID: m.ID(), Title: "行情", Kind: module.KindBuiltin, State: module.ToneOK, Metrics: []module.Metric{}, Alerts: []module.Alert{}, UpdatedAt: time.Now()}
	// Never block /api/workspace/summary on upstream market HTTP calls: serve the latest cached
	// snapshot immediately and refresh in the background when cold or stale.
	got := m.summaryQuotes()
	var parts []string
	if q, ok := got["cn:sh000001"]; ok {
		parts = append(parts, fmt.Sprintf("上证 %.2f %+.2f%%", q.Price, q.ChangePct))
	}
	if q, ok := got["bn:spot:BTCUSDT"]; ok {
		parts = append(parts, fmt.Sprintf("BTC %.0f %+.2f%%", q.Price, q.ChangePct))
	}
	if len(parts) == 0 {
		s.State = module.ToneMuted
		s.Headline = "暂时取不到行情"
	} else {
		s.Headline = strings.Join(parts, " · ")
	}
	if watch, err := m.st.ListMarketWatch(""); err == nil {
		var cn, hkus, cr int
		for _, w := range watch {
			switch w.Board {
			case MarketBoardCN:
				cn++
			case MarketBoardHK, MarketBoardUS:
				hkus++
			default:
				cr++
			}
		}
		s.Metrics = append(s.Metrics,
			module.Metric{Key: "cn", Label: "A 股收藏", Value: fmt.Sprint(cn)},
		)
		if hkus > 0 {
			s.Metrics = append(s.Metrics, module.Metric{Key: "hkus", Label: "港美股收藏", Value: fmt.Sprint(hkus)})
		}
		s.Metrics = append(s.Metrics,
			module.Metric{Key: "crypto", Label: "加密收藏", Value: fmt.Sprint(cr)},
		)
	} else {
		log.Printf("[market] 读取收藏失败: %v", err)
	}
	return s, nil
}
