package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Extended Tencent Finance endpoints (proxy.finance.qq.com & web.ifzq.gtimg.cn) used as the
// primary A-share data source for money flow, sector rankings, board members, market breadth,
// equity news and F10/dividend fallbacks.
var (
	qqFundFlowURL  = "https://proxy.finance.qq.com/cgi/cgi-bin/fundflow/hsfundtab"
	qqBoardRankURL = "https://proxy.finance.qq.com/cgi/cgi-bin/rank/pt/getRank"
	qqStockRankURL = "https://proxy.finance.qq.com/cgi/cgi-bin/rank/hs/getBoardRankList"
	qqNewsURL      = "https://proxy.finance.qq.com/ifzqgtimg/appstock/news/info/search"
	qqJiankuangURL = "https://web.ifzq.gtimg.cn/appstock/app/stockinfo/jiankuang"
)

// qqFlow fetches today's 4-tier money flow split, minute-by-minute cumulative main net inflow,
// and the last 20 trading days of main net inflow in a single Tencent request.
func (c *cnClient) qqFlow(ctx context.Context, code string) (Flow, error) {
	out := Flow{Ref: "cn:" + code, Source: "tencent"}
	body, err := c.get(ctx, qqFundFlowURL+"?code="+url.QueryEscape(code), false)
	if err != nil {
		return out, fmt.Errorf("腾讯资金流: %w", err)
	}
	return parseQQFlow(code, body)
}

func parseQQFlow(code string, body []byte) (Flow, error) {
	out := Flow{Ref: "cn:" + code, Source: "tencent"}
	var resp struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Data *struct {
			Today *struct {
				MainNetIn  string `json:"mainNetIn"`
				SuperFlow  string `json:"superFlow"`
				BigFlow    string `json:"bigFlow"`
				NormalFlow string `json:"normalFlow"`
				SmallFlow  string `json:"smallFlow"`
			} `json:"todayFundFlow"`
			Trend *struct {
				MinList []struct {
					Time          string `json:"time"`
					MainNetInflow string `json:"MainNetInflow"`
				} `json:"minList"`
			} `json:"todayFundTrend"`
			History *struct {
				List []struct {
					Date      string `json:"date"`
					MainNetIn string `json:"mainNetIn"`
				} `json:"oneDayKlineList"`
			} `json:"historyFundFlow"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return out, fmt.Errorf("腾讯资金流: %w", err)
	}
	if resp.Code != 0 || resp.Data == nil {
		return out, errors.New("腾讯资金流: 没有该代码的数据")
	}
	pf := func(s string) float64 {
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return v
	}
	if resp.Data.Today != nil {
		t := resp.Data.Today
		out.Today = FlowSplit{
			Main:   pf(t.MainNetIn),
			Huge:   pf(t.SuperFlow),
			Large:  pf(t.BigFlow),
			Medium: pf(t.NormalFlow),
			Small:  pf(t.SmallFlow),
		}
	}
	if resp.Data.Trend != nil {
		for _, p := range resp.Data.Trend.MinList {
			ts, err := time.ParseInLocation("200601021504", strings.TrimSpace(p.Time), shanghai)
			if err != nil {
				continue
			}
			out.Minute = append(out.Minute, FlowPoint{T: ts.UnixMilli(), Main: pf(p.MainNetInflow)})
			out.Day = ts.Format("2006-01-02")
		}
	}
	if resp.Data.History != nil {
		for _, d := range resp.Data.History.List {
			ts, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(d.Date), shanghai)
			if err != nil {
				continue
			}
			out.Daily = append(out.Daily, FlowPoint{T: ts.UnixMilli(), Main: pf(d.MainNetIn)})
			if out.Day == "" {
				out.Day = strings.TrimSpace(d.Date)
			}
		}
	}
	if len(out.Daily) == 0 && len(out.Minute) == 0 && out.Today == (FlowSplit{}) {
		return out, errors.New("腾讯资金流: 没有该代码的数据")
	}
	return out, nil
}

// qqTopBoards lists Tencent industry ("2" -> hy) or concept ("3" -> gn) sectors sorted by change.
func (c *cnClient) qqTopBoards(ctx context.Context, typ string, asc bool, n int) ([]BoardItem, error) {
	boardType := "hy"
	if typ == "3" {
		boardType = "gn"
	}
	direct := "down"
	if asc {
		direct = "up"
	}
	q := url.Values{
		"board_type": {boardType},
		"sort_type":  {"priceRatio"},
		"direct":     {direct},
		"offset":     {"0"},
		"count":      {strconv.Itoa(n)},
	}
	body, err := c.get(ctx, qqBoardRankURL+"?"+q.Encode(), false)
	if err != nil {
		return nil, fmt.Errorf("腾讯板块: %w", err)
	}
	return parseQQBoardRank(body)
}

func parseQQBoardRank(body []byte) ([]BoardItem, error) {
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			List []struct {
				Code string `json:"code"`
				Name string `json:"name"`
				Zdf  string `json:"zdf"`
				Lzg  *struct {
					Name string `json:"name"`
					Zdf  string `json:"zdf"`
				} `json:"lzg"`
			} `json:"rank_list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("腾讯板块: %w", err)
	}
	if resp.Code != 0 || resp.Data == nil {
		return nil, errors.New("腾讯板块: 没有数据")
	}
	out := make([]BoardItem, 0, len(resp.Data.List))
	for _, d := range resp.Data.List {
		pct, _ := strconv.ParseFloat(strings.TrimSpace(d.Zdf), 64)
		it := BoardItem{Code: d.Code, Name: cleanName(d.Name), ChangePct: pct}
		if d.Lzg != nil && d.Lzg.Name != "" {
			it.Leader = cleanName(d.Lzg.Name)
			it.LeaderPct, _ = strconv.ParseFloat(strings.TrimSpace(d.Lzg.Zdf), 64)
		}
		out = append(out, it)
	}
	return out, nil
}

type qqRankRow struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Zxj       string `json:"zxj"`
	Zdf       string `json:"zdf"`
	Turnover  string `json:"turnover"` // 万元
	Volume    string `json:"volume"`
	StockType string `json:"stock_type"`
}

func (c *cnClient) qqBoardRankPage(ctx context.Context, boardCode, sortType string, asc bool, offset, count int) ([]qqRankRow, int, error) {
	direct := "down"
	if asc {
		direct = "up"
	}
	q := url.Values{
		"_appver":    {"11.17.0"},
		"board_code": {boardCode},
		"sort_type":  {sortType},
		"direct":     {direct},
		"offset":     {strconv.Itoa(offset)},
		"count":      {strconv.Itoa(count)},
	}
	body, err := c.get(ctx, qqStockRankURL+"?"+q.Encode(), false)
	if err != nil {
		return nil, 0, fmt.Errorf("腾讯排行: %w", err)
	}
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			Total int         `json:"total"`
			List  []qqRankRow `json:"rank_list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, 0, fmt.Errorf("腾讯排行: %w", err)
	}
	if resp.Code != 0 || resp.Data == nil {
		return nil, 0, errors.New("腾讯排行: 没有数据")
	}
	return resp.Data.List, resp.Data.Total, nil
}

// qqMembers lists stocks of a Tencent board ("aStock" or "pt01801750") sorted by sortType
// ("priceRatio" or "turnover").
func (c *cnClient) qqMembers(ctx context.Context, boardCode, sortType string, asc bool, n int) ([]Member, error) {
	rows, _, err := c.qqBoardRankPage(ctx, boardCode, sortType, asc, 0, n)
	if err != nil {
		return nil, err
	}
	return qqRowsToMembers(rows), nil
}

func qqRowsToMembers(rows []qqRankRow) []Member {
	out := make([]Member, 0, len(rows))
	for _, r := range rows {
		sym := strings.ToLower(strings.TrimSpace(r.Code))
		if !cnCodeRe.MatchString(sym) {
			continue
		}
		price, _ := strconv.ParseFloat(strings.TrimSpace(r.Zxj), 64)
		pct, _ := strconv.ParseFloat(strings.TrimSpace(r.Zdf), 64)
		amtWan, _ := strconv.ParseFloat(strings.TrimSpace(r.Turnover), 64)
		out = append(out, Member{
			Ref:       "cn:" + sym,
			Name:      cleanName(r.Name),
			Code:      sym[2:],
			Price:     price,
			ChangePct: pct,
			Amount:    amtWan * 1e4,
		})
	}
	return out
}

// qqBreadth computes market-wide A-share breadth (-11..11 buckets, limit-up/down, up/flat/down)
// by scanning Tencent's aStock board in parallel pages of 200.
func (c *cnClient) qqBreadth(ctx context.Context) (*Breadth, error) {
	const pageSize = 200
	first, total, err := c.qqBoardRankPage(ctx, "aStock", "priceRatio", false, 0, pageSize)
	if err != nil {
		return nil, err
	}
	if total <= 0 {
		total = len(first)
	}
	pages := (total + pageSize - 1) / pageSize
	if pages > 40 {
		pages = 40
	}
	results := make([][]qqRankRow, pages)
	results[0] = first
	var (
		wg  sync.WaitGroup
		sem = make(chan struct{}, 6)
	)
	for p := 1; p < pages; p++ {
		wg.Add(1)
		go func(page int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			rows, _, err := c.qqBoardRankPage(ctx, "aStock", "priceRatio", false, page*pageSize, pageSize)
			if err == nil {
				results[page] = rows
			}
		}(p)
	}
	wg.Wait()

	all := make([]qqRankRow, 0, total)
	seen := make(map[string]bool, total)
	for _, chunk := range results {
		for _, r := range chunk {
			if r.Code == "" || seen[r.Code] {
				continue
			}
			seen[r.Code] = true
			all = append(all, r)
		}
	}
	if len(all) < total/2 {
		return nil, errors.New("腾讯涨跌分布: 数据不完整")
	}
	return aggregateBreadth(all), nil
}

// aggregateBreadth groups A-share rows into the -11..11 histogram used by the UI.
func aggregateBreadth(rows []qqRankRow) *Breadth {
	b := &Breadth{Buckets: map[int]int{}}
	for _, r := range rows {
		price, _ := strconv.ParseFloat(strings.TrimSpace(r.Zxj), 64)
		if price <= 0 {
			continue
		}
		pct, _ := strconv.ParseFloat(strings.TrimSpace(r.Zdf), 64)
		name := cleanName(r.Name)
		band := breadthBand(strings.ToLower(r.Code), r.StockType, name, pct)
		b.Buckets[band]++
		switch {
		case band > 0:
			b.Up++
		case band < 0:
			b.Down++
		default:
			b.Flat++
		}
		if band == 11 {
			b.LimitUp++
		}
		if band == -11 {
			b.LimitDown++
		}
	}
	return b
}

func breadthBand(code, stockType, name string, pct float64) int {
	if pct == 0 {
		return 0
	}
	// Newly listed IPO stocks (N.../C...) have no daily price limit during initial sessions.
	noLimit := strings.HasPrefix(name, "N") || strings.HasPrefix(name, "C")
	if !noLimit {
		lim := 9.85
		switch {
		case strings.HasPrefix(code, "bj") || strings.Contains(stockType, "BJ"):
			lim = 29.8
		case strings.HasPrefix(code, "sh688") || strings.HasPrefix(code, "sz30") ||
			strings.Contains(stockType, "KCB") || strings.Contains(stockType, "CYB"):
			lim = 19.85
		case strings.Contains(name, "ST"):
			lim = 4.9
		}
		if pct >= lim {
			return 11
		}
		if pct <= -lim {
			return -11
		}
	}
	if pct > 0 {
		k := int(math.Ceil(pct))
		if k > 10 {
			k = 10
		}
		return k
	}
	k := int(math.Floor(pct))
	if k < -10 {
		k = -10
	}
	return k
}

// qqBreadthQuick reads SH + SZ up/flat/down counts from Tencent's lightweight market stat record.
// Used as a last-resort fallback when full market scans and Eastmoney are both unavailable.
func (c *cnClient) qqBreadthQuick(ctx context.Context) (*Breadth, error) {
	body, err := c.get(ctx, tencentQuoteURL+"bkqtRank_A_sh,bkqtRank_A_sz", true)
	if err != nil {
		return nil, fmt.Errorf("腾讯涨跌统计: %w", err)
	}
	b := &Breadth{Buckets: map[int]int{}}
	parsed := 0
	for _, line := range strings.Split(string(body), ";") {
		eq := strings.IndexByte(line, '=')
		if eq < 0 {
			continue
		}
		f := strings.Split(strings.Trim(strings.TrimSpace(line[eq+1:]), `"`), "~")
		if len(f) < 6 {
			continue
		}
		up, _ := strconv.Atoi(strings.TrimSpace(f[2]))
		flat, _ := strconv.Atoi(strings.TrimSpace(f[3]))
		down, _ := strconv.Atoi(strings.TrimSpace(f[4]))
		if up+flat+down == 0 {
			continue
		}
		b.Up += up
		b.Flat += flat
		b.Down += down
		parsed++
	}
	if parsed == 0 {
		return nil, errors.New("腾讯涨跌统计: 没有数据")
	}
	return b, nil
}

type qqJiankuangResp struct {
	Code int `json:"code"`
	Data *struct {
		Zyzb *struct {
			Date   string            `json:"date"`
			Detail map[string]string `json:"detail"`
		} `json:"zyzb"`
		Gsjj *struct {
			Name  string `json:"gsmz"`
			Biz   string `json:"yw"`
			Area  string `json:"dy"`
			Date  string `json:"riqi"`
			Plate []struct {
				Name  string `json:"name"`
				ID    string `json:"id"`
				Level string `json:"level"`
			} `json:"plate"`
		} `json:"gsjj"`
		Ggjj []struct {
			Name  string `json:"gg"`
			Title string `json:"zw"`
		} `json:"ggjj"`
		Fhsp []struct {
			Date    string `json:"date"`
			Djr     string `json:"djr"`
			Cqr     string `json:"cqr"`
			Content string `json:"content"`
		} `json:"fhsp"`
		Hytrend []struct {
			Date  string `json:"date"`
			Rev   string `json:"f_yyzsr"`
			RevY  string `json:"t_yyzsr"`
			Prof  string `json:"f_jlr"`
			ProfY string `json:"t_jlr"`
			EPS   string `json:"f_mgsy"`
		} `json:"hytrend"`
	} `json:"data"`
}

func (c *cnClient) fetchQQJiankuang(ctx context.Context, code string) (*qqJiankuangResp, error) {
	body, err := c.get(ctx, qqJiankuangURL+"?code="+url.QueryEscape(code), false)
	if err != nil {
		return nil, fmt.Errorf("腾讯 F10: %w", err)
	}
	var resp qqJiankuangResp
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("腾讯 F10: %w", err)
	}
	if resp.Code != 0 || resp.Data == nil {
		return nil, errors.New("腾讯 F10: 没有该代码的资料")
	}
	return &resp, nil
}

// qqStockBoards fetches the industry sectors a stock belongs to via jiankuang and enriches each
// with live change percent and leader stock from qt.gtimg.cn.
func (c *cnClient) qqStockBoards(ctx context.Context, code string) ([]BoardItem, error) {
	jk, err := c.fetchQQJiankuang(ctx, code)
	if err != nil {
		return nil, err
	}
	if jk.Data.Gsjj == nil || len(jk.Data.Gsjj.Plate) == 0 {
		return []BoardItem{}, nil
	}
	var ids []string
	var query []string
	names := map[string]string{}
	for _, p := range jk.Data.Gsjj.Plate {
		id := strings.TrimSpace(p.ID)
		if id == "" {
			continue
		}
		ids = append(ids, id)
		names[id] = cleanName(p.Name)
		query = append(query, "pt"+id, "bkqt"+id)
	}
	if len(ids) == 0 {
		return []BoardItem{}, nil
	}
	pcts := map[string]float64{}
	leaderCodes := map[string]string{}
	if body, err := c.get(ctx, tencentQuoteURL+strings.Join(query, ","), true); err == nil {
		for _, line := range strings.Split(string(body), ";") {
			line = strings.TrimSpace(line)
			eq := strings.IndexByte(line, '=')
			if eq < 0 || !strings.HasPrefix(line, "v_") {
				continue
			}
			key := line[2:eq]
			f := strings.Split(strings.Trim(line[eq+1:], `"`), "~")
			switch {
			case strings.HasPrefix(key, "pt") && len(f) > 32:
				id := strings.TrimPrefix(key, "pt")
				pcts[id], _ = strconv.ParseFloat(strings.TrimSpace(f[32]), 64)
			case strings.HasPrefix(key, "bkqt") && len(f) > 11:
				id := strings.TrimPrefix(key, "bkqt")
				if _, ok := pcts[id]; !ok {
					pcts[id], _ = strconv.ParseFloat(strings.TrimSpace(f[8]), 64)
				}
				lc := strings.ToLower(strings.TrimSpace(f[11]))
				if cnCodeRe.MatchString(lc) {
					leaderCodes[id] = lc
				}
			}
		}
	}
	// Resolve leader stock names and change percents in one batch if available.
	var leaderSyms []string
	for _, lc := range leaderCodes {
		leaderSyms = append(leaderSyms, lc)
	}
	leaderQuotes := map[string]Quote{}
	if len(leaderSyms) > 0 {
		if qs, err := c.quotes(ctx, leaderSyms); err == nil {
			leaderQuotes = qs
		}
	}
	out := make([]BoardItem, 0, len(ids))
	for _, id := range ids {
		it := BoardItem{Code: "pt" + id, Name: names[id], ChangePct: pcts[id]}
		if lc, ok := leaderCodes[id]; ok {
			if q, ok := leaderQuotes[lc]; ok {
				it.Leader = q.Name
				it.LeaderPct = q.ChangePct
			}
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ChangePct > out[j].ChangePct })
	return out, nil
}

// qqNews lists Tencent Finance news for any equity symbol ("sh600519", "hk00700", "usAAPL").
func (c *cnClient) qqNews(ctx context.Context, symbol string, page int) ([]NewsItem, error) {
	q := url.Values{
		"symbol": {symbol},
		"type":   {"2"},
		"page":   {strconv.Itoa(page)},
		"n":      {"20"},
	}
	body, err := c.get(ctx, qqNewsURL+"?"+q.Encode(), false)
	if err != nil {
		return nil, fmt.Errorf("腾讯资讯: %w", err)
	}
	return parseQQNews(body)
}

func parseQQNews(body []byte) ([]NewsItem, error) {
	var resp struct {
		Code int `json:"code"`
		Data *struct {
			Items []struct {
				Title   string `json:"title"`
				URL     string `json:"url"`
				Time    string `json:"time"`
				Src     string `json:"src"`
				Summary string `json:"summary"`
			} `json:"data"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("腾讯资讯: %w", err)
	}
	if resp.Code != 0 || resp.Data == nil {
		return nil, errors.New("腾讯资讯: 没有数据")
	}
	out := make([]NewsItem, 0, len(resp.Data.Items))
	for _, a := range resp.Data.Items {
		title := stripTags(a.Title)
		if title == "" {
			continue
		}
		u := strings.Replace(strings.TrimSpace(a.URL), "http://", "https://", 1)
		out = append(out, NewsItem{
			Title:  title,
			URL:    u,
			Time:   shortTime(a.Time),
			Source: strings.TrimSpace(a.Src),
			Digest: truncateRunes(strings.Join(strings.Fields(stripTags(a.Summary)), " "), 120),
		})
	}
	return out, nil
}

// qqProfile builds a Profile fallback from Tencent's jiankuang F10 endpoint.
func (c *cnClient) qqProfile(ctx context.Context, code string) (Profile, error) {
	out := Profile{Ref: "cn:" + code, Source: "tencent"}
	jk, err := c.fetchQQJiankuang(ctx, code)
	if err != nil {
		return out, err
	}
	if g := jk.Data.Gsjj; g != nil {
		out.FullName = strings.TrimSpace(g.Name)
		out.Province = strings.TrimSpace(g.Area)
		out.Listed = dateOnly(strings.TrimSpace(g.Date))
		out.Business = truncateRunes(strings.TrimSpace(g.Biz), 200)
		out.Intro = truncateRunes(strings.TrimSpace(g.Biz), 400)
		if len(g.Plate) > 0 {
			out.Industry = cleanName(g.Plate[len(g.Plate)-1].Name)
		}
	}
	for _, exec := range jk.Data.Ggjj {
		if strings.Contains(exec.Title, "董事长") {
			out.Chairman = strings.TrimSpace(exec.Name)
			break
		}
	}
	pf := func(s string) float64 {
		s = strings.NewReplacer(",", "", "%", "", "元", "").Replace(strings.TrimSpace(s))
		v, _ := strconv.ParseFloat(s, 64)
		return v
	}
	// Latest reporting period from zyzb + annual trend from hytrend.
	if z := jk.Data.Zyzb; z != nil && len(z.Detail) > 0 {
		out.Fin = append(out.Fin, FinRow{
			Period:     strings.TrimSpace(z.Date),
			Revenue:    parseCNMoney(z.Detail["yyzsr"]),
			RevenueYoY: pf(z.Detail["zsrzzl"]),
			Profit:     parseCNMoney(z.Detail["jlr"]),
			ProfitYoY:  pf(z.Detail["jlrzzl"]),
			ROE:        pf(z.Detail["jzcsyl"]),
			EPS:        pf(z.Detail["mgsy"]),
			BPS:        pf(z.Detail["mgjzc"]),
		})
	}
	for _, h := range jk.Data.Hytrend {
		if h.Date == "" {
			continue
		}
		out.Fin = append(out.Fin, FinRow{
			Period:     strings.TrimSpace(h.Date) + "年报",
			Revenue:    pf(h.Rev),
			RevenueYoY: pf(h.RevY),
			Profit:     pf(h.Prof),
			ProfitYoY:  pf(h.ProfY),
			EPS:        pf(h.EPS),
		})
	}
	return out, nil
}

func parseCNMoney(s string) float64 {
	s = strings.NewReplacer(",", "", "元", "", " ", "").Replace(strings.TrimSpace(s))
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "亿"):
		mult = 1e8
		s = strings.TrimSuffix(s, "亿")
	case strings.HasSuffix(s, "万"):
		mult = 1e4
		s = strings.TrimSuffix(s, "万")
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v * mult
}

// qqCorpEvents extracts dividend record and ex-dividend dates from Tencent's jiankuang fhsp list.
func (c *cnClient) qqCorpEvents(ctx context.Context, code, name string) ([]CorpEvent, error) {
	jk, err := c.fetchQQJiankuang(ctx, code)
	if err != nil {
		return nil, err
	}
	ref := "cn:" + code
	var out []CorpEvent
	for i, f := range jk.Data.Fhsp {
		if i >= 6 {
			break
		}
		plan := strings.TrimSpace(f.Content)
		if d := dateOnly(strings.TrimSpace(f.Djr)); len(d) == 10 && d[4] == '-' {
			out = append(out, CorpEvent{Ref: ref, Name: name, Kind: "record", Date: d, Title: name + " 股权登记日", Detail: plan})
		}
		if d := dateOnly(strings.TrimSpace(f.Cqr)); len(d) == 10 && d[4] == '-' {
			out = append(out, CorpEvent{Ref: ref, Name: name, Kind: "exdiv", Date: d, Title: name + " 除权除息", Detail: plan})
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}
