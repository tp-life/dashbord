package hot

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/workspace"

	"github.com/mmcdole/gofeed"
)

// RawItem is one entry returned by a Source in ranked order.
type RawItem struct {
	Title string
	URL   string
	Desc  string
	Heat  float64
	Extra map[string]any
	Rank  int // position on the list; 0 = position in the returned slice
}

// SourceMeta describes a built-in or dynamic hot radar source.
type SourceMeta struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Group           string `json:"group"`    // tech_intl | tech_cn | general | dailyhot
	Category        string `json:"category"` // tech | general
	Intl            bool   `json:"intl"`     // use proxyd when available
	DefaultInterval int    `json:"default_interval_s"`
	DefaultEnabled  bool   `json:"default_enabled"`
	Builtin         bool   `json:"builtin"`       // can be turned off but not deleted
	Chronological   bool   `json:"chronological"` // newest first rather than ranked, so positions show no trend
}

// BuiltinSources lists the default hot radar source catalog in display order.
func BuiltinSources() []SourceMeta { return builtinSources }

var builtinSources = func() []SourceMeta {
	list := []SourceMeta{
		{ID: "hackernews", Name: "Hacker News", Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 600, DefaultEnabled: true},
		{ID: "lobsters", Name: "Lobsters", Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 900, DefaultEnabled: true},
		{ID: "github", Name: "GitHub Trending", Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 3600, DefaultEnabled: true},
		{ID: "reddit:programming", Name: "Reddit r/programming", Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 3600, DefaultEnabled: true},
		{ID: "reddit:ExperiencedDevs", Name: "Reddit r/ExperiencedDevs", Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 3600, DefaultEnabled: true},
		{ID: "reddit:systemdesign", Name: "Reddit r/systemdesign", Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 3600, DefaultEnabled: true},
		{ID: "v2ex", Name: "V2EX 热门", Group: "tech_cn", Category: "tech", Intl: false, DefaultInterval: 900, DefaultEnabled: true},
		{ID: "juejin", Name: "掘金热榜", Group: "tech_cn", Category: "tech", Intl: false, DefaultInterval: 900, DefaultEnabled: true},
		{ID: "sspai", Name: "少数派", Group: "tech_cn", Category: "tech", Intl: false, DefaultInterval: 1800, DefaultEnabled: true, Chronological: true},
		{ID: "zhihu", Name: "知乎热榜", Group: "general", Category: "general", Intl: false, DefaultInterval: 600, DefaultEnabled: true},
		{ID: "weibo", Name: "微博热搜", Group: "general", Category: "general", Intl: false, DefaultInterval: 600, DefaultEnabled: true},
		{ID: "bilibili", Name: "B站热门", Group: "general", Category: "general", Intl: false, DefaultInterval: 900, DefaultEnabled: true},
		{ID: "36kr", Name: "36氪", Group: "general", Category: "general", Intl: false, DefaultInterval: 900, DefaultEnabled: true},
		{ID: "douyin", Name: "抖音热点", Group: "general", Category: "general", Intl: false, DefaultInterval: 900, DefaultEnabled: false},
	}
	for i := range list {
		list[i].Builtin = true
	}
	return list
}()

// MetaFor returns SourceMeta for built-in, reddit:<sub>, or dailyhot:<route> sources.
func MetaFor(id string) SourceMeta {
	for _, s := range BuiltinSources() {
		if s.ID == id {
			return s
		}
	}
	if strings.HasPrefix(id, "reddit:") {
		sub := strings.TrimPrefix(id, "reddit:")
		return SourceMeta{ID: id, Name: "Reddit r/" + sub, Group: "tech_intl", Category: "tech", Intl: true, DefaultInterval: 3600, DefaultEnabled: true}
	}
	if strings.HasPrefix(id, "dailyhot:") {
		route := strings.TrimPrefix(id, "dailyhot:")
		return SourceMeta{ID: id, Name: "DailyHot · " + route, Group: "dailyhot", Category: "general", Intl: false, DefaultInterval: 900, DefaultEnabled: true}
	}
	return SourceMeta{ID: id, Name: id, Group: "general", Category: "general", DefaultInterval: 900, DefaultEnabled: true}
}

const hotUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36 Dashbord/1.0"

// redditUA identifies the program, as Reddit asks of automated clients.
const redditUA = "linux:dashbord:v1.0 (personal feed reader)"

// statusError is a non-2xx answer. RetryAfter is set when the site says how long to wait.
type statusError struct {
	Code       int
	RetryAfter time.Duration
}

func (e *statusError) Error() string {
	switch e.Code {
	case http.StatusUnauthorized, http.StatusForbidden:
		return fmt.Sprintf("平台拒绝访问（HTTP %d）", e.Code)
	case http.StatusNotFound:
		return "接口不存在或已关闭（HTTP 404）"
	case http.StatusTooManyRequests:
		return "请求过于频繁，被平台限流（HTTP 429）"
	}
	return fmt.Sprintf("HTTP %d", e.Code)
}

func retryAfter(h http.Header) time.Duration {
	for _, k := range []string{"Retry-After", "X-Ratelimit-Reset"} {
		if v, err := strconv.ParseFloat(h.Get(k), 64); err == nil && v > 0 {
			return min(time.Duration(v*float64(time.Second)), 6*time.Hour)
		}
	}
	return 0
}

func httpGetBytes(ctx context.Context, client *http.Client, target string, headers map[string]string) ([]byte, error) {
	return httpDo(ctx, client, http.MethodGet, target, nil, headers)
}

func httpPostJSON(ctx context.Context, client *http.Client, target string, body []byte) ([]byte, error) {
	return httpDo(ctx, client, http.MethodPost, target, bytes.NewReader(body), map[string]string{"Content-Type": "application/json"})
}

func httpDo(ctx context.Context, client *http.Client, method, target string, body io.Reader, headers map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, target, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", hotUA)
	req.Header.Set("Accept", "application/json, text/html, application/xml;q=0.9, */*;q=0.8")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, &statusError{Code: resp.StatusCode, RetryAfter: retryAfter(resp.Header)}
	}
	return io.ReadAll(io.LimitReader(resp.Body, 4<<20))
}

// ---------------------------------------------------------------- Source parsers (pure & testable)

func fetchHackerNews(ctx context.Context, c *http.Client) ([]RawItem, error) {
	raw, err := httpGetBytes(ctx, c, "https://hacker-news.firebaseio.com/v0/topstories.json", nil)
	if err != nil {
		return nil, err
	}
	var ids []int64
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil, err
	}
	if len(ids) > 30 {
		ids = ids[:30]
	}
	type res struct {
		idx  int
		item RawItem
		ok   bool
	}
	results := make([]res, len(ids))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id int64) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			b, err := httpGetBytes(ctx, c, fmt.Sprintf("https://hacker-news.firebaseio.com/v0/item/%d.json", id), nil)
			if err != nil {
				return
			}
			var it struct {
				ID          int64  `json:"id"`
				Title       string `json:"title"`
				URL         string `json:"url"`
				Score       int    `json:"score"`
				Descendants int    `json:"descendants"`
				By          string `json:"by"`
			}
			if json.Unmarshal(b, &it) != nil || it.Title == "" {
				return
			}
			link := it.URL
			if link == "" {
				link = fmt.Sprintf("https://news.ycombinator.com/item?id=%d", it.ID)
			}
			results[i] = res{
				idx: i,
				ok:  true,
				item: RawItem{
					Rank:  i + 1,
					Title: it.Title,
					URL:   link,
					Heat:  float64(it.Score),
					Extra: map[string]any{
						"hn_id":    strconv.FormatInt(it.ID, 10),
						"comments": it.Descendants,
						"author":   it.By,
						"hn_url":   fmt.Sprintf("https://news.ycombinator.com/item?id=%d", it.ID),
					},
				},
			}
		}(i, id)
	}
	wg.Wait()
	out := make([]RawItem, 0, len(ids))
	for _, r := range results {
		if r.ok {
			out = append(out, r.item)
		}
	}
	return out, nil
}

// FetchHNComments fetches up to 60 comments (depth <= 2) for a Hacker News item ID.
func FetchHNComments(ctx context.Context, c *http.Client, itemID string) ([]string, error) {
	b, err := httpGetBytes(ctx, c, fmt.Sprintf("https://hacker-news.firebaseio.com/v0/item/%s.json", url.PathEscape(itemID)), nil)
	if err != nil {
		return nil, err
	}
	var root struct {
		Title string  `json:"title"`
		Kids  []int64 `json:"kids"`
	}
	if err := json.Unmarshal(b, &root); err != nil {
		return nil, err
	}
	var out []string
	var mu sync.Mutex
	maxTotal := 60

	fetchOne := func(id int64) (string, []int64) {
		cb, err := httpGetBytes(ctx, c, fmt.Sprintf("https://hacker-news.firebaseio.com/v0/item/%d.json", id), nil)
		if err != nil {
			return "", nil
		}
		var cm struct {
			By      string  `json:"by"`
			Text    string  `json:"text"`
			Deleted bool    `json:"deleted"`
			Dead    bool    `json:"dead"`
			Kids    []int64 `json:"kids"`
		}
		if json.Unmarshal(cb, &cm) != nil || cm.Deleted || cm.Dead || strings.TrimSpace(cm.Text) == "" {
			return "", nil
		}
		clean := stripSimpleHTML(cm.Text)
		if len([]rune(clean)) > 600 {
			clean = string([]rune(clean)[:600]) + "…"
		}
		return fmt.Sprintf("[%s]: %s", cm.By, clean), cm.Kids
	}

	topKids := root.Kids
	if len(topKids) > 25 {
		topKids = topKids[:25]
	}
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for _, kid := range topKids {
		wg.Add(1)
		go func(kid int64) {
			defer wg.Done()
			sem <- struct{}{}
			text, subKids := fetchOne(kid)
			<-sem
			if text == "" {
				return
			}
			mu.Lock()
			if len(out) < maxTotal {
				out = append(out, text)
			}
			mu.Unlock()
			for i, sk := range subKids {
				if i >= 2 {
					break
				}
				mu.Lock()
				full := len(out) >= maxTotal
				mu.Unlock()
				if full {
					break
				}
				sem <- struct{}{}
				subText, _ := fetchOne(sk)
				<-sem
				if subText != "" {
					mu.Lock()
					if len(out) < maxTotal {
						out = append(out, "  ↳ "+subText)
					}
					mu.Unlock()
				}
			}
		}(kid)
	}
	wg.Wait()
	return out, nil
}

func stripSimpleHTML(s string) string {
	s = strings.NewReplacer("<p>", "\n", "</p>", "", "&quot;", `"`, "&#x27;", "'", "&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(s)
	var out strings.Builder
	inTag := false
	for _, r := range s {
		if r == '<' {
			inTag = true
			continue
		}
		if r == '>' {
			inTag = false
			continue
		}
		if !inTag {
			out.WriteRune(r)
		}
	}
	return strings.TrimSpace(out.String())
}

func parseLobstersJSON(data []byte) ([]RawItem, error) {
	var list []struct {
		Title        string   `json:"title"`
		URL          string   `json:"url"`
		CommentsURL  string   `json:"comments_url"`
		Score        int      `json:"score"`
		CommentCount int      `json:"comment_count"`
		Tags         []string `json:"tags"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(list))
	for _, it := range list {
		link := it.URL
		if link == "" {
			link = it.CommentsURL
		}
		out = append(out, RawItem{
			Title: it.Title,
			URL:   link,
			Desc:  strings.Join(it.Tags, " · "),
			Heat:  float64(it.Score),
			Extra: map[string]any{"comments": it.CommentCount, "comments_url": it.CommentsURL},
		})
	}
	return out, nil
}

func parseV2EXJSON(data []byte) ([]RawItem, error) {
	var list []struct {
		ID      int    `json:"id"`
		Title   string `json:"title"`
		URL     string `json:"url"`
		Content string `json:"content"`
		Replies int    `json:"replies"`
		Node    struct {
			Title string `json:"title"`
		} `json:"node"`
	}
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(list))
	for _, it := range list {
		desc := strings.TrimSpace(it.Content)
		if len([]rune(desc)) > 160 {
			desc = string([]rune(desc)[:160]) + "…"
		}
		out = append(out, RawItem{
			Title: it.Title,
			URL:   it.URL,
			Desc:  desc,
			Heat:  float64(it.Replies),
			Extra: map[string]any{"node": it.Node.Title, "replies": it.Replies},
		})
	}
	return out, nil
}

var redditLinkRe = regexp.MustCompile(`<a href="([^"]+)">\[link\]</a>`)

// parseRedditRSS reads a subreddit feed. Entries link to the discussion; the submitted link is inside
// the entry body and lets the topic merge with the same page on other platforms.
func parseRedditRSS(data []byte) ([]RawItem, error) {
	feed, err := gofeed.NewParser().Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(feed.Items))
	for _, it := range feed.Items {
		title := strings.TrimSpace(it.Title)
		if title == "" {
			continue
		}
		link := it.Link
		if m := redditLinkRe.FindStringSubmatch(it.Content); m != nil {
			link = html.UnescapeString(m[1])
		}
		out = append(out, RawItem{Title: title, URL: link, Extra: map[string]any{"permalink": it.Link}})
	}
	return out, nil
}

func parseRSSItems(data []byte) ([]RawItem, error) {
	fp := gofeed.NewParser()
	feed, err := fp.Parse(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(feed.Items))
	for _, it := range feed.Items {
		if strings.TrimSpace(it.Title) == "" {
			continue
		}
		out = append(out, RawItem{
			Title: strings.TrimSpace(it.Title),
			URL:   strings.TrimSpace(it.Link),
			Desc:  stripSimpleHTML(it.Description),
		})
		if len(out) >= 30 {
			break
		}
	}
	return out, nil
}

func parseJuejinJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data []struct {
			Content struct {
				ContentID string `json:"content_id"`
				Title     string `json:"title"`
				Brief     string `json:"brief"`
			} `json:"content"`
			ContentCounter struct {
				HotRank float64 `json:"hot_rank"`
				View    int     `json:"view"`
			} `json:"content_counter"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data))
	for _, it := range root.Data {
		if it.Content.Title == "" {
			continue
		}
		out = append(out, RawItem{
			Title: it.Content.Title,
			URL:   "https://juejin.cn/post/" + it.Content.ContentID,
			Desc:  it.Content.Brief,
			Heat:  it.ContentCounter.HotRank,
		})
	}
	return out, nil
}

func parseZhihuJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data []struct {
			Target struct {
				ID      int64  `json:"id"`
				Title   string `json:"title"`
				Excerpt string `json:"excerpt"`
			} `json:"target"`
			DetailText string `json:"detail_text"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data))
	for _, it := range root.Data {
		if it.Target.Title == "" {
			continue
		}
		out = append(out, RawItem{
			Title: it.Target.Title,
			URL:   fmt.Sprintf("https://www.zhihu.com/question/%d", it.Target.ID),
			Desc:  it.Target.Excerpt,
			Heat:  parseChineseHeat(it.DetailText),
		})
	}
	return out, nil
}

func parseWeiboJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data struct {
			Realtime []struct {
				Word  string  `json:"word"`
				Note  string  `json:"note"`
				Num   float64 `json:"num"`
				IsAd  int     `json:"is_ad"`
				Label string  `json:"label_name"`
			} `json:"realtime"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data.Realtime))
	for _, it := range root.Data.Realtime {
		if it.IsAd != 0 || it.Word == "" {
			continue
		}
		title := it.Note
		if title == "" {
			title = it.Word
		}
		out = append(out, RawItem{
			Title: title,
			URL:   "https://s.weibo.com/weibo?q=" + url.QueryEscape("#"+it.Word+"#"),
			Heat:  it.Num,
			Extra: map[string]any{"label": it.Label},
		})
		if len(out) >= 35 {
			break
		}
	}
	return out, nil
}

func parseBilibiliJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data struct {
			List []struct {
				BVID  string `json:"bvid"`
				Title string `json:"title"`
				Desc  string `json:"desc"`
				Pic   string `json:"pic"`
				Stat  struct {
					View float64 `json:"view"`
				} `json:"stat"`
				Owner struct {
					Name string `json:"name"`
				} `json:"owner"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data.List))
	for _, it := range root.Data.List {
		if it.Title == "" {
			continue
		}
		out = append(out, RawItem{
			Title: it.Title,
			URL:   "https://www.bilibili.com/video/" + it.BVID,
			Desc:  it.Desc,
			Heat:  it.Stat.View,
			Extra: map[string]any{"author": it.Owner.Name, "cover": it.Pic, "bvid": it.BVID},
		})
	}
	return out, nil
}

func parse36KrJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data struct {
			HotRankList []struct {
				ItemID           int64 `json:"itemId"`
				TemplateMaterial struct {
					WidgetTitle string `json:"widgetTitle"`
					Summary     string `json:"summary"`
					StatRead    int    `json:"statRead"`
				} `json:"templateMaterial"`
			} `json:"hotRankList"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data.HotRankList))
	for _, it := range root.Data.HotRankList {
		if it.TemplateMaterial.WidgetTitle == "" {
			continue
		}
		out = append(out, RawItem{
			Title: it.TemplateMaterial.WidgetTitle,
			URL:   fmt.Sprintf("https://36kr.com/p/%d", it.ItemID),
			Desc:  it.TemplateMaterial.Summary,
			Heat:  float64(it.TemplateMaterial.StatRead),
		})
	}
	return out, nil
}

func parseDouyinJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data struct {
			WordList []struct {
				Word     string  `json:"word"`
				HotValue float64 `json:"hot_value"`
			} `json:"word_list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data.WordList))
	for _, it := range root.Data.WordList {
		if it.Word == "" {
			continue
		}
		out = append(out, RawItem{
			Title: it.Word,
			URL:   "https://www.douyin.com/search/" + url.PathEscape(it.Word),
			Heat:  it.HotValue,
		})
	}
	return out, nil
}

func parseDailyHotJSON(data []byte) ([]RawItem, error) {
	var root struct {
		Data []struct {
			Title string `json:"title"`
			URL   string `json:"url"`
			Desc  string `json:"desc"`
			Hot   any    `json:"hot"`
		} `json:"data"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		return nil, err
	}
	out := make([]RawItem, 0, len(root.Data))
	for _, it := range root.Data {
		if it.Title == "" {
			continue
		}
		var heat float64
		switch v := it.Hot.(type) {
		case float64:
			heat = v
		case string:
			heat = parseChineseHeat(v)
		}
		out = append(out, RawItem{Title: it.Title, URL: it.URL, Desc: it.Desc, Heat: heat})
	}
	return out, nil
}

func parseChineseHeat(s string) float64 {
	s = strings.TrimSpace(s)
	var numStr strings.Builder
	hasDot := false
	for _, r := range s {
		if r >= '0' && r <= '9' {
			numStr.WriteRune(r)
		} else if r == '.' && !hasDot {
			numStr.WriteRune(r)
			hasDot = true
		} else if numStr.Len() > 0 {
			break
		}
	}
	v, _ := strconv.ParseFloat(numStr.String(), 64)
	if strings.Contains(s, "亿") {
		v *= 1e8
	} else if strings.Contains(s, "万") {
		v *= 1e4
	}
	return v
}

// fetchSource dispatches fetching for any supported source ID.
func (m *Module) fetchSource(ctx context.Context, id string, dailyHotBase string) ([]RawItem, error) {
	meta := MetaFor(id)
	c := m.httpClientFor(ctx, meta.Intl)

	switch {
	case id == "hackernews":
		return fetchHackerNews(ctx, c)
	case id == "lobsters":
		b, err := httpGetBytes(ctx, c, "https://lobste.rs/hottest.json", nil)
		if err != nil {
			return nil, err
		}
		return parseLobstersJSON(b)
	case id == "github":
		b, err := httpGetBytes(ctx, c, "https://github.com/trending?since=daily", map[string]string{"Accept": "text/html"})
		if err != nil {
			return nil, err
		}
		repos, err := workspace.ParseTrendingHTML(bytes.NewReader(b))
		if err != nil {
			return nil, err
		}
		out := make([]RawItem, 0, len(repos))
		for _, r := range repos {
			out = append(out, RawItem{
				Title: fmt.Sprintf("%s — %s", r.FullName, r.Description),
				URL:   r.URL,
				Desc:  r.Description,
				Heat:  float64(r.PeriodStars),
				Extra: map[string]any{"stars": r.Stars, "period_stars": r.PeriodStars, "language": r.Language},
			})
		}
		return out, nil
	case strings.HasPrefix(id, "reddit:"):
		sub := strings.TrimPrefix(id, "reddit:")
		// The JSON API needs a login, the public feed does not.
		b, err := httpGetBytes(ctx, c, fmt.Sprintf("https://www.reddit.com/r/%s/.rss", url.PathEscape(sub)), map[string]string{"User-Agent": redditUA})
		if err != nil {
			return nil, err
		}
		return parseRedditRSS(b)
	case id == "v2ex":
		b, err := httpGetBytes(ctx, c, "https://www.v2ex.com/api/topics/hot.json", nil)
		if err != nil {
			return nil, err
		}
		return parseV2EXJSON(b)
	case id == "juejin":
		b, err := httpGetBytes(ctx, c, "https://api.juejin.cn/content_api/v1/content/article_rank?category_id=1&type=hot", nil)
		if err != nil {
			return nil, err
		}
		return parseJuejinJSON(b)
	case id == "sspai":
		b, err := httpGetBytes(ctx, c, "https://sspai.com/feed", nil)
		if err != nil {
			return nil, err
		}
		return parseRSSItems(b)
	case id == "zhihu":
		b, err := httpGetBytes(ctx, c, "https://api.zhihu.com/topstory/hot-lists/total?limit=30", nil)
		if err != nil {
			return nil, err
		}
		return parseZhihuJSON(b)
	case id == "weibo":
		b, err := httpGetBytes(ctx, c, "https://weibo.com/ajax/side/hotSearch", map[string]string{"Referer": "https://weibo.com/"})
		if err != nil {
			return nil, err
		}
		return parseWeiboJSON(b)
	case id == "bilibili":
		b, err := httpGetBytes(ctx, c, "https://api.bilibili.com/x/web-interface/popular?ps=30&pn=1", map[string]string{"Referer": "https://www.bilibili.com/"})
		if err != nil {
			return nil, err
		}
		return parseBilibiliJSON(b)
	case id == "36kr":
		b, err := httpPostJSON(ctx, c, "https://gateway.36kr.com/api/mis/nav/home/nav/rank/hot", []byte(`{"partner_id":"wap","param":{"siteId":1,"platformId":2}}`))
		if err != nil {
			return nil, err
		}
		return parse36KrJSON(b)
	case id == "douyin":
		b, err := httpGetBytes(ctx, c, "https://www.iesdouyin.com/web/api/v2/hotsearch/billboard/word/", nil)
		if err != nil {
			return nil, err
		}
		return parseDouyinJSON(b)
	case strings.HasPrefix(id, "dailyhot:"):
		if strings.TrimSpace(dailyHotBase) == "" {
			return nil, errors.New("未配置 DailyHotApi 地址")
		}
		route := strings.TrimPrefix(id, "dailyhot:")
		b, err := httpGetBytes(ctx, c, strings.TrimRight(dailyHotBase, "/")+"/"+strings.TrimLeft(route, "/"), nil)
		if err != nil {
			return nil, err
		}
		return parseDailyHotJSON(b)
	default:
		return nil, fmt.Errorf("未知数据源: %s", id)
	}
}
