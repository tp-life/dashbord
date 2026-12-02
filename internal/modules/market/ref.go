package market

import (
	"errors"
	"regexp"
	"strings"

	"dashbord/internal/store"
)

// Exchanges / sources a ref can point at.
const (
	exCN  = "cn"  // A 股 (沪 / 深 / 北交所), quotes from Tencent
	exHK  = "hk"  // 港股 (HKEX), quotes from Tencent
	exUS  = "us"  // 美股 (NYSE / NASDAQ / AMEX), quotes from Tencent
	exBN  = "bn"  // Binance
	exOKX = "okx" // OKX
)

// Kinds of instrument.
const (
	kindStock = "stock"
	kindIndex = "index"
	kindSpot  = "spot"
	kindPerp  = "perp"
)

// Ref identifies one instrument: "cn:sh600519", "hk:00700", "hk:HSI", "us:AAPL", "us:.IXIC",
// "bn:spot:BTCUSDT", "bn:perp:BTCUSDT", "okx:spot:BTC-USDT", "okx:perp:BTC-USDT-SWAP".
type Ref struct {
	Raw      string
	Exchange string
	Kind     string
	Symbol   string
}

func (r Ref) Board() string {
	switch r.Exchange {
	case exCN:
		return store.MarketBoardCN
	case exHK:
		return store.MarketBoardHK
	case exUS:
		return store.MarketBoardUS
	default:
		return store.MarketBoardCrypto
	}
}

// isEquity reports whether the instrument is an equity/index fetched from Tencent (A 股 / 港股 / 美股).
func (r Ref) isEquity() bool {
	return r.Exchange == exCN || r.Exchange == exHK || r.Exchange == exUS
}

var (
	cnCodeRe     = regexp.MustCompile(`^(sh|sz|bj)\d{6}$`)
	hkStockRe    = regexp.MustCompile(`^\d{5}$`)
	hkIndexRe    = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,14}$`)
	usStockRe    = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,9}(\.[A-Z]{1,2})?$`)
	usIndexRe    = regexp.MustCompile(`^\.[A-Z0-9]{2,12}$`)
	binanceSymRe = regexp.MustCompile(`^[A-Z0-9]{2,20}$`)
	okxSymRe     = regexp.MustCompile(`^[A-Z0-9]{1,15}-[A-Z0-9]{2,10}(-SWAP)?$`)
)

// ParseRef validates and splits a ref string.
func ParseRef(s string) (Ref, error) {
	s = strings.TrimSpace(s)
	parts := strings.Split(s, ":")
	bad := errors.New("标的代码不正确：" + s)
	switch {
	case len(parts) == 2 && parts[0] == exCN:
		code := strings.ToLower(parts[1])
		if !cnCodeRe.MatchString(code) {
			return Ref{}, bad
		}
		return Ref{Raw: exCN + ":" + code, Exchange: exCN, Kind: cnKind(code), Symbol: code}, nil
	case len(parts) == 2 && parts[0] == exHK:
		code := strings.ToUpper(parts[1])
		switch {
		case hkStockRe.MatchString(code):
			return Ref{Raw: exHK + ":" + code, Exchange: exHK, Kind: kindStock, Symbol: "hk" + code}, nil
		case hkIndexRe.MatchString(code):
			return Ref{Raw: exHK + ":" + code, Exchange: exHK, Kind: kindIndex, Symbol: "hk" + code}, nil
		}
		return Ref{}, bad
	case len(parts) == 2 && parts[0] == exUS:
		code := strings.ToUpper(parts[1])
		switch {
		case usIndexRe.MatchString(code):
			return Ref{Raw: exUS + ":" + code, Exchange: exUS, Kind: kindIndex, Symbol: "us" + code}, nil
		case usStockRe.MatchString(code):
			return Ref{Raw: exUS + ":" + code, Exchange: exUS, Kind: kindStock, Symbol: "us" + code}, nil
		}
		return Ref{}, bad
	case len(parts) == 3 && (parts[0] == exBN || parts[0] == exOKX) && (parts[1] == kindSpot || parts[1] == kindPerp):
		sym := strings.ToUpper(parts[2])
		if parts[0] == exBN && !binanceSymRe.MatchString(sym) {
			return Ref{}, bad
		}
		if parts[0] == exOKX {
			if !okxSymRe.MatchString(sym) || strings.HasSuffix(sym, "-SWAP") != (parts[1] == kindPerp) {
				return Ref{}, bad
			}
		}
		return Ref{Raw: parts[0] + ":" + parts[1] + ":" + sym, Exchange: parts[0], Kind: parts[1], Symbol: sym}, nil
	}
	return Ref{}, bad
}

// cnKind guesses whether a code is an index from its range (sh000xxx, sz399xxx, bj899xxx).
func cnKind(code string) string {
	switch {
	case strings.HasPrefix(code, "sh000"), strings.HasPrefix(code, "sz399"), strings.HasPrefix(code, "bj899"):
		return kindIndex
	}
	return kindStock
}

// quoteAssets lists quote currencies recognised when splitting a Binance symbol, longest first.
var quoteAssets = []string{"FDUSD", "USDT", "USDC", "TUSD", "BUSD", "USD", "BTC", "ETH", "BNB", "EUR", "TRY", "BRL", "JPY"}

// splitBinance splits "BTCUSDT" into ("BTC", "USDT").
func splitBinance(sym string) (string, string) {
	for _, q := range quoteAssets {
		if strings.HasSuffix(sym, q) && len(sym) > len(q) {
			return strings.TrimSuffix(sym, q), q
		}
	}
	return sym, ""
}

// splitOKX splits "BTC-USDT" / "BTC-USDT-SWAP" into ("BTC", "USDT").
func splitOKX(inst string) (string, string) {
	p := strings.Split(inst, "-")
	if len(p) < 2 {
		return inst, ""
	}
	return p[0], p[1]
}

// pair returns the base and quote asset of a crypto ref.
func (r Ref) pair() (string, string) {
	if r.Exchange == exOKX {
		return splitOKX(r.Symbol)
	}
	return splitBinance(r.Symbol)
}

// okxEquivalent maps a Binance ref to the same instrument on OKX (fallback source).
func (r Ref) okxEquivalent() (Ref, bool) {
	if r.Exchange != exBN {
		return Ref{}, false
	}
	base, quote := splitBinance(r.Symbol)
	if quote == "" {
		return Ref{}, false
	}
	inst := base + "-" + quote
	if r.Kind == kindPerp {
		inst += "-SWAP"
	}
	return Ref{Raw: exOKX + ":" + r.Kind + ":" + inst, Exchange: exOKX, Kind: r.Kind, Symbol: inst}, true
}

// defaultName is the display name used before a quote supplies one.
func (r Ref) defaultName() string {
	switch r.Exchange {
	case exCN, exHK, exUS:
		return r.Symbol[2:]
	}
	base, _ := r.pair()
	return base
}
