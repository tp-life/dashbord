// Package market is the 行情 module: A 股 (Tencent / Eastmoney) and crypto spot + perpetual
// contracts (Binance, OKX as fallback). Nothing is polled in the background: quotes are fetched on
// request and memoised for a few seconds, so traffic only flows while a page shows them.
package market

import (
	"context"
	"fmt"
	"log"
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/events"
	"dashbord/internal/module"
	"dashbord/internal/store"
)

// Default lists shown while a board has no starred symbols.
var (
	defaultCN = []string{"cn:sh000001", "cn:sz399001", "cn:sz399006", "cn:sh000300", "cn:sh000688", "cn:bj899050"}
	// The index strip above a starred A 股 list.
	cnIndexStrip  = []string{"cn:sh000001", "cn:sz399001", "cn:sz399006"}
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

// Module implements module.Module and module.Summarizer.
type Module struct {
	st     *store.Store
	Events *events.Bus
	// AI writes the 「AI 解读」 of an instrument (nil disables it).
	AI *ai.Service

	cn    *cnClient
	net   *cryptoNet
	cache *ttlCache

	stop chan struct{}
	done chan struct{}
	once sync.Once
}

// New creates the module. proxy resolves proxyd's mixed proxy address (nil: always direct).
func New(st *store.Store, proxy func(ctx context.Context) (string, error)) *Module {
	n := newCryptoNet()
	n.Resolve = proxy
	m := &Module{
		st:    st,
		cn:    &cnClient{http: &http.Client{Timeout: 10 * time.Second}},
		net:   n,
		cache: newCache(),
		stop:  make(chan struct{}),
		done:  make(chan struct{}),
	}
	go m.pruneLoop()
	go m.alertLoop()
	return m
}

func (m *Module) ID() string { return "market" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), Title: "行情", Description: "A 股与加密货币行情", Kind: module.KindBuiltin, Enabled: true, State: "ok"}
}

func (m *Module) pruneLoop() {
	defer close(m.done)
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-m.stop:
			return
		case <-t.C:
			m.cache.prune(7 * time.Hour)
		}
	}
}

func (m *Module) Close() error {
	m.once.Do(func() {
		close(m.stop)
		<-m.done
	})
	return nil
}

// OnProxyChange makes the next crypto request resolve the proxyd address again.
func (m *Module) OnProxyChange() { m.net.Invalidate() }

func (m *Module) changed(summary string) {
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: events.TypeMarketChanged, Source: m.ID(), Summary: summary})
	}
}

// ---------------------------------------------------------------- quotes

// quotes fetches quotes for refs, keyed by ref. Sources are queried concurrently; errors of one
// source do not hide the others' results. A Binance failure falls back to the same pair on OKX.
func (m *Module) quotes(ctx context.Context, refs []Ref) (map[string]Quote, []string) {
	groups := map[string][]Ref{}
	for _, r := range refs {
		k := r.Exchange + ":" + r.Kind
		if r.Exchange == exCN {
			k = exCN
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
		case exCN:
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
	Route     string    `json:"route,omitempty"`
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
	if len(watch) > 0 {
		for _, w := range watch {
			list = append(list, w.Ref)
			names[w.Ref] = w.Name
		}
	} else if board == store.MarketBoardCN {
		list = defaultCN
	} else {
		list = defaultCrypto
	}
	refs := parseRefs(list)
	fetch := refs
	if board == store.MarketBoardCN {
		fetch = append(append([]Ref{}, refs...), parseRefs(cnIndexStrip)...)
	}
	got, errs := m.quotes(ctx, fetch)
	resp.Errors = errs
	for _, r := range refs {
		q, ok := got[r.Raw]
		if !ok {
			q = Quote{Ref: r.Raw, Exchange: r.Exchange, Kind: r.Kind, Name: names[r.Raw], Code: r.Symbol}
			if q.Name == "" {
				q.Name = r.defaultName()
			}
			if r.Exchange == exCN {
				q.Code = r.Symbol[2:]
			} else {
				_, q.Quote = r.pair()
			}
		}
		resp.Items = append(resp.Items, q)
	}
	if board == store.MarketBoardCN {
		if resp.Starred {
			for _, r := range parseRefs(cnIndexStrip) {
				if q, ok := got[r.Raw]; ok {
					resp.Indices = append(resp.Indices, q)
				}
			}
		}
		resp.Status = sessionStatus(time.Now(), got["cn:sh000001"].Time)
	} else {
		resp.Route = m.net.route()
	}
	return resp, nil
}

// cnStatus returns the current A 股 session using the cached 上证 quote time.
func (m *Module) cnStatus(ctx context.Context) string {
	got, _ := m.quotes(ctx, parseRefs([]string{"cn:sh000001"}))
	return sessionStatus(time.Now(), got["cn:sh000001"].Time)
}

// ---------------------------------------------------------------- charts

func (m *Module) intraday(ctx context.Context, r Ref) (Intraday, error) {
	ttl := 20 * time.Second
	if r.Exchange == exCN && !sessionLive(m.cnStatus(ctx)) {
		ttl = 5 * time.Minute
	}
	v, _, _, err := m.cache.get("intraday:"+r.Raw, ttl, func() (any, error) {
		if r.Exchange == exCN {
			return m.cn.intraday(ctx, r.Symbol)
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
	Bars   []Candle `json:"bars"`
	Source string   `json:"source"`
	// More is false when the source has no older bars.
	More bool `json:"more"`
}

func (m *Module) kline(ctx context.Context, r Ref, period string, before int64) (KlineResult, error) {
	limit := 300
	ttl := 15 * time.Second
	if before > 0 {
		ttl = 30 * time.Minute
	}
	key := fmt.Sprintf("kline:%s:%s:%d", r.Raw, period, before)
	v, _, _, err := m.cache.get(key, ttl, func() (any, error) {
		var (
			bars []Candle
			src  string
			err  error
		)
		if r.Exchange == exCN {
			bars, src, err = m.cn.kline(ctx, r.Symbol, period, before, limit)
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
		return KlineResult{Ref: r.Raw, Period: period, Bars: bars, Source: src, More: len(bars) >= limit/3*2 || (src == "okx" && len(bars) >= 60)}, nil
	})
	if v == nil {
		return KlineResult{}, err
	}
	return v.(KlineResult), nil
}

// sparks returns small price series for the home rows: today's 分时 for A 股, the last 24 h
// (hourly) for crypto. Series are cached far longer than quotes.
func (m *Module) sparks(ctx context.Context, refs []Ref) map[string][]float64 {
	out := map[string][]float64{}
	var mu sync.Mutex
	sem := make(chan struct{}, sparkWorkers)
	var wg sync.WaitGroup
	live := false
	for _, r := range refs {
		if r.Exchange == exCN {
			live = sessionLive(m.cnStatus(ctx))
			break
		}
	}
	for _, r := range refs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ttl := 5 * time.Minute
			if r.Exchange == exCN && live {
				ttl = time.Minute
			}
			v, _, _, _ := m.cache.get("spark:"+r.Raw, ttl, func() (any, error) {
				var series []float64
				if r.Exchange == exCN {
					d, err := m.cn.intraday(ctx, r.Symbol)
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

func (m *Module) Summary(ctx context.Context) (module.Summary, error) {
	s := module.Summary{ModuleID: m.ID(), Title: "行情", Kind: module.KindBuiltin, State: module.ToneOK, Metrics: []module.Metric{}, Alerts: []module.Alert{}, UpdatedAt: time.Now()}
	ctx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	got, _ := m.quotes(ctx, parseRefs([]string{"cn:sh000001", "bn:spot:BTCUSDT"}))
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
		var cn, cr int
		for _, w := range watch {
			if w.Board == store.MarketBoardCN {
				cn++
			} else {
				cr++
			}
		}
		s.Metrics = append(s.Metrics,
			module.Metric{Key: "cn", Label: "A 股收藏", Value: fmt.Sprint(cn)},
			module.Metric{Key: "crypto", Label: "加密收藏", Value: fmt.Sprint(cr)},
		)
	} else {
		log.Printf("[market] 读取收藏失败: %v", err)
	}
	return s, nil
}
