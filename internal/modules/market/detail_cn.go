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
)

// Detail sections of an A 股 instrument: 五档盘口, 资讯, 公告, 资金流向, 基本面 and 所属板块. Each is
// fetched on demand from Tencent / Eastmoney, cached on its own and fails on its own.

var (
	emNoticeURL  = "https://np-anotice-stock.eastmoney.com/api/security/ann"
	emSearchURL  = "https://search-api-web.eastmoney.com/search/jsonp"
	emFlowURL    = "https://push2.eastmoney.com/api/qt/stock/fflow/kline/get"
	emFlowDayURL = "https://push2his.eastmoney.com/api/qt/stock/fflow/daykline/get"
	emSlistURL   = "https://push2.eastmoney.com/api/qt/slist/get"
	emClistURL   = "https://push2.eastmoney.com/api/qt/clist/get"
	emSurveyURL  = "https://emweb.securities.eastmoney.com/PC_HSF10/CompanySurvey/PageAjax"
	emDataURL    = "https://datacenter.eastmoney.com/securities/api/data/v1/get"
	// Public token the Eastmoney quote pages send with push2 list queries.
	emUT = "fa5fd1943c7b386f172d6893dbfba10b"
)

// Level is one price level of an order book. V is in 手 for A 股, base asset for crypto.
type Level struct {
	P float64 `json:"p"`
	V float64 `json:"v"`
}

// Book is a snapshot of the best bids and asks (best first).
type Book struct {
	Ref  string  `json:"ref"`
	Bids []Level `json:"bids"`
	Asks []Level `json:"asks"`
	// A 股: 外盘 / 内盘 (active buy / sell volume today, 手).
	Outer float64 `json:"outer,omitempty"`
	Inner float64 `json:"inner,omitempty"`
}

// NewsItem is one headline (资讯 or 公告).
type NewsItem struct {
	Title  string   `json:"title"`
	URL    string   `json:"url"`
	Time   string   `json:"time"` // "2006-01-02 15:04"
	Source string   `json:"source,omitempty"`
	Digest string   `json:"digest,omitempty"`
	Tags   []string `json:"tags,omitempty"`
}

// FlowSplit is the net inflow (CNY) by order size.
type FlowSplit struct {
	Main   float64 `json:"main"`   // 主力 = 超大单 + 大单
	Huge   float64 `json:"huge"`   // 超大单
	Large  float64 `json:"large"`  // 大单
	Medium float64 `json:"medium"` // 中单
	Small  float64 `json:"small"`  // 小单
}

// FlowPoint is one sample of a flow series: cumulative main net inflow for the intraday series,
// the day's main net inflow for the daily one.
type FlowPoint struct {
	T    int64   `json:"t"`
	Main float64 `json:"main"`
}

// Flow is the 资金流向 of a stock.
type Flow struct {
	Ref    string      `json:"ref"`
	Today  FlowSplit   `json:"today"`
	Day    string      `json:"day"`
	Minute []FlowPoint `json:"minute"`
	Daily  []FlowPoint `json:"daily"`
	Source string      `json:"source,omitempty"`
}

// FinRow is one reporting period of key financials.
type FinRow struct {
	Period      string  `json:"period"` // 2026三季报
	Revenue     float64 `json:"revenue"`
	RevenueYoY  float64 `json:"revenue_yoy"`
	Profit      float64 `json:"profit"` // 归母净利润
	ProfitYoY   float64 `json:"profit_yoy"`
	ROE         float64 `json:"roe"`
	GrossMargin float64 `json:"gross_margin"`
	EPS         float64 `json:"eps"`
	BPS         float64 `json:"bps"`
}

// Profile is the 基本面 of a stock.
type Profile struct {
	Ref       string   `json:"ref"`
	FullName  string   `json:"full_name"`
	Industry  string   `json:"industry"`
	Market    string   `json:"market"`
	Listed    string   `json:"listed"`
	Founded   string   `json:"founded"`
	Chairman  string   `json:"chairman,omitempty"`
	Employees int      `json:"employees,omitempty"`
	Province  string   `json:"province,omitempty"`
	Website   string   `json:"website,omitempty"`
	Intro     string   `json:"intro"`
	Business  string   `json:"business,omitempty"`
	Fin       []FinRow `json:"fin"`
	Source    string   `json:"source,omitempty"`
}

// BoardItem is a sector (行业 / 概念 板块) with today's change.
type BoardItem struct {
	Code      string  `json:"code"` // BK1277
	Name      string  `json:"name"`
	ChangePct float64 `json:"change_pct"`
	Leader    string  `json:"leader,omitempty"` // 领涨股 name
	LeaderPct float64 `json:"leader_pct,omitempty"`
}

// Member is one stock of a sector.
type Member struct {
	Ref       string  `json:"ref"`
	Name      string  `json:"name"`
	Code      string  `json:"code"`
	Price     float64 `json:"price"`
	ChangePct float64 `json:"change_pct"`
	Amount    float64 `json:"amount,omitempty"` // 成交额 (rankings)
}

// emSecID turns "sh600519" into Eastmoney's "1.600519".
func emSecID(code string) string {
	if strings.HasPrefix(code, "sh") {
		return "1." + code[2:]
	}
	return "0." + code[2:]
}

// emRef turns an Eastmoney (market, code) pair into a ref.
func emRef(market int, code string) string {
	switch {
	case market == 1:
		return "cn:sh" + code
	case strings.HasPrefix(code, "8"), strings.HasPrefix(code, "4"), strings.HasPrefix(code, "92"):
		return "cn:bj" + code
	}
	return "cn:sz" + code
}

// emSlots caps concurrent Eastmoney requests: bursts get answered with 502.
var emSlots = make(chan struct{}, 3)

// emGet fetches an Eastmoney URL, protected by the per-host circuit breaker and retrying once
// on transient 5xx / disconnect errors.
func (c *cnClient) emGet(ctx context.Context, u, referer string) ([]byte, error) {
	host := hostOf(u)
	if !c.breaker.allow(host) {
		return nil, errCircuitOpen
	}
	select {
	case emSlots <- struct{}{}:
		defer func() { <-emSlots }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if referer == "" {
		referer = "https://quote.eastmoney.com/"
	}
	var last error
	for i := 0; i < 2; i++ {
		if i > 0 {
			select {
			case <-time.After(300 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36")
		req.Header.Set("Referer", referer)
		resp, err := c.http.Do(req)
		if err != nil {
			last = err
			if ctx.Err() != nil {
				break
			}
			continue
		}
		body, err := readLimited(resp, 4<<20)
		if err != nil {
			last = err
			if resp.StatusCode < 500 && resp.StatusCode != http.StatusOK {
				break
			}
			continue
		}
		c.breaker.recordOK(host)
		return body, nil
	}
	if ctx.Err() == nil {
		c.breaker.recordFail(host)
	}
	return nil, last
}

func readLimited(resp *http.Response, n int64) ([]byte, error) {
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, n))
}

// book reads the five best bids and asks from Tencent's quote record (fields 9–28).
func (c *cnClient) book(ctx context.Context, code string) (Book, error) {
	body, err := c.get(ctx, tencentQuoteURL+code, true)
	if err != nil {
		return Book{}, fmt.Errorf("腾讯行情: %w", err)
	}
	b, ok := parseTencentBook(string(body))
	if !ok {
		return Book{}, errors.New("腾讯行情: 没有盘口数据")
	}
	b.Ref = "cn:" + code
	return b, nil
}

func parseTencentBook(line string) (Book, bool) {
	eq := strings.IndexByte(line, '=')
	if eq < 0 {
		return Book{}, false
	}
	f := strings.Split(strings.Trim(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(line[eq+1:]), ";")), `"`), "~")
	if len(f) < 30 {
		return Book{}, false
	}
	num := func(i int) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
		return v
	}
	var b Book
	for i := 0; i < 5; i++ {
		if p := num(9 + 2*i); p > 0 {
			b.Bids = append(b.Bids, Level{P: p, V: num(10 + 2*i)})
		}
		if p := num(19 + 2*i); p > 0 {
			b.Asks = append(b.Asks, Level{P: p, V: num(20 + 2*i)})
		}
	}
	b.Outer, b.Inner = num(7), num(8)
	return b, true
}

// notices lists the latest announcements of a stock: CNINFO official disclosure first, Eastmoney fallback.
func (c *cnClient) notices(ctx context.Context, code string, page int) ([]NewsItem, string, error) {
	items, err := c.cninfoNotices(ctx, code, page)
	if err == nil {
		return items, "cninfo", nil
	}
	items2, err2 := c.emNotices(ctx, code, page)
	if err2 == nil {
		return items2, "eastmoney", nil
	}
	return nil, "", fmt.Errorf("%v；%v", err, err2)
}

func (c *cnClient) emNotices(ctx context.Context, code string, page int) ([]NewsItem, error) {
	q := url.Values{
		"sr": {"-1"}, "page_size": {"20"}, "page_index": {strconv.Itoa(page)}, "ann_type": {"A"},
		"client_source": {"web"}, "stock_list": {code[2:]},
	}
	body, err := c.emGet(ctx, emNoticeURL+"?"+q.Encode(), "https://data.eastmoney.com/")
	if err != nil {
		return nil, fmt.Errorf("东方财富公告: %w", err)
	}
	var resp struct {
		Data struct {
			List []struct {
				ArtCode     string `json:"art_code"`
				Title       string `json:"title"`
				NoticeDate  string `json:"notice_date"`
				DisplayTime string `json:"display_time"`
				Columns     []struct {
					Name string `json:"column_name"`
				} `json:"columns"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("东方财富公告: %w", err)
	}
	out := make([]NewsItem, 0, len(resp.Data.List))
	for _, a := range resp.Data.List {
		t := a.DisplayTime
		if t == "" {
			t = a.NoticeDate
		}
		it := NewsItem{
			Title: a.Title, Time: shortTime(t),
			URL: "https://data.eastmoney.com/notices/detail/" + code[2:] + "/" + a.ArtCode + ".html",
		}
		for _, col := range a.Columns {
			if col.Name != "" && len(it.Tags) < 2 {
				it.Tags = append(it.Tags, col.Name)
			}
		}
		out = append(out, it)
	}
	return out, nil
}

// shortTime trims "2026-11-27 17:35:56:327" to "2026-11-27 17:35".
func shortTime(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

// searchNews searches Eastmoney's news for a keyword (newest first).
func (c *cnClient) searchNews(ctx context.Context, keyword string, page int) ([]NewsItem, error) {
	param, _ := json.Marshal(map[string]any{
		"uid": "", "keyword": keyword, "type": []string{"cmsArticleWebOld"},
		"client": "web", "clientType": "web", "clientVersion": "curr",
		"param": map[string]any{"cmsArticleWebOld": map[string]any{
			"searchScope": "default", "sort": "time", "pageIndex": page, "pageSize": 20, "preTag": "", "postTag": "",
		}},
	})
	q := url.Values{"cb": {"cb"}, "param": {string(param)}}
	body, err := c.emGet(ctx, emSearchURL+"?"+q.Encode(), "https://so.eastmoney.com/")
	if err != nil {
		return nil, fmt.Errorf("东方财富资讯: %w", err)
	}
	s := strings.TrimSpace(string(body))
	if i := strings.IndexByte(s, '('); i >= 0 && strings.HasSuffix(s, ")") {
		s = s[i+1 : len(s)-1]
	}
	var resp struct {
		Result struct {
			List []struct {
				Date    string `json:"date"`
				Title   string `json:"title"`
				Content string `json:"content"`
				Media   string `json:"mediaName"`
				URL     string `json:"url"`
			} `json:"cmsArticleWebOld"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(s), &resp); err != nil {
		return nil, fmt.Errorf("东方财富资讯: %w", err)
	}
	out := make([]NewsItem, 0, len(resp.Result.List))
	for _, a := range resp.Result.List {
		u := strings.Replace(a.URL, "http://", "https://", 1)
		out = append(out, NewsItem{Title: stripTags(a.Title), URL: u, Time: shortTime(a.Date), Source: a.Media, Digest: truncateRunes(strings.Join(strings.Fields(stripTags(a.Content)), " "), 120)})
	}
	return out, nil
}

func stripTags(s string) string {
	var b strings.Builder
	in := false
	for _, r := range s {
		switch {
		case r == '<':
			in = true
		case r == '>':
			in = false
		case !in:
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// flow returns today's net inflow split, the intraday cumulative main inflow and the last 20 days.
// Priority: Tencent (single request with minute + daily + 4-tier split) -> Sina -> Eastmoney.
func (c *cnClient) flow(ctx context.Context, code string) (Flow, error) {
	if f, err := c.qqFlow(ctx, code); err == nil {
		return f, nil
	}
	if f, err := c.sinaFlow(ctx, code); err == nil {
		return f, nil
	}
	return c.emFlow(ctx, code)
}

func (c *cnClient) emFlow(ctx context.Context, code string) (Flow, error) {
	secid := emSecID(code)
	out := Flow{Ref: "cn:" + code, Source: "eastmoney"}
	type klines struct {
		Data *struct {
			Klines []string `json:"klines"`
		} `json:"data"`
	}
	day := url.Values{"lmt": {"20"}, "klt": {"101"}, "secid": {secid}, "fields1": {"f1,f2,f3,f7"}, "fields2": {"f51,f52,f53,f54,f55,f56"}, "ut": {emUT}}
	body, err := c.emGet(ctx, emFlowDayURL+"?"+day.Encode(), "")
	if err != nil {
		return out, fmt.Errorf("东方财富资金流: %w", err)
	}
	var d klines
	if err := json.Unmarshal(body, &d); err != nil || d.Data == nil {
		return out, errors.New("东方财富资金流: 没有该代码的数据")
	}
	for _, row := range d.Data.Klines {
		f := strings.Split(row, ",")
		if len(f) < 6 {
			continue
		}
		t, err := time.ParseInLocation("2006-01-02", f[0], shanghai)
		if err != nil {
			continue
		}
		n := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v }
		out.Daily = append(out.Daily, FlowPoint{T: t.UnixMilli(), Main: n(1)})
		out.Today = FlowSplit{Main: n(1), Small: n(2), Medium: n(3), Large: n(4), Huge: n(5)}
		out.Day = f[0]
	}

	min := url.Values{"lmt": {"0"}, "klt": {"1"}, "secid": {secid}, "fields1": {"f1,f2,f3,f7"}, "fields2": {"f51,f52,f53,f54,f55,f56"}, "ut": {emUT}}
	if body, err := c.emGet(ctx, emFlowURL+"?"+min.Encode(), ""); err == nil {
		var m klines
		if json.Unmarshal(body, &m) == nil && m.Data != nil {
			for _, row := range m.Data.Klines {
				f := strings.Split(row, ",")
				if len(f) < 6 {
					continue
				}
				t, err := time.ParseInLocation("2006-01-02 15:04", f[0], shanghai)
				if err != nil {
					continue
				}
				n := func(i int) float64 { v, _ := strconv.ParseFloat(f[i], 64); return v }
				out.Minute = append(out.Minute, FlowPoint{T: t.UnixMilli(), Main: n(1)})
				// The minute series is today's: its last row is the freshest split.
				out.Today = FlowSplit{Main: n(1), Small: n(2), Medium: n(3), Large: n(4), Huge: n(5)}
				out.Day = f[0][:10]
			}
		}
	}
	return out, nil
}

// boards lists the 行业 / 概念 boards a stock belongs to, with today's change (largest gain first).
// Priority: Tencent jiankuang + live pt/bkqt quotes -> Eastmoney slist fallback.
func (c *cnClient) boards(ctx context.Context, code string) ([]BoardItem, string, error) {
	items, err := c.qqStockBoards(ctx, code)
	if err == nil && len(items) > 0 {
		return items, "tencent", nil
	}
	items2, err2 := c.emBoards(ctx, code)
	if err2 == nil {
		return items2, "eastmoney", nil
	}
	if err == nil {
		return items, "tencent", nil
	}
	return nil, "", fmt.Errorf("%v；%v", err, err2)
}

func (c *cnClient) emBoards(ctx context.Context, code string) ([]BoardItem, error) {
	q := url.Values{
		"fltt": {"2"}, "invt": {"2"}, "fid": {"f3"}, "pi": {"0"}, "pz": {"60"}, "po": {"1"}, "np": {"1"},
		"spt": {"3"}, "secid": {emSecID(code)}, "ut": {emUT}, "fields": {"f12,f14,f3,f128,f136"},
	}
	body, err := c.emGet(ctx, emSlistURL+"?"+q.Encode(), "")
	if err != nil {
		return nil, fmt.Errorf("东方财富板块: %w", err)
	}
	return parseBoardList(body)
}

// topBoards lists the sectors of one type ("2" = 行业, "3" = 概念) sorted by change.
// Priority: Tencent -> Sina -> Eastmoney.
func (c *cnClient) topBoards(ctx context.Context, typ string, asc bool, n int) ([]BoardItem, string, error) {
	if items, err := c.qqTopBoards(ctx, typ, asc, n); err == nil && len(items) > 0 {
		return items, "tencent", nil
	}
	if items, err := c.sinaTopBoards(ctx, typ, asc, n); err == nil && len(items) > 0 {
		return items, "sina", nil
	}
	items, err := c.emTopBoards(ctx, typ, asc, n)
	if err != nil {
		return nil, "", err
	}
	return items, "eastmoney", nil
}

func (c *cnClient) emTopBoards(ctx context.Context, typ string, asc bool, n int) ([]BoardItem, error) {
	po := "1"
	if asc {
		po = "0"
	}
	q := url.Values{
		"fs": {"m:90+t:" + typ}, "fields": {"f12,f14,f3,f128,f136"}, "fid": {"f3"}, "po": {po},
		"pz": {strconv.Itoa(n)}, "pn": {"1"}, "np": {"1"}, "fltt": {"2"}, "invt": {"2"}, "ut": {emUT},
	}
	body, err := c.emGet(ctx, emClistURL+"?"+q.Encode(), "")
	if err != nil {
		return nil, fmt.Errorf("东方财富板块: %w", err)
	}
	return parseBoardList(body)
}

func parseBoardList(body []byte) ([]BoardItem, error) {
	var resp struct {
		Data *struct {
			Diff []struct {
				Code      string `json:"f12"`
				Name      string `json:"f14"`
				Pct       any    `json:"f3"`
				Leader    any    `json:"f128"`
				LeaderPct any    `json:"f136"`
			} `json:"diff"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("东方财富板块: %w", err)
	}
	out := []BoardItem{}
	if resp.Data == nil {
		return out, nil
	}
	for _, d := range resp.Data.Diff {
		leader, _ := d.Leader.(string)
		if leader == "-" {
			leader = ""
		}
		out = append(out, BoardItem{Code: d.Code, Name: d.Name, ChangePct: anyFloat(d.Pct), Leader: leader, LeaderPct: anyFloat(d.LeaderPct)})
	}
	return out, nil
}

// boardMembers routes a sector member lookup by code prefix:
// "pt..." -> Tencent, "sina:..." -> Sina, "BK..." -> Eastmoney.
func (c *cnClient) boardMembers(ctx context.Context, code string, n int) ([]Member, string, error) {
	switch {
	case strings.HasPrefix(code, "pt"):
		items, err := c.qqMembers(ctx, code, "priceRatio", false, n)
		return items, "tencent", err
	case strings.HasPrefix(code, "sina:"):
		items, err := c.sinaMembers(ctx, strings.TrimPrefix(code, "sina:"), "changepercent", false, n)
		return items, "sina", err
	default:
		items, err := c.emMembers(ctx, "b:"+code, false, n)
		return items, "eastmoney", err
	}
}

// rankMembers lists top A-share movers sorted by "pct" (change percent) or "amount" (turnover).
// Priority: Tencent -> Sina -> Eastmoney.
func (c *cnClient) rankMembers(ctx context.Context, sortBy string, asc bool, n int) ([]Member, string, error) {
	qqSort, sinaSort, emField := "priceRatio", "changepercent", "f3"
	if sortBy == "amount" {
		qqSort, sinaSort, emField = "turnover", "amount", "f6"
	}
	if items, err := c.qqMembers(ctx, "aStock", qqSort, asc, n); err == nil && len(items) > 0 {
		return items, "tencent", nil
	}
	if items, err := c.sinaMembers(ctx, "hs_a", sinaSort, asc, n); err == nil && len(items) > 0 {
		return items, "sina", nil
	}
	if sortBy == "amount" {
		items, err := c.emMembersBy(ctx, emAllA, emField, n)
		return items, "eastmoney", err
	}
	items, err := c.emMembers(ctx, emAllA, asc, n)
	return items, "eastmoney", err
}

// emMembers lists a sector's stocks by change (desc, or asc for the biggest losers) from Eastmoney.
func (c *cnClient) emMembers(ctx context.Context, fs string, asc bool, n int) ([]Member, error) {
	po := "1"
	if asc {
		po = "0"
	}
	q := url.Values{
		"fs": {fs}, "fields": {"f12,f13,f14,f2,f3"}, "fid": {"f3"}, "po": {po},
		"pz": {strconv.Itoa(n)}, "pn": {"1"}, "np": {"1"}, "fltt": {"2"}, "invt": {"2"}, "ut": {emUT},
	}
	body, err := c.emGet(ctx, emClistURL+"?"+q.Encode(), "")
	if err != nil {
		return nil, fmt.Errorf("东方财富成分股: %w", err)
	}
	var resp struct {
		Data *struct {
			Diff []struct {
				Code   string `json:"f12"`
				Market int    `json:"f13"`
				Name   string `json:"f14"`
				Price  any    `json:"f2"`
				Pct    any    `json:"f3"`
			} `json:"diff"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("东方财富成分股: %w", err)
	}
	out := []Member{}
	if resp.Data == nil {
		return out, nil
	}
	for _, d := range resp.Data.Diff {
		out = append(out, Member{Ref: emRef(d.Market, d.Code), Name: d.Name, Code: d.Code, Price: anyFloat(d.Price), ChangePct: anyFloat(d.Pct)})
	}
	return out, nil
}

// profile reads the company survey (F10) and key financials.
// Priority: Eastmoney F10/datacenter (cached 12h, protected by breaker) -> Tencent jiankuang fallback.
func (c *cnClient) profile(ctx context.Context, code string) (Profile, error) {
	p, err := c.emProfile(ctx, code)
	if err == nil {
		return p, nil
	}
	p2, err2 := c.qqProfile(ctx, code)
	if err2 == nil {
		return p2, nil
	}
	return p, fmt.Errorf("%v；%v", err, err2)
}

func (c *cnClient) emProfile(ctx context.Context, code string) (Profile, error) {
	out := Profile{Ref: "cn:" + code, Source: "eastmoney"}
	body, err := c.emGet(ctx, emSurveyURL+"?code="+strings.ToUpper(code), "https://emweb.securities.eastmoney.com/")
	if err != nil {
		return out, fmt.Errorf("东方财富 F10: %w", err)
	}
	var sv struct {
		Jbzl []map[string]any `json:"jbzl"`
		Fxxg []map[string]any `json:"fxxg"`
	}
	if err := json.Unmarshal(body, &sv); err != nil || len(sv.Jbzl) == 0 {
		return out, errors.New("东方财富 F10: 没有该代码的资料")
	}
	str := func(m map[string]any, k string) string {
		if s, ok := m[k].(string); ok {
			return strings.TrimSpace(s)
		}
		return ""
	}
	j := sv.Jbzl[0]
	out.FullName = str(j, "ORG_NAME")
	out.Industry = str(j, "EM2016")
	out.Market = str(j, "SECURITY_TYPE")
	out.Chairman = str(j, "CHAIRMAN")
	out.Province = str(j, "PROVINCE")
	out.Website = str(j, "ORG_WEB")
	out.Intro = truncateRunes(strings.Join(strings.Fields(str(j, "ORG_PROFILE")), " "), 400)
	out.Business = truncateRunes(str(j, "BUSINESS_SCOPE"), 200)
	out.Employees = int(anyFloat(j["EMP_NUM"]))
	if len(sv.Fxxg) > 0 {
		out.Founded = dateOnly(str(sv.Fxxg[0], "FOUND_DATE"))
		out.Listed = dateOnly(str(sv.Fxxg[0], "LISTING_DATE"))
	}

	suffix := ".SZ"
	switch code[:2] {
	case "sh":
		suffix = ".SH"
	case "bj":
		suffix = ".BJ"
	}
	q := url.Values{
		"reportName": {"RPT_F10_FINANCE_MAINFINADATA"},
		"columns":    {"REPORT_DATE_NAME,TOTALOPERATEREVE,TOTALOPERATEREVETZ,PARENTNETPROFIT,PARENTNETPROFITTZ,ROEJQ,XSMLL,EPSJB,BPS"},
		"filter":     {`(SECUCODE="` + code[2:] + suffix + `")`},
		"pageNumber": {"1"}, "pageSize": {"8"}, "sortColumns": {"REPORT_DATE"}, "sortTypes": {"-1"},
		"source": {"HSF10"}, "client": {"PC"},
	}
	if body, err := c.emGet(ctx, emDataURL+"?"+q.Encode(), "https://emweb.securities.eastmoney.com/"); err == nil {
		var fin struct {
			Result *struct {
				Data []map[string]any `json:"data"`
			} `json:"result"`
		}
		if json.Unmarshal(body, &fin) == nil && fin.Result != nil {
			for _, r := range fin.Result.Data {
				out.Fin = append(out.Fin, FinRow{
					Period: str(r, "REPORT_DATE_NAME"), Revenue: anyFloat(r["TOTALOPERATEREVE"]), RevenueYoY: anyFloat(r["TOTALOPERATEREVETZ"]),
					Profit: anyFloat(r["PARENTNETPROFIT"]), ProfitYoY: anyFloat(r["PARENTNETPROFITTZ"]), ROE: anyFloat(r["ROEJQ"]),
					GrossMargin: anyFloat(r["XSMLL"]), EPS: anyFloat(r["EPSJB"]), BPS: anyFloat(r["BPS"]),
				})
			}
		}
	}
	return out, nil
}

func dateOnly(s string) string {
	if len(s) >= 10 {
		return s[:10]
	}
	return s
}
