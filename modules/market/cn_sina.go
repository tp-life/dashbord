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
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Sina Finance public endpoints used as the secondary fallback for A-share K-lines, money flow,
// sector lists and stock rankings whenever Tencent is unavailable.
var (
	sinaNodeDataURL  = "https://vip.stock.finance.sina.com.cn/quotes_service/api/json_v2.php/Market_Center.getHQNodeData"
	sinaIndustries   = "https://vip.stock.finance.sina.com.cn/q/view/newSinaHy.php"
	sinaConcepts     = "https://money.finance.sina.com.cn/q/view/newFLJK.php?param=class"
	sinaMoneyFlowURL = "https://vip.stock.finance.sina.com.cn/quotes_service/api/json_v2.php/MoneyFlow.ssl_qsfx_lscjfb"
	sinaKlineURL     = "https://money.finance.sina.com.cn/quotes_service/api/json_v2.php/CN_MarketData.getKLineData"
)

func (c *cnClient) sinaGet(ctx context.Context, u string, gbk bool) ([]byte, error) {
	host := hostOf(u)
	if !c.breaker.allow(host) {
		return nil, errCircuitOpen
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://finance.sina.com.cn/")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			c.breaker.recordFail(host)
		}
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode >= 500 || resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusTooManyRequests {
			c.breaker.recordFail(host)
		}
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	var r io.Reader = io.LimitReader(resp.Body, 4<<20)
	if gbk {
		r = simplifiedchinese.GBK.NewDecoder().Reader(r)
	}
	body, err := io.ReadAll(r)
	if err != nil {
		if ctx.Err() == nil {
			c.breaker.recordFail(host)
		}
		return nil, err
	}
	c.breaker.recordOK(host)
	return body, nil
}

// sinaKline fetches minute or daily bars from Sina (aggregating daily into weekly/monthly when needed).
func (c *cnClient) sinaKline(ctx context.Context, code, period string, before int64, limit int) ([]Candle, error) {
	if before > 0 {
		// Sina's getKLineData only returns the latest N bars without an end-date cursor.
		return nil, errors.New("新浪 K 线不支持翻页")
	}
	scale := "240"
	fetchN := limit
	switch period {
	case "5m":
		scale = "5"
	case "15m":
		scale = "15"
	case "30m":
		scale = "30"
	case "60m":
		scale = "60"
	case "1w":
		fetchN = min(limit*5, 1000)
	case "1M":
		fetchN = min(limit*22, 1000)
	}
	q := url.Values{
		"symbol":  {code},
		"scale":   {scale},
		"ma":      {"no"},
		"datalen": {strconv.Itoa(fetchN)},
	}
	body, err := c.sinaGet(ctx, sinaKlineURL+"?"+q.Encode(), false)
	if err != nil {
		return nil, fmt.Errorf("新浪 K 线: %w", err)
	}
	bars, err := parseSinaKline(body, isEquityMinutePeriod(period))
	if err != nil {
		return nil, err
	}
	if period == "1w" || period == "1M" {
		bars = aggregateCandles(bars, period)
	}
	if len(bars) > limit {
		bars = bars[len(bars)-limit:]
	}
	return bars, nil
}

func parseSinaKline(body []byte, isMin bool) ([]Candle, error) {
	var rows []struct {
		Day    string `json:"day"`
		Open   string `json:"open"`
		High   string `json:"high"`
		Low    string `json:"low"`
		Close  string `json:"close"`
		Volume string `json:"volume"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("新浪 K 线: %w", err)
	}
	if len(rows) == 0 {
		return nil, errors.New("新浪 K 线: 没有数据")
	}
	pf := func(s string) float64 { v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64); return v }
	out := make([]Candle, 0, len(rows))
	for _, r := range rows {
		var (
			t   time.Time
			err error
		)
		if isMin {
			t, err = parseMinuteBarTime(r.Day, shanghai)
		} else {
			t, err = time.ParseInLocation("2006-01-02", dateOnly(r.Day), shanghai)
		}
		if err != nil {
			continue
		}
		// Sina volume is in 股; convert to 手 to match Tencent/Eastmoney A-share candles.
		out = append(out, Candle{
			T:      t.UnixMilli(),
			Open:   pf(r.Open),
			Close:  pf(r.Close),
			High:   pf(r.High),
			Low:    pf(r.Low),
			Volume: pf(r.Volume) / 100,
		})
	}
	return out, nil
}

func aggregateCandles(daily []Candle, period string) []Candle {
	if len(daily) == 0 {
		return nil
	}
	keyOf := func(ts int64) string {
		t := time.UnixMilli(ts).In(shanghai)
		if period == "1w" {
			y, w := t.ISOWeek()
			return fmt.Sprintf("%d-W%02d", y, w)
		}
		return t.Format("2006-01")
	}
	var out []Candle
	var curKey string
	for _, c := range daily {
		k := keyOf(c.T)
		if k != curKey {
			out = append(out, c)
			curKey = k
			continue
		}
		last := &out[len(out)-1]
		last.Close = c.Close
		if c.High > last.High {
			last.High = c.High
		}
		if c.Low < last.Low {
			last.Low = c.Low
		}
		last.Volume += c.Volume
		last.Amount += c.Amount
	}
	return out
}

// sinaFlow fetches the last 20 trading days of 4-tier money flow from Sina.
func (c *cnClient) sinaFlow(ctx context.Context, code string) (Flow, error) {
	out := Flow{Ref: "cn:" + code, Source: "sina"}
	q := url.Values{
		"page": {"1"}, "num": {"20"}, "sort": {"opendate"}, "asc": {"0"}, "daima": {code},
	}
	body, err := c.sinaGet(ctx, sinaMoneyFlowURL+"?"+q.Encode(), false)
	if err != nil {
		return out, fmt.Errorf("新浪资金流: %w", err)
	}
	return parseSinaFlow(code, body)
}

func parseSinaFlow(code string, body []byte) (Flow, error) {
	out := Flow{Ref: "cn:" + code, Source: "sina"}
	var rows []struct {
		Date  string `json:"opendate"`
		R0Net string `json:"r0_net"` // 超大单净流入
		R1Net string `json:"r1_net"` // 大单净流入
		R2Net string `json:"r2_net"` // 中单净流入
		R3Net string `json:"r3_net"` // 小单净流入
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return out, fmt.Errorf("新浪资金流: %w", err)
	}
	if len(rows) == 0 {
		return out, errors.New("新浪资金流: 没有该代码的数据")
	}
	pf := func(s string) float64 { v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64); return v }
	// Sina returns newest first; reverse so Daily is oldest first.
	for i := len(rows) - 1; i >= 0; i-- {
		r := rows[i]
		ts, err := time.ParseInLocation("2006-01-02", strings.TrimSpace(r.Date), shanghai)
		if err != nil {
			continue
		}
		huge, large, med, small := pf(r.R0Net), pf(r.R1Net), pf(r.R2Net), pf(r.R3Net)
		main := huge + large
		out.Daily = append(out.Daily, FlowPoint{T: ts.UnixMilli(), Main: main})
		out.Today = FlowSplit{Main: main, Huge: huge, Large: large, Medium: med, Small: small}
		out.Day = strings.TrimSpace(r.Date)
	}
	return out, nil
}

// sinaTopBoards fetches Sina's industry ("2") or concept ("3") boards sorted by change percent.
func (c *cnClient) sinaTopBoards(ctx context.Context, typ string, asc bool, n int) ([]BoardItem, error) {
	u := sinaIndustries
	if typ == "3" {
		u = sinaConcepts
	}
	body, err := c.sinaGet(ctx, u, true)
	if err != nil {
		return nil, fmt.Errorf("新浪板块: %w", err)
	}
	items, err := parseSinaBoards(body)
	if err != nil {
		return nil, err
	}
	sort.Slice(items, func(i, j int) bool {
		if asc {
			return items[i].ChangePct < items[j].ChangePct
		}
		return items[i].ChangePct > items[j].ChangePct
	})
	if len(items) > n {
		items = items[:n]
	}
	return items, nil
}

func parseSinaBoards(body []byte) ([]BoardItem, error) {
	s := string(body)
	i, j := strings.IndexByte(s, '{'), strings.LastIndexByte(s, '}')
	if i < 0 || j <= i {
		return nil, errors.New("新浪板块: 格式不正确")
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(s[i:j+1]), &m); err != nil {
		return nil, fmt.Errorf("新浪板块: %w", err)
	}
	out := make([]BoardItem, 0, len(m))
	for _, val := range m {
		f := strings.Split(val, ",")
		if len(f) < 13 {
			continue
		}
		pct, _ := strconv.ParseFloat(strings.TrimSpace(f[5]), 64)
		lpct, _ := strconv.ParseFloat(strings.TrimSpace(f[9]), 64)
		out = append(out, BoardItem{
			Code:      "sina:" + strings.TrimSpace(f[0]),
			Name:      cleanName(f[1]),
			ChangePct: pct,
			Leader:    cleanName(f[12]),
			LeaderPct: lpct,
		})
	}
	return out, nil
}

// sinaMembers lists stocks of a Sina node ("hs_a" or "new_blhy" / "gn_hwqc") sorted by sortField
// ("changepercent" or "amount").
func (c *cnClient) sinaMembers(ctx context.Context, node, sortField string, asc bool, n int) ([]Member, error) {
	ascStr := "0"
	if asc {
		ascStr = "1"
	}
	q := url.Values{
		"page": {"1"}, "num": {strconv.Itoa(n)}, "sort": {sortField}, "asc": {ascStr}, "node": {node},
	}
	body, err := c.sinaGet(ctx, sinaNodeDataURL+"?"+q.Encode(), false)
	if err != nil {
		return nil, fmt.Errorf("新浪成分股: %w", err)
	}
	return parseSinaMembers(body)
}

func parseSinaMembers(body []byte) ([]Member, error) {
	var rows []struct {
		Symbol string  `json:"symbol"`
		Code   string  `json:"code"`
		Name   string  `json:"name"`
		Trade  any     `json:"trade"`
		Pct    float64 `json:"changepercent"`
		Amount float64 `json:"amount"`
	}
	if err := json.Unmarshal(body, &rows); err != nil {
		return nil, fmt.Errorf("新浪成分股: %w", err)
	}
	out := make([]Member, 0, len(rows))
	for _, r := range rows {
		sym := strings.ToLower(strings.TrimSpace(r.Symbol))
		if !cnCodeRe.MatchString(sym) {
			continue
		}
		out = append(out, Member{
			Ref:       "cn:" + sym,
			Name:      cleanName(r.Name),
			Code:      sym[2:],
			Price:     anyFloat(r.Trade),
			ChangePct: r.Pct,
			Amount:    r.Amount,
		})
	}
	return out, nil
}
