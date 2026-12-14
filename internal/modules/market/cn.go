package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Equity data (A 股 / 港股 / 美股): Tencent (quotes, 分时, K 线, search) with Sina and Eastmoney
// as A 股 K-line fallbacks. All are unofficial public endpoints in mainland China, always reached directly.
var (
	tencentQuoteURL    = "https://qt.gtimg.cn/q="
	tencentMinuteURL   = "https://web.ifzq.gtimg.cn/appstock/app/minute/query"
	tencentUSMinuteURL = "https://web.ifzq.gtimg.cn/appstock/app/UsMinute/query"
	tencentKlineURL    = "https://web.ifzq.gtimg.cn/appstock/app/fqkline/get"
	tencentSearchURL   = "https://smartbox.gtimg.cn/s3/"
	eastmoneyKline     = "https://push2his.eastmoney.com/api/qt/stock/kline/get"
)

const cnBatch = 60

type cnClient struct {
	http      *http.Client
	breaker   *hostBreaker // secondary / fallback hosts (Eastmoney, Sina, CNINFO)
	qqBreaker *hostBreaker // primary Tencent hosts: short cooldown so wake-up blips recover fast
	cninfo    cninfoOrgCache
	// usFull maps "usAAPL" -> "usAAPL.OQ" (discovered from qt.gtimg.cn, needed by fqkline/get).
	usFull sync.Map
}

func newCNClient() *cnClient {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.IdleConnTimeout = 30 * time.Second
	tr.MaxIdleConnsPerHost = 8
	tr.TLSHandshakeTimeout = 5 * time.Second
	return &cnClient{
		http:      &http.Client{Timeout: 10 * time.Second, Transport: tr},
		breaker:   newHostBreaker(2, 5*time.Minute),
		qqBreaker: newHostBreaker(3, 15*time.Second),
	}
}

func (c *cnClient) primaryBreaker() *hostBreaker {
	if c.qqBreaker != nil {
		return c.qqBreaker
	}
	return c.breaker
}

func (c *cnClient) resetPrimaryBreakers() {
	if c.qqBreaker != nil {
		c.qqBreaker.resetAll()
	}
}

func (c *cnClient) get(ctx context.Context, u string, gbk bool) ([]byte, error) {
	host := hostOf(u)
	br := c.primaryBreaker()
	if !br.allow(host) {
		return nil, errCircuitOpen
	}
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", userAgent)
		req.Header.Set("Referer", "https://gu.qq.com/")
		resp, err := c.http.Do(req)
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, err
			}
			// Drop potentially stale keep-alive sockets (e.g. after overnight sleep) and retry once.
			c.http.CloseIdleConnections()
			continue
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
				br.recordFail(host)
			}
			return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
		}
		var r io.Reader = io.LimitReader(resp.Body, 8<<20)
		if gbk {
			r = simplifiedchinese.GBK.NewDecoder().Reader(r)
		}
		body, err := io.ReadAll(r)
		resp.Body.Close()
		if err != nil {
			lastErr = err
			if ctx.Err() != nil {
				return nil, err
			}
			c.http.CloseIdleConnections()
			continue
		}
		br.recordOK(host)
		return body, nil
	}
	if ctx.Err() == nil {
		br.recordFail(host)
	}
	return nil, lastErr
}

// quotes fetches the latest quotes of Tencent equity codes ("sh600519", "hk00700", "usAAPL"), keyed by symbol.
func (c *cnClient) quotes(ctx context.Context, codes []string) (map[string]Quote, error) {
	out := map[string]Quote{}
	for i := 0; i < len(codes); i += cnBatch {
		end := min(i+cnBatch, len(codes))
		body, err := c.get(ctx, tencentQuoteURL+strings.Join(codes[i:end], ","), true)
		if err != nil {
			return out, fmt.Errorf("腾讯行情: %w", err)
		}
		for _, line := range strings.Split(string(body), ";") {
			if q, ok := parseTencentQuote(line); ok {
				sym := tencentSymbolFromQuote(q)
				if q.Exchange == exUS && q.fullCode != "" {
					c.usFull.Store(sym, "us"+q.fullCode)
				}
				out[sym] = q
			}
		}
	}
	return out, nil
}

func tencentSymbolFromQuote(q Quote) string {
	switch q.Exchange {
	case exCN:
		return strings.TrimPrefix(q.Ref, "cn:")
	case exHK:
		return "hk" + strings.TrimPrefix(q.Ref, "hk:")
	case exUS:
		return "us" + strings.TrimPrefix(q.Ref, "us:")
	}
	return q.Code
}

// parseTencentQuote parses one `v_sh600519="..."`, `v_hk00700="..."` or `v_usAAPL="..."` record.
func parseTencentQuote(line string) (Quote, bool) {
	line = strings.TrimSpace(line)
	eq := strings.IndexByte(line, '=')
	if !strings.HasPrefix(line, "v_") || eq < 0 {
		return Quote{}, false
	}
	rawSym := line[2:eq]
	lower := strings.ToLower(rawSym)
	f := strings.Split(strings.Trim(line[eq+1:], `"`), "~")
	if len(f) < 50 {
		return Quote{}, false
	}
	num := func(i int) float64 {
		if i >= len(f) {
			return 0
		}
		v, _ := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
		return v
	}

	var q Quote
	switch {
	case cnCodeRe.MatchString(lower):
		kind := cnKind(lower)
		if len(f) > 61 {
			switch t := f[61]; {
			case t == "ZS":
				kind = kindIndex
			case t != "":
				kind = kindStock
			}
		}
		q = Quote{
			Ref: "cn:" + lower, Exchange: exCN, Kind: kind, Name: cleanName(f[1]), Code: f[2],
			Price: num(3), PrevClose: num(4), Open: num(5), Volume: num(6),
			Change: num(31), ChangePct: num(32), High: num(33), Low: num(34),
			Turnover: num(38), PE: num(39), Source: "tencent",
		}
		// "price/volume/amount" with the exact amount in yuan; field 37 is the same in 万元.
		if p := strings.Split(f[35], "/"); len(p) == 3 {
			q.Amount, _ = strconv.ParseFloat(p[2], 64)
		}
		if q.Amount == 0 {
			q.Amount = num(37) * 1e4
		}
		if kind == kindStock {
			q.MarketCap = num(45) * 1e8
			if v := num(47); v > 0 {
				q.LimitUp = v
			}
			if v := num(48); v > 0 {
				q.LimitDown = v
			}
		} else {
			q.PE = 0
		}
		if t, err := time.ParseInLocation("20060102150405", f[30], shanghai); err == nil {
			q.Time = t
		}

	case strings.HasPrefix(lower, "hk"):
		code := strings.ToUpper(rawSym[2:])
		if !hkStockRe.MatchString(code) && !hkIndexRe.MatchString(code) {
			return Quote{}, false
		}
		kind := kindIndex
		if hkStockRe.MatchString(code) {
			kind = kindStock
		}
		if len(f) > 63 {
			switch f[63] {
			case "ZS":
				kind = kindIndex
			case "":
			default:
				kind = kindStock
			}
		}
		q = Quote{
			Ref: "hk:" + code, Exchange: exHK, Kind: kind, Name: cleanName(f[1]), Code: code,
			Price: num(3), PrevClose: num(4), Open: num(5), Volume: num(6),
			Change: num(31), ChangePct: num(32), High: num(33), Low: num(34),
			Source: "tencent",
		}
		if kind == kindStock {
			q.Amount = num(37)
			q.Turnover = num(59)
			q.PE = num(39)
			q.MarketCap = num(45) * 1e8
		} else {
			q.Amount = num(37) * 1e4
		}
		if t, err := time.ParseInLocation("2006/01/02 15:04:05", strings.TrimSpace(f[30]), shanghai); err == nil {
			q.Time = t
		}

	case strings.HasPrefix(lower, "us"):
		code := strings.ToUpper(rawSym[2:])
		if !usIndexRe.MatchString(code) && !usStockRe.MatchString(code) {
			return Quote{}, false
		}
		kind := kindStock
		if usIndexRe.MatchString(code) {
			kind = kindIndex
		}
		if len(f) > 56 {
			switch f[56] {
			case "ZS":
				kind = kindIndex
			case "":
			default:
				kind = kindStock
			}
		}
		q = Quote{
			Ref: "us:" + code, Exchange: exUS, Kind: kind, Name: cleanName(f[1]), Code: code,
			Price: num(3), PrevClose: num(4), Open: num(5), Volume: num(6),
			Change: num(31), ChangePct: num(32), High: num(33), Low: num(34),
			Source: "tencent", fullCode: strings.TrimSpace(f[2]),
		}
		if kind == kindStock {
			q.Amount = num(37)
			q.Turnover = num(38)
			q.PE = num(39)
			q.MarketCap = num(45) * 1e8
		}
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", strings.TrimSpace(f[30]), newYork); err == nil {
			q.Time = t
		}

	default:
		return Quote{}, false
	}

	// Suspended / not yet traded today: no price, show the previous close.
	if q.Price == 0 {
		q.Price = q.PrevClose
	}
	return q, q.Name != ""
}

// intraday returns today's 1-minute series of one equity ref (A 股 / 港股 / 美股).
func (c *cnClient) intraday(ctx context.Context, r Ref) (Intraday, error) {
	endpoint := tencentMinuteURL
	loc := shanghai
	closeHour := 15
	if r.Exchange == exHK {
		closeHour = 16
	} else if r.Exchange == exUS {
		endpoint = tencentUSMinuteURL
		loc = newYork
		closeHour = 16
	}
	body, err := c.get(ctx, endpoint+"?code="+url.QueryEscape(r.Symbol), false)
	if err != nil {
		return Intraday{}, fmt.Errorf("腾讯分时: %w", err)
	}
	var resp struct {
		Code int `json:"code"`
		Data map[string]struct {
			Data struct {
				Data []string `json:"data"`
				Date string   `json:"date"`
			} `json:"data"`
			Qt map[string]json.RawMessage `json:"qt"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return Intraday{}, fmt.Errorf("腾讯分时: %w", err)
	}
	d, ok := resp.Data[r.Symbol]
	if !ok {
		return Intraday{}, errors.New("腾讯分时: 没有该代码的数据")
	}
	var qt []string
	if raw, ok := d.Qt[r.Symbol]; ok {
		_ = json.Unmarshal(raw, &qt)
	}
	day, err := time.ParseInLocation("20060102", d.Data.Date, loc)
	if err != nil && len(qt) > 30 {
		s := strings.TrimSpace(qt[30])
		if len(s) >= 10 {
			day, err = time.ParseInLocation("2006-01-02", strings.ReplaceAll(s[:10], "/", "-"), loc)
		}
	}
	if err != nil {
		now := time.Now().In(loc)
		day = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	}
	out := Intraday{
		Ref:    r.Raw,
		Start:  day.Add(9*time.Hour + 30*time.Minute).UnixMilli(),
		End:    day.Add(time.Duration(closeHour) * time.Hour).UnixMilli(),
		Source: "tencent",
	}
	if len(qt) > 4 {
		out.PrevClose, _ = strconv.ParseFloat(qt[4], 64)
	}
	isIndex := r.Kind == kindIndex
	if r.Exchange == exCN && len(qt) > 61 && qt[61] == "ZS" {
		isIndex = true
	}
	var prevVol float64
	for _, row := range d.Data.Data {
		p := strings.Fields(row)
		if len(p) < 3 || len(p[0]) != 4 {
			continue
		}
		hh, _ := strconv.Atoi(p[0][:2])
		mm, _ := strconv.Atoi(p[0][2:])
		price, _ := strconv.ParseFloat(p[1], 64)
		vol, _ := strconv.ParseFloat(p[2], 64)
		pt := Point{T: day.Add(time.Duration(hh)*time.Hour + time.Duration(mm)*time.Minute).UnixMilli(), Price: price, Volume: max(vol-prevVol, 0)}
		prevVol = vol
		if len(p) >= 4 && !isIndex && vol > 0 {
			amt, _ := strconv.ParseFloat(p[3], 64)
			if r.Exchange == exCN {
				pt.Avg = amt / (vol * 100)
			} else if r.Exchange == exHK {
				pt.Avg = amt / vol
			}
		}
		out.Points = append(out.Points, pt)
	}
	return out, nil
}

var cnPeriods = map[string]string{"1d": "day", "1w": "week", "1M": "month"}

// usKlineSymbol resolves "usAAPL" -> "usAAPL.OQ" so Tencent's fqkline endpoint returns full history.
func (c *cnClient) usKlineSymbol(ctx context.Context, sym string) string {
	if strings.HasPrefix(sym, "us.") {
		return sym
	}
	if v, ok := c.usFull.Load(sym); ok {
		return v.(string)
	}
	if qs, err := c.quotes(ctx, []string{sym}); err == nil {
		if q, ok := qs[sym]; ok && q.fullCode != "" {
			full := "us" + q.fullCode
			c.usFull.Store(sym, full)
			return full
		}
	}
	return sym
}

// kline returns up to limit forward-adjusted bars ending before `before` (unix ms, 0 = latest),
// oldest first.
func (c *cnClient) kline(ctx context.Context, r Ref, period string, before int64, limit int) ([]Candle, string, error) {
	p, ok := cnPeriods[period]
	if !ok {
		return nil, "", errors.New("股票只支持日 K、周 K、月 K")
	}
	sym := r.Symbol
	loc := shanghai
	if r.Exchange == exUS {
		sym = c.usKlineSymbol(ctx, r.Symbol)
		loc = newYork
	}
	bars, err := c.tencentKline(ctx, sym, p, before, limit, loc)
	if err == nil {
		return bars, "tencent", nil
	}
	if r.Exchange != exCN {
		return nil, "", err
	}
	if bars, err2 := c.sinaKline(ctx, r.Symbol, period, before, limit); err2 == nil {
		return bars, "sina", nil
	}
	bars, err3 := c.eastmoneyKline(ctx, r.Symbol, period, before, limit)
	if err3 == nil {
		return bars, "eastmoney", nil
	}
	return nil, "", fmt.Errorf("%v；%v", err, err3)
}

func endDate(before int64, loc *time.Location) string {
	if before <= 0 {
		return ""
	}
	return time.UnixMilli(before).In(loc).AddDate(0, 0, -1).Format("2006-01-02")
}

func (c *cnClient) tencentKline(ctx context.Context, code, p string, before int64, limit int, loc *time.Location) ([]Candle, error) {
	param := fmt.Sprintf("%s,%s,,%s,%d,qfq", code, p, endDate(before, loc), limit)
	body, err := c.get(ctx, tencentKlineURL+"?param="+url.QueryEscape(param), false)
	if err != nil {
		return nil, fmt.Errorf("腾讯 K 线: %w", err)
	}
	var resp struct {
		Code int                                   `json:"code"`
		Msg  string                                `json:"msg"`
		Data map[string]map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("腾讯 K 线: %w", err)
	}
	d := resp.Data[code]
	raw, ok := d["qfq"+p]
	if !ok {
		raw, ok = d[p]
	}
	if !ok {
		return nil, errors.New("腾讯 K 线: 没有数据")
	}
	var rows [][]any
	if err := json.Unmarshal(raw, &rows); err != nil {
		return nil, fmt.Errorf("腾讯 K 线: %w", err)
	}
	out := make([]Candle, 0, len(rows))
	for _, r := range rows {
		if len(r) < 6 {
			continue
		}
		ds, _ := r[0].(string)
		t, err := time.ParseInLocation("2006-01-02", ds, loc)
		if err != nil {
			continue
		}
		// Tencent order: date, open, close, high, low, volume.
		out = append(out, Candle{T: t.UnixMilli(), Open: anyFloat(r[1]), Close: anyFloat(r[2]), High: anyFloat(r[3]), Low: anyFloat(r[4]), Volume: anyFloat(r[5])})
	}
	return out, nil
}

func (c *cnClient) eastmoneyKline(ctx context.Context, code, period string, before int64, limit int) ([]Candle, error) {
	klt := map[string]string{"1d": "101", "1w": "102", "1M": "103"}[period]
	secid := "0." + code[2:]
	if strings.HasPrefix(code, "sh") {
		secid = "1." + code[2:]
	}
	end := "20500101"
	if before > 0 {
		end = time.UnixMilli(before).In(shanghai).AddDate(0, 0, -1).Format("20060102")
	}
	q := url.Values{
		"secid": {secid}, "klt": {klt}, "fqt": {"1"}, "end": {end}, "lmt": {strconv.Itoa(limit)},
		"fields1": {"f1,f2,f3"}, "fields2": {"f51,f52,f53,f54,f55,f56,f57"},
	}
	body, err := c.emGet(ctx, eastmoneyKline+"?"+q.Encode(), "https://quote.eastmoney.com/")
	if err != nil {
		return nil, fmt.Errorf("东方财富 K 线: %w", err)
	}
	var resp struct {
		Data *struct {
			Klines []string `json:"klines"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("东方财富 K 线: %w", err)
	}
	if resp.Data == nil {
		return nil, errors.New("东方财富 K 线: 没有数据")
	}
	out := make([]Candle, 0, len(resp.Data.Klines))
	for _, row := range resp.Data.Klines {
		p := strings.Split(row, ",")
		if len(p) < 7 {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02", p[0], shanghai)
		if err != nil {
			continue
		}
		f := func(s string) float64 { v, _ := strconv.ParseFloat(s, 64); return v }
		// Eastmoney order: date, open, close, high, low, volume, amount.
		out = append(out, Candle{T: t.UnixMilli(), Open: f(p[1]), Close: f(p[2]), High: f(p[3]), Low: f(p[4]), Volume: f(p[5]), Amount: f(p[6])})
	}
	return out, nil
}

var usSuffixTags = map[string]string{
	".OQ": "纳斯达克",
	".N":  "纽交所",
	".AM": "美交所",
	".A":  "美交所",
	".P":  "美交所",
	".PS": "OTC",
	".PK": "OTC",
}

// splitUSSuffix strips Tencent's exchange suffix (".OQ", ".N", ".AM", ...) from a US ticker.
func splitUSSuffix(raw string) (string, string) {
	u := strings.ToUpper(strings.TrimSpace(raw))
	for suf, tag := range usSuffixTags {
		if strings.HasSuffix(u, suf) && len(u) > len(suf) {
			return strings.TrimSuffix(u, suf), tag
		}
	}
	return u, "美股"
}

// search looks up A 股, 港股 or 美股 stocks, indices and funds by code, pinyin initials or name.
func (c *cnClient) search(ctx context.Context, board, q string) ([]SearchItem, error) {
	t := "all"
	if board == store.MarketBoardHK {
		t = "hk"
	} else if board == store.MarketBoardUS {
		t = "us"
	}
	u := tencentSearchURL + "?v=2&t=" + t + "&c=1&q=" + url.QueryEscape(q)
	body, err := c.get(ctx, u, false)
	if err != nil {
		return nil, fmt.Errorf("腾讯搜索: %w", err)
	}
	s := string(body)
	if idx := strings.Index(s, `v_hint="`); idx >= 0 {
		s = s[idx+len(`v_hint="`):]
		if end := strings.IndexByte(s, '"'); end >= 0 {
			s = s[:end]
		}
	} else {
		i, j := strings.IndexByte(s, '"'), strings.LastIndexByte(s, '"')
		if i < 0 || j <= i {
			return []SearchItem{}, nil
		}
		s = s[i+1 : j]
	}
	payload := s
	if un, err := strconv.Unquote(`"` + payload + `"`); err == nil {
		payload = un
	}
	out := []SearchItem{}
	seen := map[string]bool{}
	for _, rec := range strings.Split(payload, "^") {
		f := strings.Split(rec, "~")
		if len(f) < 5 {
			continue
		}
		mkt, rawCode, name, typ := f[0], f[1], f[2], f[4]
		var item SearchItem
		switch board {
		case store.MarketBoardCN:
			if mkt != "sh" && mkt != "sz" && mkt != "bj" {
				continue
			}
			full := mkt + rawCode
			if !cnCodeRe.MatchString(full) {
				continue
			}
			kind, tag := kindStock, map[string]string{"sh": "沪", "sz": "深", "bj": "北"}[mkt]
			switch {
			case typ == "ZS":
				kind, tag = kindIndex, "指数"
			case strings.HasPrefix(typ, "GP"):
			case typ == "ETF" || typ == "LOF":
				tag = typ
			default:
				continue
			}
			item = SearchItem{Ref: "cn:" + full, Name: cleanName(name), Code: rawCode, Kind: kind, Exchange: exCN, Tag: tag}

		case store.MarketBoardHK:
			if mkt != "hk" {
				continue
			}
			code := strings.ToUpper(rawCode)
			kind, tag := kindStock, "港股"
			switch {
			case typ == "ZS":
				if !hkIndexRe.MatchString(code) {
					continue
				}
				kind, tag = kindIndex, "指数"
			case strings.HasPrefix(typ, "GP") || typ == "ETF" || typ == "LOF":
				if !hkStockRe.MatchString(code) {
					continue
				}
				if typ == "ETF" || typ == "LOF" {
					tag = typ
				}
			default:
				continue
			}
			item = SearchItem{Ref: "hk:" + code, Name: cleanName(name), Code: code, Kind: kind, Exchange: exHK, Tag: tag}

		case store.MarketBoardUS:
			if mkt != "us" {
				continue
			}
			var code, kind, tag string
			switch {
			case typ == "ZS":
				code = strings.ToUpper(rawCode)
				if !strings.HasPrefix(code, ".") {
					code = "." + code
				}
				if !usIndexRe.MatchString(code) {
					continue
				}
				kind, tag = kindIndex, "指数"
			case strings.HasPrefix(typ, "GP") || typ == "ETF":
				code, tag = splitUSSuffix(rawCode)
				if !usStockRe.MatchString(code) {
					continue
				}
				kind = kindStock
				if typ == "ETF" || typ == "GP-ETF" {
					tag = "ETF"
				}
			default:
				continue
			}
			item = SearchItem{Ref: "us:" + code, Name: cleanName(name), Code: code, Kind: kind, Exchange: exUS, Tag: tag}
		}
		if item.Ref == "" || seen[item.Ref] {
			continue
		}
		seen[item.Ref] = true
		out = append(out, item)
	}
	return out, nil
}

// cleanName drops the padding spaces Tencent puts into short names ("五 粮 液").
func cleanName(s string) string { return strings.Join(strings.Fields(s), "") }

func anyFloat(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}
