package market

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
)

// Detail sections of a crypto instrument: order book, recent trades and (perpetuals) open
// interest, long / short ratios and funding history. Binance first, OKX as the fallback.

// Trade is one public trade. Buy is true when the taker bought.
type Trade struct {
	P   float64 `json:"p"`
	V   float64 `json:"v"`
	T   int64   `json:"t"`
	Buy bool    `json:"buy"`
}

// Trades is the latest public trades, newest first.
type Trades struct {
	Ref    string  `json:"ref"`
	Items  []Trade `json:"items"`
	Source string  `json:"source"`
}

// SeriesPoint is one sample of a derivatives series.
type SeriesPoint struct {
	T int64   `json:"t"`
	V float64 `json:"v"`
	// W is a second value where the series has one (open interest value in USDT, long account share).
	W float64 `json:"w,omitempty"`
}

// Derivs collects perpetual-contract statistics (hourly, the last two days).
type Derivs struct {
	Ref          string        `json:"ref"`
	OpenInterest []SeriesPoint `json:"open_interest"` // v: contracts (base asset), w: value (USDT)
	LongShort    []SeriesPoint `json:"long_short"`    // v: long / short account ratio, w: long share 0–1
	Taker        []SeriesPoint `json:"taker"`         // v: taker buy / sell volume ratio
	Funding      []SeriesPoint `json:"funding"`       // v: funding rate per settlement
	Source       string        `json:"source"`
	Errors       []string      `json:"errors,omitempty"`
}

func levelsOf(rows [][]any, n int) []Level {
	out := make([]Level, 0, min(len(rows), n))
	for _, r := range rows {
		if len(r) < 2 || len(out) >= n {
			continue
		}
		out = append(out, Level{P: anyFloat(r[0]), V: anyFloat(r[1])})
	}
	return out
}

// depth returns the 20 best bids and asks.
func (m *Module) depth(ctx context.Context, r Ref) (Book, string, error) {
	if r.Exchange == exBN {
		u := binanceSpotURL + "/api/v3/depth"
		if r.Kind == kindPerp {
			u = binancePerpURL + "/fapi/v1/depth"
		}
		var resp struct {
			Bids [][]any `json:"bids"`
			Asks [][]any `json:"asks"`
		}
		err := m.net.getJSON(ctx, u+"?symbol="+url.QueryEscape(r.Symbol)+"&limit=20", &resp)
		if err == nil {
			return Book{Ref: r.Raw, Bids: levelsOf(resp.Bids, 20), Asks: levelsOf(resp.Asks, 20)}, "binance", nil
		}
		o, ok := r.okxEquivalent()
		if !ok {
			return Book{}, "", fmt.Errorf("币安盘口: %w", err)
		}
		b, _, oerr := m.depth(ctx, o)
		if oerr != nil {
			return Book{}, "", fmt.Errorf("币安盘口: %w", err)
		}
		b.Ref = r.Raw
		return b, "okx", nil
	}
	type okxBook struct {
		Asks [][]any `json:"asks"`
		Bids [][]any `json:"bids"`
	}
	rows, err := okxGet[okxBook](ctx, m, "/api/v5/market/books?sz=20&instId="+url.QueryEscape(r.Symbol))
	if err != nil {
		return Book{}, "", err
	}
	if len(rows) == 0 {
		return Book{}, "", errors.New("OKX: 没有盘口数据")
	}
	return Book{Ref: r.Raw, Bids: levelsOf(rows[0].Bids, 20), Asks: levelsOf(rows[0].Asks, 20)}, "okx", nil
}

// trades returns the latest 40 public trades, newest first.
func (m *Module) trades(ctx context.Context, r Ref) (Trades, error) {
	if r.Exchange == exBN {
		u := binanceSpotURL + "/api/v3/trades"
		if r.Kind == kindPerp {
			u = binancePerpURL + "/fapi/v1/trades"
		}
		var rows []struct {
			Price        string `json:"price"`
			Qty          string `json:"qty"`
			Time         int64  `json:"time"`
			IsBuyerMaker bool   `json:"isBuyerMaker"`
		}
		err := m.net.getJSON(ctx, u+"?symbol="+url.QueryEscape(r.Symbol)+"&limit=40", &rows)
		if err == nil {
			out := Trades{Ref: r.Raw, Source: "binance", Items: make([]Trade, 0, len(rows))}
			for i := len(rows) - 1; i >= 0; i-- {
				t := rows[i]
				out.Items = append(out.Items, Trade{P: pf(t.Price), V: pf(t.Qty), T: t.Time, Buy: !t.IsBuyerMaker})
			}
			return out, nil
		}
		o, ok := r.okxEquivalent()
		if !ok {
			return Trades{}, fmt.Errorf("币安成交: %w", err)
		}
		t, oerr := m.trades(ctx, o)
		if oerr != nil {
			return Trades{}, fmt.Errorf("币安成交: %w", err)
		}
		t.Ref = r.Raw
		return t, nil
	}
	type okxTrade struct {
		Px   string `json:"px"`
		Sz   string `json:"sz"`
		Side string `json:"side"`
		Ts   string `json:"ts"`
	}
	rows, err := okxGet[okxTrade](ctx, m, "/api/v5/market/trades?limit=40&instId="+url.QueryEscape(r.Symbol))
	if err != nil {
		return Trades{}, err
	}
	out := Trades{Ref: r.Raw, Source: "okx", Items: make([]Trade, 0, len(rows))}
	for _, t := range rows {
		ts, _ := strconv.ParseInt(t.Ts, 10, 64)
		out.Items = append(out.Items, Trade{P: pf(t.Px), V: pf(t.Sz), T: ts, Buy: t.Side == "buy"})
	}
	return out, nil
}

// derivs gathers the contract statistics of a perpetual. Parts that fail are listed in Errors.
func (m *Module) derivs(ctx context.Context, r Ref) (Derivs, error) {
	if r.Kind != kindPerp {
		return Derivs{}, errors.New("只有永续合约有合约数据")
	}
	if r.Exchange == exOKX {
		return m.okxDerivs(ctx, r)
	}
	out := Derivs{Ref: r.Raw, Source: "binance"}
	sym := url.QueryEscape(r.Symbol)
	var (
		mu sync.Mutex
		wg sync.WaitGroup
	)
	run := func(name, u string, parse func([]map[string]any) []SeriesPoint, dst *[]SeriesPoint) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var rows []map[string]any
			err := m.net.getJSON(ctx, u, &rows)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				out.Errors = append(out.Errors, name+": "+err.Error())
				return
			}
			*dst = parse(rows)
		}()
	}
	series := func(tk, vk, wk string) func([]map[string]any) []SeriesPoint {
		return func(rows []map[string]any) []SeriesPoint {
			pts := make([]SeriesPoint, 0, len(rows))
			for _, row := range rows {
				p := SeriesPoint{T: int64(anyFloat(row[tk])), V: anyFloat(row[vk])}
				if wk != "" {
					p.W = anyFloat(row[wk])
				}
				pts = append(pts, p)
			}
			sort.Slice(pts, func(i, j int) bool { return pts[i].T < pts[j].T })
			return pts
		}
	}
	base := binancePerpURL
	run("持仓量", base+"/futures/data/openInterestHist?period=1h&limit=48&symbol="+sym, series("timestamp", "sumOpenInterest", "sumOpenInterestValue"), &out.OpenInterest)
	run("多空比", base+"/futures/data/globalLongShortAccountRatio?period=1h&limit=48&symbol="+sym, series("timestamp", "longShortRatio", "longAccount"), &out.LongShort)
	run("主动买卖比", base+"/futures/data/takerlongshortRatio?period=1h&limit=48&symbol="+sym, series("timestamp", "buySellRatio", ""), &out.Taker)
	run("资金费率", base+"/fapi/v1/fundingRate?limit=30&symbol="+sym, series("fundingTime", "fundingRate", ""), &out.Funding)
	wg.Wait()
	if len(out.Errors) == 4 {
		if o, ok := r.okxEquivalent(); ok {
			if d, err := m.okxDerivs(ctx, o); err == nil {
				d.Ref = r.Raw
				return d, nil
			}
		}
		return out, errors.New(strings.Join(out.Errors, "；"))
	}
	return out, nil
}

// okxDerivs: OKX publishes funding history and the current open interest without a key.
func (m *Module) okxDerivs(ctx context.Context, r Ref) (Derivs, error) {
	out := Derivs{Ref: r.Raw, Source: "okx"}
	type fr struct {
		FundingRate  string `json:"fundingRate"`
		RealizedRate string `json:"realizedRate"`
		FundingTime  string `json:"fundingTime"`
	}
	rows, err := okxGet[fr](ctx, m, "/api/v5/public/funding-rate-history?limit=30&instId="+url.QueryEscape(r.Symbol))
	if err != nil {
		out.Errors = append(out.Errors, "资金费率: "+err.Error())
	}
	for i := len(rows) - 1; i >= 0; i-- {
		t, _ := strconv.ParseInt(rows[i].FundingTime, 10, 64)
		v := pf(rows[i].RealizedRate)
		if rows[i].RealizedRate == "" {
			v = pf(rows[i].FundingRate)
		}
		out.Funding = append(out.Funding, SeriesPoint{T: t, V: v})
	}
	type oi struct {
		OiCcy string `json:"oiCcy"`
		OiUsd string `json:"oiUsd"`
		Ts    string `json:"ts"`
	}
	if ois, err := okxGet[oi](ctx, m, "/api/v5/public/open-interest?instType=SWAP&instId="+url.QueryEscape(r.Symbol)); err == nil && len(ois) > 0 {
		t, _ := strconv.ParseInt(ois[0].Ts, 10, 64)
		out.OpenInterest = []SeriesPoint{{T: t, V: pf(ois[0].OiCcy), W: pf(ois[0].OiUsd)}}
	} else if err != nil {
		out.Errors = append(out.Errors, "持仓量: "+err.Error())
	}
	if len(out.Funding) == 0 && len(out.OpenInterest) == 0 {
		return out, errors.New(strings.Join(out.Errors, "；"))
	}
	return out, nil
}

// cryptoKeywords are the words a news search uses for a coin: the symbol and its Chinese name.
var coinNames = map[string][]string{
	"BTC": {"比特币", "Bitcoin"}, "ETH": {"以太坊", "Ethereum"}, "SOL": {"Solana"}, "BNB": {"BNB"},
	"XRP": {"瑞波币", "XRP"}, "DOGE": {"狗狗币", "Dogecoin"}, "ADA": {"Cardano"}, "TRX": {"波场", "TRON"},
	"TON": {"Toncoin"}, "LTC": {"莱特币", "Litecoin"}, "DOT": {"波卡", "Polkadot"}, "AVAX": {"Avalanche"},
	"LINK": {"Chainlink"}, "SHIB": {"柴犬币"}, "SUI": {"Sui"}, "PEPE": {"PEPE"}, "UNI": {"Uniswap"},
}

// coinBase is the base asset of a crypto ref ("BTC").
func coinBase(r Ref) string {
	if r.Exchange == exOKX {
		return strings.SplitN(r.Symbol, "-", 2)[0]
	}
	b, _ := splitBinance(r.Symbol)
	return b
}

// coinKeywords returns the words that identify a coin in headlines (most specific first).
func coinKeywords(base string) []string {
	kw := append([]string{}, coinNames[base]...)
	if len(base) >= 3 && !contains(kw, base) {
		kw = append(kw, base)
	}
	return kw
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
