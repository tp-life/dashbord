package market

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// CNINFO (巨潮资讯网, the CSRC-designated official disclosure platform) used as the primary
// source for A-share company announcements with direct official PDF links.
var (
	cninfoStockListURL = "https://www.cninfo.com.cn/new/data/szse_stock.json"
	cninfoAnnURL       = "https://www.cninfo.com.cn/new/hisAnnouncement/query"
)

type cninfoOrgCache struct {
	mu      sync.Mutex
	orgIDs  map[string]string // "600519" -> "gssh0600519"
	fetched time.Time
}

func (c *cnClient) cninfoOrgID(ctx context.Context, code6 string) (string, error) {
	c.cninfo.mu.Lock()
	if len(c.cninfo.orgIDs) > 0 && elapsedSince(c.cninfo.fetched, time.Now()) < 24*time.Hour {
		id := c.cninfo.orgIDs[code6]
		c.cninfo.mu.Unlock()
		if id == "" {
			return "", errors.New("巨潮资讯: 未找到股票 orgId")
		}
		return id, nil
	}
	c.cninfo.mu.Unlock()

	host := hostOf(cninfoStockListURL)
	if !c.breaker.allow(host) {
		return "", errCircuitOpen
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cninfoStockListURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://www.cninfo.com.cn/")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			c.breaker.recordFail(host)
		}
		return "", fmt.Errorf("巨潮资讯: %w", err)
	}
	body, err := readLimited(resp, 4<<20)
	if err != nil {
		c.breaker.recordFail(host)
		return "", fmt.Errorf("巨潮资讯: %w", err)
	}
	var parsed struct {
		StockList []struct {
			Code  string `json:"code"`
			OrgID string `json:"orgId"`
		} `json:"stockList"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.StockList) == 0 {
		c.breaker.recordFail(host)
		return "", errors.New("巨潮资讯: 股票列表解析失败")
	}
	c.breaker.recordOK(host)
	m := make(map[string]string, len(parsed.StockList))
	for _, s := range parsed.StockList {
		if s.Code != "" && s.OrgID != "" {
			m[s.Code] = s.OrgID
		}
	}
	c.cninfo.mu.Lock()
	c.cninfo.orgIDs = m
	c.cninfo.fetched = time.Now()
	c.cninfo.mu.Unlock()

	id := m[code6]
	if id == "" {
		return "", errors.New("巨潮资讯: 未找到股票 orgId")
	}
	return id, nil
}

// cninfoNotices lists the latest official A-share announcements from CNINFO.
func (c *cnClient) cninfoNotices(ctx context.Context, code string, page int) ([]NewsItem, error) {
	code6 := code[2:]
	orgID, err := c.cninfoOrgID(ctx, code6)
	if err != nil {
		return nil, err
	}
	host := hostOf(cninfoAnnURL)
	if !c.breaker.allow(host) {
		return nil, errCircuitOpen
	}
	col := "szse"
	switch code[:2] {
	case "sh":
		col = "sse"
	case "bj":
		col = "bse"
	}
	form := url.Values{
		"pageNum":   {strconv.Itoa(page)},
		"pageSize":  {"20"},
		"column":    {col},
		"tabName":   {"fulltext"},
		"plate":     {""},
		"stock":     {code6 + "," + orgID},
		"searchkey": {""},
		"category":  {""},
		"trade":     {""},
		"seDate":    {""},
		"sortName":  {""},
		"sortType":  {""},
		"isHLtitle": {"false"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cninfoAnnURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0.0.0 Safari/537.36")
	req.Header.Set("Referer", "https://www.cninfo.com.cn/new/commonUrl/pageOfSearch?url=disclosure/list/search")
	req.Header.Set("Origin", "https://www.cninfo.com.cn")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=UTF-8")
	req.Header.Set("X-Requested-With", "XMLHttpRequest")
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() == nil {
			c.breaker.recordFail(host)
		}
		return nil, fmt.Errorf("巨潮公告: %w", err)
	}
	body, err := readLimited(resp, 4<<20)
	if err != nil {
		c.breaker.recordFail(host)
		return nil, fmt.Errorf("巨潮公告: %w", err)
	}
	c.breaker.recordOK(host)
	return parseCNInfoNotices(body)
}

func parseCNInfoNotices(body []byte) ([]NewsItem, error) {
	var resp struct {
		Announcements []struct {
			Title      string `json:"announcementTitle"`
			Time       int64  `json:"announcementTime"`
			AdjunctURL string `json:"adjunctUrl"`
			Type       string `json:"adjunctType"`
		} `json:"announcements"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("巨潮公告: %w", err)
	}
	out := make([]NewsItem, 0, len(resp.Announcements))
	for _, a := range resp.Announcements {
		title := stripTags(a.Title)
		if title == "" {
			continue
		}
		var ts string
		if a.Time > 0 {
			ts = time.UnixMilli(a.Time).In(shanghai).Format("2006-01-02 15:04")
		}
		u := ""
		if p := strings.TrimLeft(strings.TrimSpace(a.AdjunctURL), "/"); p != "" {
			u = "https://static.cninfo.com.cn/" + p
		}
		it := NewsItem{Title: title, URL: u, Time: ts, Source: "巨潮资讯"}
		if t := strings.TrimSpace(a.Type); t != "" {
			it.Tags = []string{t}
		}
		out = append(out, it)
	}
	return out, nil
}
