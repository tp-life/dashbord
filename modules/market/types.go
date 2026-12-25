package market

import "time"

// Quote is the latest price of one instrument. Zero fields are unknown for that market.
type Quote struct {
	Ref       string  `json:"ref"`
	Exchange  string  `json:"exchange"` // cn | hk | us | bn | okx
	Kind      string  `json:"kind"`     // stock | index | spot | perp
	Name      string  `json:"name"`
	Code      string  `json:"code"`            // 600519 / 00700 / AAPL / BTCUSDT / BTC-USDT-SWAP
	Quote     string  `json:"quote,omitempty"` // crypto quote asset (USDT)
	Group     string  `json:"group,omitempty"` // watchlist group (set by boardQuotes)
	Price     float64 `json:"price"`
	Change    float64 `json:"change"`
	ChangePct float64 `json:"change_pct"`
	Open      float64 `json:"open"`
	PrevClose float64 `json:"prev_close"` // 股票: 昨收; crypto: price 24 h ago
	High      float64 `json:"high"`
	Low       float64 `json:"low"`
	Volume    float64 `json:"volume"` // A 股: 手; 港美股: 股; crypto: base asset (24 h)
	Amount    float64 `json:"amount"` // 成交额 (CNY / HKD / USD / quote asset, 24 h for crypto)

	// 股票 (A 股 / 港股 / 美股)
	Turnover  float64 `json:"turnover,omitempty"`   // 换手率 %
	PE        float64 `json:"pe,omitempty"`         // 市盈率 (TTM)
	PB        float64 `json:"pb,omitempty"`         // 市净率
	DivYield  float64 `json:"div_yield,omitempty"`  // 股息率 %
	High52W   float64 `json:"high_52w,omitempty"`   // 52 周最高
	Low52W    float64 `json:"low_52w,omitempty"`    // 52 周最低
	MarketCap float64 `json:"market_cap,omitempty"` // 总市值 (本币)
	LimitUp   float64 `json:"limit_up,omitempty"`
	LimitDown float64 `json:"limit_down,omitempty"`

	// Perpetual contracts
	MarkPrice       float64 `json:"mark_price,omitempty"`
	FundingRate     float64 `json:"funding_rate,omitempty"`
	NextFundingTime int64   `json:"next_funding_time,omitempty"` // unix ms

	Source string    `json:"source"` // tencent | binance | okx
	Time   time.Time `json:"time"`

	// fullCode is the Tencent exchange-qualified code (e.g. "AAPL.OQ") used for US K-line requests.
	fullCode string
}

// Candle is one K-line bar; T is the bar's open time (unix ms).
type Candle struct {
	T      int64   `json:"t"`
	Open   float64 `json:"o"`
	High   float64 `json:"h"`
	Low    float64 `json:"l"`
	Close  float64 `json:"c"`
	Volume float64 `json:"v"`
	Amount float64 `json:"a,omitempty"`
}

// Point is one intraday sample (1 min for A 股, 5 min for crypto).
type Point struct {
	T      int64   `json:"t"`
	Price  float64 `json:"p"`
	Avg    float64 `json:"avg,omitempty"` // 均价 (A 股 stocks)
	Volume float64 `json:"v"`
}

// Intraday is the 分时 series of one instrument (single trading day or 5-day).
type Intraday struct {
	Ref       string  `json:"ref"`
	PrevClose float64 `json:"prev_close"`
	// Session bounds (unix ms) so the chart can show the whole trading day before it ends.
	Start  int64    `json:"start"`
	End    int64    `json:"end"`
	Days   []string `json:"days,omitempty"` // trading dates present (5-day intraday)
	Points []Point  `json:"points"`
	Source string   `json:"source"`
}

// SearchItem is one search hit.
type SearchItem struct {
	Ref      string `json:"ref"`
	Name     string `json:"name"`
	Code     string `json:"code"`
	Kind     string `json:"kind"`
	Exchange string `json:"exchange"`
	Tag      string `json:"tag,omitempty"` // 沪 / 深 / 北 / 指数 / ETF ... or quote asset
}
