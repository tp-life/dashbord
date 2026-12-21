package market

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

// 市场概览: market-wide breadth, sectors and movers of the A 股 session, and the crypto market's
// mood (fear & greed, BTC dominance, Binance movers).

var (
	emFenbuURL     = "https://push2ex.eastmoney.com/getTopicZDFenBu"
	fearGreedURL   = "https://api.alternative.me/fng/?limit=30"
	coingeckoGlobe = "https://api.coingecko.com/api/v3/global"
	// All 沪深京 A 股 for push2 clist.
	emAllA = "m:0 t:6,m:0 t:80,m:1 t:2,m:1 t:23,m:0 t:81 s:2048"
)

// Breadth counts the A 股 by today's change; Buckets maps Eastmoney's -11…11 bands to counts
// (±11 = 涨停 / 跌停, 0 = 平, k = a change between k−1 and k percent).
type Breadth struct {
	Up        int         `json:"up"`
	Down      int         `json:"down"`
	Flat      int         `json:"flat"`
	LimitUp   int         `json:"limit_up"`
	LimitDown int         `json:"limit_down"`
	Buckets   map[int]int `json:"buckets"`
}

// CNOverview is the A 股 side of 市场概览.
type CNOverview struct {
	Status     string      `json:"status"`
	Indices    []Quote     `json:"indices"`
	Amount     float64     `json:"amount"` // 沪深两市成交额 (CNY)
	Breadth    *Breadth    `json:"breadth,omitempty"`
	Industries []BoardItem `json:"industries"`
	Concepts   []BoardItem `json:"concepts"`
	Gainers    []Member    `json:"gainers"`
	Losers     []Member    `json:"losers"`
	Active     []Member    `json:"active"` // by 成交额
	Sources    []string    `json:"sources,omitempty"`
	Errors     []string    `json:"errors,omitempty"`
}

// CryptoOverview is the crypto side.
type CryptoOverview struct {
	FearGreed    []SeriesPoint `json:"fear_greed"` // v: 0–100, oldest first
	FearGreedTag string        `json:"fear_greed_tag"`
	TotalCap     float64       `json:"total_cap"` // USD
	CapChange    float64       `json:"cap_change"`
	BTCDominance float64       `json:"btc_dominance"`
	ETHDominance float64       `json:"eth_dominance"`
	Gainers      []Quote       `json:"gainers"`
	Losers       []Quote       `json:"losers"`
	Active       []Quote       `json:"active"` // by 24 h quote volume
	Errors       []string      `json:"errors,omitempty"`
}

// GET /market/overview?board=cn|crypto
func (m *Module) handleOverview(w http.ResponseWriter, r *http.Request) {
	var (
		v   any
		err error
	)
	fresh := r.URL.Query().Get("fresh") == "1"
	// A result with failed parts is retried after 15 s instead of living out its TTL.
	for _, k := range []string{"overview:cn", "overview:crypto"} {
		if v, at := m.cache.peek(k); v != nil && elapsedSince(at, time.Now()) > 15*time.Second && overviewHasErrors(v) {
			m.cache.drop(k)
		}
	}
	switch r.URL.Query().Get("board") {
	case "crypto":
		if fresh {
			m.cache.drop("overview:crypto")
		}
		v, err = m.cached(r.Context(), "overview:crypto", time.Minute, func(ctx context.Context) (any, error) { return m.cryptoOverview(ctx), nil })
	default:
		if fresh {
			m.cn.resetPrimaryBreakers()
			m.cache.drop("overview:cn")
			m.cache.drop("breadth:cn")
			m.cache.dropPrefix("q:cn:")
		}
		status := m.cnStatus(r.Context())
		ttl := 30 * time.Second
		if !sessionLive(status) {
			ttl = 10 * time.Minute
		}
		v, err = m.cachedTag(r.Context(), "overview:cn", sessionTag(time.Now(), exCN, status), ttl, func(ctx context.Context) (any, error) { return m.cnOverview(ctx), nil })
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, v)
}

func (m *Module) cnOverview(ctx context.Context) CNOverview {
	out := CNOverview{Status: m.cnStatus(ctx)}
	var mu sync.Mutex
	var wg sync.WaitGroup
	seenSrc := map[string]bool{}
	addSrc := func(s string) {
		if s == "" {
			return
		}
		mu.Lock()
		if !seenSrc[s] {
			seenSrc[s] = true
			out.Sources = append(out.Sources, s)
		}
		mu.Unlock()
	}
	fail := func(err error) {
		mu.Lock()
		out.Errors = append(out.Errors, err.Error())
		mu.Unlock()
	}
	run := func(f func() error) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f(); err != nil {
				fail(err)
			}
		}()
	}
	run(func() error {
		qs, errs := m.quotes(ctx, parseRefs(defaultCN))
		for _, ref := range defaultCN {
			if q, ok := qs[ref]; ok {
				out.Indices = append(out.Indices, q)
			}
		}
		// 两市成交额 = 上证指数 + 深证成指 turnover.
		out.Amount = qs["cn:sh000001"].Amount + qs["cn:sz399001"].Amount
		if len(out.Indices) > 0 {
			addSrc("tencent")
		}
		if len(out.Indices) == 0 && len(errs) > 0 {
			return errors.New(errs[0])
		}
		return nil
	})
	run(func() error {
		ttl := time.Minute
		if !sessionLive(out.Status) {
			ttl = 10 * time.Minute
		}
		type breadthRes struct {
			b   *Breadth
			src string
		}
		v, err := m.cachedTag(ctx, "breadth:cn", sessionTag(time.Now(), exCN, out.Status), ttl, func(ctx context.Context) (any, error) {
			b, src, err := m.cn.breadth(ctx)
			if err != nil {
				return nil, err
			}
			return breadthRes{b: b, src: src}, nil
		})
		if err == nil && v != nil {
			res := v.(breadthRes)
			out.Breadth = res.b
			addSrc(res.src)
		}
		return err
	})
	run(func() error {
		items, src, err := m.cn.topBoards(ctx, "2", false, 60)
		if err == nil {
			out.Industries = items
			addSrc(src)
		}
		return err
	})
	run(func() error {
		items, src, err := m.cn.topBoards(ctx, "3", false, 10)
		if err == nil {
			out.Concepts = items
			addSrc(src)
		}
		return err
	})
	run(func() error {
		items, src, err := m.cn.rankMembers(ctx, "pct", false, 10)
		if err == nil {
			out.Gainers = items
			addSrc(src)
		}
		return err
	})
	run(func() error {
		items, src, err := m.cn.rankMembers(ctx, "pct", true, 10)
		if err == nil {
			out.Losers = items
			addSrc(src)
		}
		return err
	})
	run(func() error {
		items, src, err := m.cn.rankMembers(ctx, "amount", false, 10)
		if err == nil {
			out.Active = items
			addSrc(src)
		}
		return err
	})
	wg.Wait()
	return out
}

// breadth computes A-share market breadth: Tencent full-market aggregation first, Eastmoney push2ex
// second, and Tencent's lightweight SH+SZ up/flat/down counter as a last-resort fallback.
func (c *cnClient) breadth(ctx context.Context) (*Breadth, string, error) {
	if b, err := c.qqBreadth(ctx); err == nil {
		return b, "tencent", nil
	}
	if b, err := c.emBreadth(ctx); err == nil {
		return b, "eastmoney", nil
	}
	if b, err := c.qqBreadthQuick(ctx); err == nil {
		return b, "tencent", nil
	}
	return nil, "", errors.New("涨跌分布暂时取不到")
}

// emBreadth reads Eastmoney's 涨跌分布.
func (c *cnClient) emBreadth(ctx context.Context) (*Breadth, error) {
	body, err := c.emGet(ctx, emFenbuURL+"?ut=7eea3edcaed734bea9cbfc24409ed989&dpt=wz.ztzt", "https://quote.eastmoney.com/")
	if err != nil {
		return nil, errors.New("东方财富涨跌分布: " + err.Error())
	}
	var resp struct {
		Data *struct {
			Fenbu []map[string]int `json:"fenbu"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil || resp.Data == nil {
		return nil, errors.New("东方财富涨跌分布: 没有数据")
	}
	b := &Breadth{Buckets: map[int]int{}}
	for _, kv := range resp.Data.Fenbu {
		for k, n := range kv {
			band, err := strconv.Atoi(k)
			if err != nil {
				continue
			}
			b.Buckets[band] = n
			switch {
			case band > 0:
				b.Up += n
			case band < 0:
				b.Down += n
			default:
				b.Flat += n
			}
			if band == 11 {
				b.LimitUp = n
			}
			if band == -11 {
				b.LimitDown = n
			}
		}
	}
	return b, nil
}

// emMembersBy lists stocks sorted by a field (descending), e.g. f6 = 成交额, from Eastmoney.
func (c *cnClient) emMembersBy(ctx context.Context, fs, field string, n int) ([]Member, error) {
	q := url.Values{
		"fs": {fs}, "fields": {"f12,f13,f14,f2,f3,f6"}, "fid": {field}, "po": {"1"},
		"pz": {strconv.Itoa(n)}, "pn": {"1"}, "np": {"1"}, "fltt": {"2"}, "invt": {"2"}, "ut": {emUT},
	}
	body, err := c.emGet(ctx, emClistURL+"?"+q.Encode(), "")
	if err != nil {
		return nil, errors.New("东方财富排行: " + err.Error())
	}
	var resp struct {
		Data *struct {
			Diff []struct {
				Code   string `json:"f12"`
				Market int    `json:"f13"`
				Name   string `json:"f14"`
				Price  any    `json:"f2"`
				Pct    any    `json:"f3"`
				Amount any    `json:"f6"`
			} `json:"diff"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, errors.New("东方财富排行: " + err.Error())
	}
	out := []Member{}
	if resp.Data == nil {
		return out, nil
	}
	for _, d := range resp.Data.Diff {
		out = append(out, Member{Ref: emRef(d.Market, d.Code), Name: d.Name, Code: d.Code, Price: anyFloat(d.Price), ChangePct: anyFloat(d.Pct), Amount: anyFloat(d.Amount)})
	}
	return out, nil
}

// stableBases are excluded from the crypto movers (they do not move).
var stableBases = map[string]bool{"USDC": true, "FDUSD": true, "TUSD": true, "USDP": true, "DAI": true, "BUSD": true, "EUR": true, "USD1": true, "XUSD": true, "USDE": true, "BFUSD": true, "AEUR": true}

func (m *Module) cryptoOverview(ctx context.Context) CryptoOverview {
	out := CryptoOverview{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	fail := func(err error) {
		mu.Lock()
		out.Errors = append(out.Errors, err.Error())
		mu.Unlock()
	}
	wg.Add(3)
	go func() {
		defer wg.Done()
		var resp struct {
			Data []struct {
				Value string `json:"value"`
				Class string `json:"value_classification"`
				Ts    string `json:"timestamp"`
			} `json:"data"`
		}
		if err := m.net.getJSON(ctx, fearGreedURL, &resp); err != nil {
			fail(errors.New("恐惧贪婪指数: " + err.Error()))
			return
		}
		for i := len(resp.Data) - 1; i >= 0; i-- {
			d := resp.Data[i]
			ts, _ := strconv.ParseInt(d.Ts, 10, 64)
			out.FearGreed = append(out.FearGreed, SeriesPoint{T: ts * 1000, V: pf(d.Value)})
		}
		if len(resp.Data) > 0 {
			out.FearGreedTag = fearGreedLabel(resp.Data[0].Class)
		}
	}()
	go func() {
		defer wg.Done()
		var resp struct {
			Data struct {
				TotalCap  map[string]float64 `json:"total_market_cap"`
				Pct       map[string]float64 `json:"market_cap_percentage"`
				CapChange float64            `json:"market_cap_change_percentage_24h_usd"`
			} `json:"data"`
		}
		if err := m.net.getJSON(ctx, coingeckoGlobe, &resp); err != nil {
			fail(errors.New("CoinGecko: " + err.Error()))
			return
		}
		out.TotalCap = resp.Data.TotalCap["usd"]
		out.CapChange = resp.Data.CapChange
		out.BTCDominance = resp.Data.Pct["btc"]
		out.ETHDominance = resp.Data.Pct["eth"]
	}()
	go func() {
		defer wg.Done()
		var all []binanceTicker
		if err := m.net.getJSON(ctx, binanceSpotURL+"/api/v3/ticker/24hr?type=MINI", &all); err != nil {
			fail(errors.New("币安行情: " + err.Error()))
			return
		}
		var list []Quote
		for _, t := range all {
			base, quote := splitBinance(t.Symbol)
			if quote != "USDT" || stableBases[base] || strings.HasSuffix(base, "UP") || strings.HasSuffix(base, "DOWN") {
				continue
			}
			q := t.quote(kindSpot)
			if q.Amount < 2e6 || q.Price == 0 {
				continue
			}
			if q.Open > 0 {
				q.Change = q.Price - q.Open
				q.ChangePct = q.Change / q.Open * 100
			}
			list = append(list, q)
		}
		pick := func(less func(a, b Quote) bool) []Quote {
			s := append([]Quote(nil), list...)
			sort.Slice(s, func(i, j int) bool { return less(s[i], s[j]) })
			return s[:min(10, len(s))]
		}
		out.Gainers = pick(func(a, b Quote) bool { return a.ChangePct > b.ChangePct })
		out.Losers = pick(func(a, b Quote) bool { return a.ChangePct < b.ChangePct })
		out.Active = pick(func(a, b Quote) bool { return a.Amount > b.Amount })
	}()
	wg.Wait()
	return out
}

func fearGreedLabel(class string) string {
	switch class {
	case "Extreme Fear":
		return "极度恐惧"
	case "Fear":
		return "恐惧"
	case "Neutral":
		return "中性"
	case "Greed":
		return "贪婪"
	case "Extreme Greed":
		return "极度贪婪"
	}
	return class
}

func overviewHasErrors(v any) bool {
	switch o := v.(type) {
	case CNOverview:
		return len(o.Errors) > 0
	case CryptoOverview:
		return len(o.Errors) > 0
	}
	return false
}
