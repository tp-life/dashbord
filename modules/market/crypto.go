package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const userAgent = "Mozilla/5.0 (X11; Linux x86_64) dashbord"

var (
	binanceSpotURL = "https://api.binance.com"
	binancePerpURL = "https://fapi.binance.com"
	okxURL         = "https://www.okx.com"
)

// Route names reported to the UI.
const (
	routeProxyd = "proxyd"
	routeDirect = "direct"
)

// cryptoNet picks the HTTP client for Binance / OKX: through proxyd's mixed port when proxyd is
// connected, directly otherwise. A request that fails through the proxy is retried directly.
type cryptoNet struct {
	// Resolve returns proxyd's mixed proxy "host:port" (error when proxyd is not connected).
	Resolve func(ctx context.Context) (string, error)

	mu        sync.Mutex
	addr      string
	checkedAt time.Time
	proxied   *http.Client
	direct    *http.Client
	lastRoute string
}

const proxyRecheck = time.Minute

func newCryptoNet() *cryptoNet {
	return &cryptoNet{direct: &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment, MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second}}}
}

func (n *cryptoNet) proxyClient(ctx context.Context) *http.Client {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.Resolve == nil {
		return nil
	}
	if elapsedSince(n.checkedAt, time.Now()) > proxyRecheck {
		rctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		addr, err := n.Resolve(rctx)
		cancel()
		n.checkedAt = time.Now()
		if err != nil {
			addr = ""
		}
		if addr != n.addr {
			n.addr, n.proxied = addr, nil
			if addr != "" {
				if pu, err := url.Parse("http://" + addr); err == nil {
					n.proxied = &http.Client{Timeout: 12 * time.Second, Transport: &http.Transport{Proxy: http.ProxyURL(pu), MaxIdleConnsPerHost: 8, IdleConnTimeout: 30 * time.Second}}
				}
			}
		}
	}
	return n.proxied
}

// Invalidate forces the proxy address to be resolved again (proxyd enabled / disabled).
func (n *cryptoNet) Invalidate() {
	n.mu.Lock()
	n.checkedAt = time.Time{}
	n.mu.Unlock()
}

func (n *cryptoNet) route() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.lastRoute == "" {
		if n.proxied != nil {
			return routeProxyd
		}
		return routeDirect
	}
	return n.lastRoute
}

func (n *cryptoNet) setRoute(r string) {
	n.mu.Lock()
	n.lastRoute = r
	n.mu.Unlock()
}

// getJSON fetches u and decodes JSON into dest.
func (n *cryptoNet) getJSON(ctx context.Context, u string, dest any) error {
	if pc := n.proxyClient(ctx); pc != nil {
		err := doJSONRetry(ctx, pc, u, dest)
		if err == nil {
			n.setRoute(routeProxyd)
			return nil
		}
		var he *httpError
		if errors.As(err, &he) || ctx.Err() != nil {
			// The exchange answered (or we are cancelled): retrying directly will not help.
			return err
		}
	}
	err := doJSONRetry(ctx, n.direct, u, dest)
	if err == nil {
		n.setRoute(routeDirect)
	}
	return err
}

// doJSONRetry retries once after dropping idle keep-alive sockets on transient transport errors.
func doJSONRetry(ctx context.Context, c *http.Client, u string, dest any) error {
	err := doJSON(ctx, c, u, dest)
	if err == nil || ctx.Err() != nil {
		return err
	}
	var he *httpError
	if errors.As(err, &he) {
		return err
	}
	c.CloseIdleConnections()
	return doJSON(ctx, c, u, dest)
}

type httpError struct {
	Code int
	Body string
}

func (e *httpError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("HTTP %d: %s", e.Code, e.Body)
	}
	return fmt.Sprintf("HTTP %d", e.Code)
}

func doJSON(ctx context.Context, c *http.Client, u string, dest any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return &httpError{Code: resp.StatusCode, Body: msg}
	}
	return json.Unmarshal(body, dest)
}

func pf(s string) float64 {
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// ---------------------------------------------------------------- Binance

type binanceTicker struct {
	Symbol             string `json:"symbol"`
	PriceChange        string `json:"priceChange"`
	PriceChangePercent string `json:"priceChangePercent"`
	LastPrice          string `json:"lastPrice"`
	OpenPrice          string `json:"openPrice"`
	HighPrice          string `json:"highPrice"`
	LowPrice           string `json:"lowPrice"`
	Volume             string `json:"volume"`
	QuoteVolume        string `json:"quoteVolume"`
	CloseTime          int64  `json:"closeTime"`
}

type binancePremium struct {
	Symbol          string `json:"symbol"`
	MarkPrice       string `json:"markPrice"`
	LastFundingRate string `json:"lastFundingRate"`
	NextFundingTime int64  `json:"nextFundingTime"`
}

func (t binanceTicker) quote(kind string) Quote {
	base, quote := splitBinance(t.Symbol)
	q := Quote{
		Ref: exBN + ":" + kind + ":" + t.Symbol, Exchange: exBN, Kind: kind, Name: base, Code: t.Symbol, Quote: quote,
		Price: pf(t.LastPrice), Change: pf(t.PriceChange), ChangePct: pf(t.PriceChangePercent),
		Open: pf(t.OpenPrice), PrevClose: pf(t.OpenPrice), High: pf(t.HighPrice), Low: pf(t.LowPrice),
		Volume: pf(t.Volume), Amount: pf(t.QuoteVolume), Source: "binance", Time: time.UnixMilli(t.CloseTime),
	}
	return q
}

// binanceSpotQuotes fetches 24 h tickers for spot symbols.
func (m *Module) binanceSpotQuotes(ctx context.Context, symbols []string) (map[string]Quote, error) {
	out := map[string]Quote{}
	for i := 0; i < len(symbols); i += 100 {
		end := min(i+100, len(symbols))
		raw, _ := json.Marshal(symbols[i:end])
		var ts []binanceTicker
		if err := m.net.getJSON(ctx, binanceSpotURL+"/api/v3/ticker/24hr?symbols="+url.QueryEscape(string(raw)), &ts); err != nil {
			return out, fmt.Errorf("币安现货: %w", err)
		}
		for _, t := range ts {
			out[t.Symbol] = t.quote(kindSpot)
		}
	}
	return out, nil
}

// binancePerpQuotes fetches 24 h tickers plus mark price / funding for USDⓈ-M perpetuals. With
// few symbols it asks per symbol; otherwise it takes the whole (cached) market.
func (m *Module) binancePerpQuotes(ctx context.Context, symbols []string) (map[string]Quote, error) {
	want := map[string]bool{}
	for _, s := range symbols {
		want[s] = true
	}
	var tickers []binanceTicker
	if len(symbols) <= 4 {
		for _, s := range symbols {
			var t binanceTicker
			if err := m.net.getJSON(ctx, binancePerpURL+"/fapi/v1/ticker/24hr?symbol="+url.QueryEscape(s), &t); err != nil {
				return nil, fmt.Errorf("币安合约: %w", err)
			}
			tickers = append(tickers, t)
		}
	} else {
		v, _, _, err := m.cache.get("bn:perp:tickers", 2*time.Second, func() (any, error) {
			var all []binanceTicker
			err := m.net.getJSON(ctx, binancePerpURL+"/fapi/v1/ticker/24hr", &all)
			return all, err
		})
		if err != nil && v == nil {
			return nil, fmt.Errorf("币安合约: %w", err)
		}
		tickers = v.([]binanceTicker)
	}
	prem := map[string]binancePremium{}
	if v, _, _, err := m.cache.get("bn:perp:premium", 20*time.Second, func() (any, error) {
		var all []binancePremium
		err := m.net.getJSON(ctx, binancePerpURL+"/fapi/v1/premiumIndex", &all)
		return all, err
	}); err == nil || v != nil {
		for _, p := range v.([]binancePremium) {
			if want[p.Symbol] {
				prem[p.Symbol] = p
			}
		}
	}
	out := map[string]Quote{}
	for _, t := range tickers {
		if !want[t.Symbol] {
			continue
		}
		q := t.quote(kindPerp)
		if p, ok := prem[t.Symbol]; ok {
			q.MarkPrice, q.FundingRate, q.NextFundingTime = pf(p.MarkPrice), pf(p.LastFundingRate), p.NextFundingTime
		}
		out[t.Symbol] = q
	}
	return out, nil
}

var binanceIntervals = map[string]string{
	"1m": "1m", "5m": "5m", "15m": "15m", "30m": "30m", "60m": "1h", "1h": "1h", "4h": "4h", "1d": "1d", "1w": "1w", "1M": "1M",
}

func (m *Module) binanceKline(ctx context.Context, r Ref, period string, before int64, limit int) ([]Candle, error) {
	iv, ok := binanceIntervals[period]
	if !ok {
		return nil, errors.New("不支持的周期")
	}
	u := binanceSpotURL + "/api/v3/klines"
	if r.Kind == kindPerp {
		u = binancePerpURL + "/fapi/v1/klines"
	}
	q := url.Values{"symbol": {r.Symbol}, "interval": {iv}, "limit": {strconv.Itoa(limit)}}
	if before > 0 {
		q.Set("endTime", strconv.FormatInt(before-1, 10))
	}
	var rows [][]any
	if err := m.net.getJSON(ctx, u+"?"+q.Encode(), &rows); err != nil {
		return nil, fmt.Errorf("币安 K 线: %w", err)
	}
	out := make([]Candle, 0, len(rows))
	for _, row := range rows {
		if len(row) < 8 {
			continue
		}
		out = append(out, Candle{T: int64(anyFloat(row[0])), Open: anyFloat(row[1]), High: anyFloat(row[2]), Low: anyFloat(row[3]), Close: anyFloat(row[4]), Volume: anyFloat(row[5]), Amount: anyFloat(row[7])})
	}
	return out, nil
}

// ---------------------------------------------------------------- OKX

type okxResp[T any] struct {
	Code string `json:"code"`
	Msg  string `json:"msg"`
	Data []T    `json:"data"`
}

type okxTicker struct {
	InstID    string `json:"instId"`
	Last      string `json:"last"`
	Open24h   string `json:"open24h"`
	High24h   string `json:"high24h"`
	Low24h    string `json:"low24h"`
	Vol24h    string `json:"vol24h"`
	VolCcy24h string `json:"volCcy24h"`
	Ts        string `json:"ts"`
}

func okxGet[T any](ctx context.Context, m *Module, path string) ([]T, error) {
	var resp okxResp[T]
	if err := m.net.getJSON(ctx, okxURL+path, &resp); err != nil {
		return nil, fmt.Errorf("OKX: %w", err)
	}
	if resp.Code != "0" {
		return nil, fmt.Errorf("OKX: %s %s", resp.Code, resp.Msg)
	}
	return resp.Data, nil
}

// okxQuotes fetches tickers of OKX instruments (spot "BTC-USDT", perp "BTC-USDT-SWAP").
func (m *Module) okxQuotes(ctx context.Context, kind string, insts []string) (map[string]Quote, error) {
	instType := "SPOT"
	if kind == kindPerp {
		instType = "SWAP"
	}
	v, _, _, err := m.cache.get("okx:tickers:"+instType, 2*time.Second, func() (any, error) {
		return okxGet[okxTicker](ctx, m, "/api/v5/market/tickers?instType="+instType)
	})
	if err != nil && v == nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, s := range insts {
		want[s] = true
	}
	out := map[string]Quote{}
	for _, t := range v.([]okxTicker) {
		if !want[t.InstID] {
			continue
		}
		base, quote := splitOKX(t.InstID)
		last, open := pf(t.Last), pf(t.Open24h)
		q := Quote{
			Ref: exOKX + ":" + kind + ":" + t.InstID, Exchange: exOKX, Kind: kind, Name: base, Code: t.InstID, Quote: quote,
			Price: last, Open: open, PrevClose: open, High: pf(t.High24h), Low: pf(t.Low24h), Source: "okx",
		}
		if open > 0 {
			q.Change = last - open
			q.ChangePct = q.Change / open * 100
		}
		if kind == kindPerp {
			// SWAP: vol24h is in contracts, volCcy24h in the base currency.
			q.Volume = pf(t.VolCcy24h)
			q.Amount = q.Volume * last
		} else {
			q.Volume, q.Amount = pf(t.Vol24h), pf(t.VolCcy24h)
		}
		if ms, err := strconv.ParseInt(t.Ts, 10, 64); err == nil {
			q.Time = time.UnixMilli(ms)
		}
		out[t.InstID] = q
	}
	if kind == kindPerp && len(out) > 0 {
		var (
			wg  sync.WaitGroup
			mu  sync.Mutex
			sem = make(chan struct{}, 6)
		)
		for inst := range out {
			wg.Add(1)
			go func(inst string) {
				defer wg.Done()
				select {
				case sem <- struct{}{}:
					defer func() { <-sem }()
				case <-ctx.Done():
					return
				}
				if f, err := m.okxFunding(ctx, inst); err == nil {
					mu.Lock()
					q := out[inst]
					q.FundingRate, q.NextFundingTime = f.rate, f.next
					out[inst] = q
					mu.Unlock()
				}
			}(inst)
		}
		wg.Wait()
	}
	return out, nil
}

type okxFundingInfo struct {
	rate float64
	next int64
}

func (m *Module) okxFunding(ctx context.Context, inst string) (okxFundingInfo, error) {
	v, _, _, err := m.cache.get("okx:funding:"+inst, time.Minute, func() (any, error) {
		rows, err := okxGet[struct {
			FundingRate     string `json:"fundingRate"`
			NextFundingTime string `json:"nextFundingTime"`
			FundingTime     string `json:"fundingTime"`
		}](ctx, m, "/api/v5/public/funding-rate?instId="+url.QueryEscape(inst))
		if err != nil {
			return nil, err
		}
		if len(rows) == 0 {
			return nil, errors.New("OKX: 没有资金费率")
		}
		next, _ := strconv.ParseInt(rows[0].FundingTime, 10, 64)
		return okxFundingInfo{rate: pf(rows[0].FundingRate), next: next}, nil
	})
	if v == nil {
		return okxFundingInfo{}, err
	}
	return v.(okxFundingInfo), nil
}

var okxBars = map[string]string{
	"1m": "1m", "5m": "5m", "15m": "15m", "30m": "30m", "60m": "1H", "1h": "1H", "4h": "4H", "1d": "1Dutc", "1w": "1Wutc", "1M": "1Mutc",
}

func (m *Module) okxKline(ctx context.Context, r Ref, period string, before int64, limit int) ([]Candle, error) {
	bar, ok := okxBars[period]
	if !ok {
		return nil, errors.New("不支持的周期")
	}
	path := "/api/v5/market/candles"
	if before > 0 {
		path = "/api/v5/market/history-candles"
		limit = min(limit, 100)
	} else {
		limit = min(limit, 300)
	}
	q := url.Values{"instId": {r.Symbol}, "bar": {bar}, "limit": {strconv.Itoa(limit)}}
	if before > 0 {
		q.Set("after", strconv.FormatInt(before, 10))
	}
	rows, err := okxGet[[]string](ctx, m, path+"?"+q.Encode())
	if err != nil {
		return nil, err
	}
	out := make([]Candle, 0, len(rows))
	for i := len(rows) - 1; i >= 0; i-- { // OKX returns newest first
		row := rows[i]
		if len(row) < 7 {
			continue
		}
		ts, _ := strconv.ParseInt(row[0], 10, 64)
		c := Candle{T: ts, Open: pf(row[1]), High: pf(row[2]), Low: pf(row[3]), Close: pf(row[4]), Volume: pf(row[5])}
		if len(row) > 7 {
			c.Amount = pf(row[7]) // volCcyQuote
		}
		if r.Kind == kindPerp {
			c.Volume = pf(row[6]) // volCcy: base currency
		}
		out = append(out, c)
	}
	return out, nil
}

// ---------------------------------------------------------------- symbols & search

type cryptoSymbol struct {
	Ref, Base, Quote, Code, Kind, Exchange string
}

// cryptoSymbols lists tradable instruments of both exchanges (cached for hours). A failing source
// is skipped so search still works with the other one.
func (m *Module) cryptoSymbols(ctx context.Context) []cryptoSymbol {
	load := func(key string, fetch func() ([]cryptoSymbol, error)) []cryptoSymbol {
		v, _, _, _ := m.cache.get(key, 6*time.Hour, func() (any, error) { return fetch() })
		if v == nil {
			return nil
		}
		return v.([]cryptoSymbol)
	}
	type price struct {
		Symbol string `json:"symbol"`
	}
	bn := func(kind, u string) func() ([]cryptoSymbol, error) {
		return func() ([]cryptoSymbol, error) {
			var ps []price
			if err := m.net.getJSON(ctx, u, &ps); err != nil {
				return nil, err
			}
			out := make([]cryptoSymbol, 0, len(ps))
			for _, p := range ps {
				base, quote := splitBinance(p.Symbol)
				if quote == "" || !binanceSymRe.MatchString(p.Symbol) {
					continue
				}
				out = append(out, cryptoSymbol{Ref: exBN + ":" + kind + ":" + p.Symbol, Base: base, Quote: quote, Code: p.Symbol, Kind: kind, Exchange: exBN})
			}
			return out, nil
		}
	}
	okx := func(kind, instType string) func() ([]cryptoSymbol, error) {
		return func() ([]cryptoSymbol, error) {
			rows, err := okxGet[struct {
				InstID string `json:"instId"`
				State  string `json:"state"`
			}](ctx, m, "/api/v5/public/instruments?instType="+instType)
			if err != nil {
				return nil, err
			}
			out := make([]cryptoSymbol, 0, len(rows))
			for _, r := range rows {
				if r.State != "" && r.State != "live" || !okxSymRe.MatchString(r.InstID) {
					continue
				}
				base, quote := splitOKX(r.InstID)
				out = append(out, cryptoSymbol{Ref: exOKX + ":" + kind + ":" + r.InstID, Base: base, Quote: quote, Code: r.InstID, Kind: kind, Exchange: exOKX})
			}
			return out, nil
		}
	}
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		sets = make([][]cryptoSymbol, 4)
	)
	jobs := []func() []cryptoSymbol{
		func() []cryptoSymbol { return load("sym:bn:spot", bn(kindSpot, binanceSpotURL+"/api/v3/ticker/price")) },
		func() []cryptoSymbol {
			return load("sym:bn:perp", bn(kindPerp, binancePerpURL+"/fapi/v1/ticker/price"))
		},
		func() []cryptoSymbol { return load("sym:okx:spot", okx(kindSpot, "SPOT")) },
		func() []cryptoSymbol { return load("sym:okx:perp", okx(kindPerp, "SWAP")) },
	}
	for i, j := range jobs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := j()
			mu.Lock()
			sets[i] = s
			mu.Unlock()
		}()
	}
	wg.Wait()
	var out []cryptoSymbol
	for _, s := range sets {
		out = append(out, s...)
	}
	return out
}

// searchCrypto ranks instruments by how well the base asset matches q.
func (m *Module) searchCrypto(ctx context.Context, q string, limit int) []SearchItem {
	q = strings.ToUpper(strings.TrimSpace(q))
	q = strings.NewReplacer("/", "", "-", "", " ", "").Replace(q)
	if q == "" {
		return []SearchItem{}
	}
	type hit struct {
		s     cryptoSymbol
		score int
	}
	var hits []hit
	for _, s := range m.cryptoSymbols(ctx) {
		compact := s.Base + s.Quote
		score := -1
		switch {
		case s.Base == q:
			score = 0
		case compact == q:
			score = 0
		case strings.HasPrefix(compact, q):
			score = 10
		case strings.HasPrefix(s.Base, q):
			score = 20
		case strings.Contains(s.Base, q):
			score = 40
		}
		if score < 0 {
			continue
		}
		switch s.Quote {
		case "USDT":
		case "USDC":
			score += 2
		default:
			score += 5
		}
		if s.Exchange == exOKX {
			score += 2
		}
		if s.Kind == kindPerp {
			score++
		}
		hits = append(hits, hit{s, score})
	}
	sort.SliceStable(hits, func(i, j int) bool {
		if hits[i].score != hits[j].score {
			return hits[i].score < hits[j].score
		}
		if len(hits[i].s.Base) != len(hits[j].s.Base) {
			return len(hits[i].s.Base) < len(hits[j].s.Base)
		}
		return hits[i].s.Ref < hits[j].s.Ref
	})
	out := []SearchItem{}
	for _, h := range hits {
		if len(out) >= limit {
			break
		}
		out = append(out, SearchItem{Ref: h.s.Ref, Name: h.s.Base, Code: h.s.Code, Kind: h.s.Kind, Exchange: h.s.Exchange, Tag: h.s.Quote})
	}
	return out
}
