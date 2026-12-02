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
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// A 股 data: Tencent (quotes, 分时, K 线, search) with Eastmoney as the K-line fallback. Both are
// unofficial public endpoints in mainland China, always reached directly.
var (
	tencentQuoteURL  = "https://qt.gtimg.cn/q="
	tencentMinuteURL = "https://web.ifzq.gtimg.cn/appstock/app/minute/query"
	tencentKlineURL  = "https://web.ifzq.gtimg.cn/appstock/app/fqkline/get"
	tencentSearchURL = "https://smartbox.gtimg.cn/s3/"
	eastmoneyKline   = "https://push2his.eastmoney.com/api/qt/stock/kline/get"
)

const cnBatch = 60

type cnClient struct {
	http *http.Client
}

func (c *cnClient) get(ctx context.Context, u string, gbk bool) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Referer", "https://gu.qq.com/")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var r io.Reader = io.LimitReader(resp.Body, 8<<20)
	if gbk {
		r = simplifiedchinese.GBK.NewDecoder().Reader(r)
	}
	return io.ReadAll(r)
}

// quotes fetches the latest quotes of A 股 codes ("sh600519"), keyed by code.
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
				out[strings.TrimPrefix(q.Ref, "cn:")] = q
			}
		}
	}
	return out, nil
}

// parseTencentQuote parses one `v_sh600519="1~贵州茅台~600519~…";` record.
func parseTencentQuote(line string) (Quote, bool) {
	line = strings.TrimSpace(line)
	eq := strings.IndexByte(line, '=')
	if !strings.HasPrefix(line, "v_") || eq < 0 {
		return Quote{}, false
	}
	code := strings.ToLower(line[2:eq])
	if !cnCodeRe.MatchString(code) {
		return Quote{}, false
	}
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
	kind := cnKind(code)
	if len(f) > 61 {
		switch t := f[61]; {
		case t == "ZS":
			kind = kindIndex
		case t != "":
			kind = kindStock
		}
	}
	q := Quote{
		Ref: "cn:" + code, Exchange: exCN, Kind: kind, Name: cleanName(f[1]), Code: f[2],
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
	// Suspended / not yet traded today: no price, show the previous close.
	if q.Price == 0 {
		q.Price = q.PrevClose
	}
	if t, err := time.ParseInLocation("20060102150405", f[30], shanghai); err == nil {
		q.Time = t
	}
	return q, q.Name != ""
}

// intraday returns today's 1-minute series of one code.
func (c *cnClient) intraday(ctx context.Context, code string) (Intraday, error) {
	body, err := c.get(ctx, tencentMinuteURL+"?code="+url.QueryEscape(code), false)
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
	d, ok := resp.Data[code]
	if !ok {
		return Intraday{}, errors.New("腾讯分时: 没有该代码的数据")
	}
	day, err := time.ParseInLocation("20060102", d.Data.Date, shanghai)
	if err != nil {
		day = time.Now().In(shanghai)
		day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, shanghai)
	}
	out := Intraday{
		Ref:    "cn:" + code,
		Start:  day.Add(9*time.Hour + 30*time.Minute).UnixMilli(),
		End:    day.Add(15 * time.Hour).UnixMilli(),
		Source: "tencent",
	}
	var qt []string
	if raw, ok := d.Qt[code]; ok {
		_ = json.Unmarshal(raw, &qt)
	}
	if len(qt) > 4 {
		out.PrevClose, _ = strconv.ParseFloat(qt[4], 64)
	}
	isIndex := cnKind(code) == kindIndex
	if len(qt) > 61 && qt[61] == "ZS" {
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
			pt.Avg = amt / (vol * 100)
		}
		out.Points = append(out.Points, pt)
	}
	return out, nil
}

var cnPeriods = map[string]string{"1d": "day", "1w": "week", "1M": "month"}

// kline returns up to limit forward-adjusted bars ending before `before` (unix ms, 0 = latest),
// oldest first.
func (c *cnClient) kline(ctx context.Context, code, period string, before int64, limit int) ([]Candle, string, error) {
	p, ok := cnPeriods[period]
	if !ok {
		return nil, "", errors.New("A 股只支持日 K、周 K、月 K")
	}
	bars, err := c.tencentKline(ctx, code, p, before, limit)
	if err == nil {
		return bars, "tencent", nil
	}
	bars, err2 := c.eastmoneyKline(ctx, code, period, before, limit)
	if err2 == nil {
		return bars, "eastmoney", nil
	}
	return nil, "", fmt.Errorf("%v；%v", err, err2)
}

func endDate(before int64) string {
	if before <= 0 {
		return ""
	}
	return time.UnixMilli(before).In(shanghai).AddDate(0, 0, -1).Format("2006-01-02")
}

func (c *cnClient) tencentKline(ctx context.Context, code, p string, before int64, limit int) ([]Candle, error) {
	param := fmt.Sprintf("%s,%s,,%s,%d,qfq", code, p, endDate(before), limit)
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
		t, err := time.ParseInLocation("2006-01-02", ds, shanghai)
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
	body, err := c.get(ctx, eastmoneyKline+"?"+q.Encode(), false)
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

// search looks up A 股 stocks, indices and funds by code, pinyin initials or name.
func (c *cnClient) search(ctx context.Context, q string) ([]SearchItem, error) {
	u := tencentSearchURL + "?v=2&t=all&c=1&q=" + url.QueryEscape(q)
	body, err := c.get(ctx, u, false)
	if err != nil {
		return nil, fmt.Errorf("腾讯搜索: %w", err)
	}
	s := string(body)
	i, j := strings.IndexByte(s, '"'), strings.LastIndexByte(s, '"')
	if i < 0 || j <= i {
		return []SearchItem{}, nil
	}
	payload := s[i+1 : j]
	if un, err := strconv.Unquote(`"` + payload + `"`); err == nil {
		payload = un
	}
	out := []SearchItem{}
	for _, rec := range strings.Split(payload, "^") {
		f := strings.Split(rec, "~")
		if len(f) < 5 {
			continue
		}
		mkt, code, name, typ := f[0], f[1], f[2], f[4]
		if mkt != "sh" && mkt != "sz" && mkt != "bj" {
			continue
		}
		full := mkt + code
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
		out = append(out, SearchItem{Ref: "cn:" + full, Name: cleanName(name), Code: code, Kind: kind, Exchange: exCN, Tag: tag})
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
