package market

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"

	rsscontract "dashbord/modules/rss/contract"
)

// News is the 资讯 of an instrument: web headlines plus matching articles of the 阅读 module.
type News struct {
	Ref    string     `json:"ref"`
	Items  []NewsItem `json:"items"`
	RSS    []NewsItem `json:"rss"`
	Source string     `json:"source,omitempty"`
	Error  string     `json:"error,omitempty"`
}

// Boards is the 板块 section: a stock's sectors, or for an index the day's best and worst 行业.
type Boards struct {
	Ref    string      `json:"ref"`
	Boards []BoardItem `json:"boards,omitempty"`
	Top    []BoardItem `json:"top,omitempty"`
	Bottom []BoardItem `json:"bottom,omitempty"`
	Source string      `json:"source,omitempty"`
}

var boardCodeRe = regexp.MustCompile(`^(BK\d{4}|pt[0-9A-Za-z_]+|sina:[a-z0-9_]+)$`)

// GET /market/detail/{section}?ref=&page= — one section of the detail drawer.
// Sections: book, trades, news, notices, flow, profile, boards, derivs, events; members?code=pt01801750.
func (m *Module) handleDetail(w http.ResponseWriter, r *http.Request) {
	section := chi.URLParam(r, "section")
	q := r.URL.Query()
	if section == "members" {
		code := strings.TrimSpace(q.Get("code"))
		if strings.HasPrefix(strings.ToUpper(code), "BK") {
			code = strings.ToUpper(code)
		}
		if !boardCodeRe.MatchString(code) {
			badRequest(w, errors.New("板块代码不正确"))
			return
		}
		v, err := m.cached(r.Context(), "members:"+code, time.Minute, func(ctx context.Context) (any, error) {
			items, _, err := m.cn.boardMembers(ctx, code, 30)
			return items, err
		})
		writeDetail(w, map[string]any{"code": code, "items": v}, err)
		return
	}
	ref, err := ParseRef(q.Get("ref"))
	if err != nil {
		badRequest(w, err)
		return
	}
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 || page > 20 {
		page = 1
	}
	v, err := m.detail(r.Context(), section, ref, page)
	writeDetail(w, v, err)
}

func writeDetail(w http.ResponseWriter, v any, err error) {
	var bad *badSection
	switch {
	case errors.As(err, &bad):
		badRequest(w, err)
	case err != nil && v == nil:
		httpx.WriteErr(w, http.StatusBadGateway, err)
	default:
		httpx.WriteJSON(w, http.StatusOK, v)
	}
}

// badSection is a section that does not exist for this instrument (指数没有公告, 现货没有合约数据).
type badSection struct{ msg string }

func (e *badSection) Error() string { return e.msg }

// cached memoises fetch for ttl; it keeps serving the last good value when a refresh fails.
func (m *Module) cached(ctx context.Context, key string, ttl time.Duration, fetch func(ctx context.Context) (any, error)) (any, error) {
	return m.cachedTag(ctx, key, "", ttl, fetch)
}

func (m *Module) cachedTag(ctx context.Context, key, tag string, ttl time.Duration, fetch func(ctx context.Context) (any, error)) (any, error) {
	v, _, _, err := m.cache.getTag(key, tag, ttl, func() (any, error) { return fetch(ctx) })
	if v != nil {
		return v, nil
	}
	return nil, err
}

func (m *Module) detail(ctx context.Context, section string, r Ref, page int) (any, error) {
	cn := r.Exchange == exCN
	stock := cn && r.Kind == kindStock
	status := ""
	live := true
	if cn {
		status = m.cnStatus(ctx)
		live = sessionLive(status)
	}
	cnTag := ""
	if cn {
		cnTag = sessionTag(time.Now(), exCN, status)
	}
	slow := func(liveTTL, idleTTL time.Duration) time.Duration {
		if live {
			return liveTTL
		}
		return idleTTL
	}
	key := section + ":" + r.Raw
	switch section {
	case "book":
		if r.isEquity() {
			if !stock {
				return nil, &badSection{"该标的没有盘口"}
			}
			return m.cached(ctx, key, slow(2*time.Second, time.Minute), func(ctx context.Context) (any, error) { return m.cn.book(ctx, r.Symbol) })
		}
		return m.cached(ctx, key, 2*time.Second, func(ctx context.Context) (any, error) {
			b, _, err := m.depth(ctx, r)
			return b, err
		})
	case "trades":
		if r.isEquity() {
			return nil, &badSection{"股票没有逐笔成交"}
		}
		return m.cached(ctx, key, 2*time.Second, func(ctx context.Context) (any, error) { return m.trades(ctx, r) })
	case "derivs":
		if r.Kind != kindPerp {
			return nil, &badSection{"只有永续合约有合约数据"}
		}
		return m.cached(ctx, key, 3*time.Minute, func(ctx context.Context) (any, error) { return m.derivs(ctx, r) })
	case "notices":
		if !stock {
			return nil, &badSection{"只有个股有公告"}
		}
		return m.cached(ctx, fmt.Sprintf("%s:%d", key, page), 10*time.Minute, func(ctx context.Context) (any, error) {
			items, src, err := m.cn.notices(ctx, r.Symbol, page)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ref": r.Raw, "items": items, "source": src}, nil
		})
	case "flow":
		if !stock {
			return nil, &badSection{"只有个股有资金流向"}
		}
		return m.cachedTag(ctx, key, cnTag, slow(time.Minute, 10*time.Minute), func(ctx context.Context) (any, error) { return m.cn.flow(ctx, r.Symbol) })
	case "profile":
		if !stock {
			return nil, &badSection{"只有个股有基本面资料"}
		}
		return m.cached(ctx, key, 12*time.Hour, func(ctx context.Context) (any, error) { return m.cn.profile(ctx, r.Symbol) })
	case "boards":
		if !cn {
			return nil, &badSection{"加密货币没有板块"}
		}
		return m.cachedTag(ctx, key, cnTag, slow(time.Minute, 10*time.Minute), func(ctx context.Context) (any, error) {
			if stock {
				b, src, err := m.cn.boards(ctx, r.Symbol)
				return Boards{Ref: r.Raw, Boards: b, Source: src}, err
			}
			top, src, err := m.cn.topBoards(ctx, "2", false, 10)
			if err != nil {
				return nil, err
			}
			bottom, _, err := m.cn.topBoards(ctx, "2", true, 10)
			if err != nil {
				return nil, err
			}
			return Boards{Ref: r.Raw, Top: top, Bottom: bottom, Source: src}, nil
		})
	case "news":
		return m.news(ctx, r, page)
	case "events":
		if !stock {
			return nil, &badSection{"只有个股有财报与分红日期"}
		}
		evs, err := m.corpEventsOf(ctx, r, "")
		if err != nil {
			return nil, err
		}
		return map[string]any{"ref": r.Raw, "items": evs}, nil
	}
	return nil, &badSection{"未知的详情类型：" + section}
}

type cachedNews struct {
	items  []NewsItem
	source string
}

// news combines web headlines (Tencent for equities with Eastmoney fallback; Eastmoney for crypto)
// with matching 阅读 articles.
func (m *Module) news(ctx context.Context, r Ref, page int) (any, error) {
	var keywords []string
	if r.isEquity() {
		qs, _ := m.quotes(ctx, []Ref{r})
		if name := qs[r.Raw].Name; name != "" {
			keywords = []string{name}
		}
		if r.Exchange == exUS && !strings.HasPrefix(r.Symbol, "us.") {
			keywords = append(keywords, strings.TrimPrefix(r.Raw, "us:"))
		}
	} else {
		keywords = coinKeywords(coinBase(r))
	}
	out := News{Ref: r.Raw, Items: []NewsItem{}, RSS: m.rssMatches(ctx, keywords, 20)}
	cacheKey := fmt.Sprintf("news:%s:%d", r.Raw, page)
	if !r.isEquity() && len(keywords) > 0 {
		cacheKey = fmt.Sprintf("news:%s:%d", keywords[0], page)
	}
	v, err := m.cached(ctx, cacheKey, 5*time.Minute, func(ctx context.Context) (any, error) {
		if r.isEquity() {
			if items, err := m.cn.qqNews(ctx, r.Symbol, page); err == nil {
				return cachedNews{items: items, source: "tencent"}, nil
			}
		}
		if len(keywords) == 0 {
			return nil, errors.New("找不到该标的的名称")
		}
		items, err := m.cn.searchNews(ctx, keywords[0], page)
		if err != nil {
			return nil, err
		}
		return cachedNews{items: items, source: "eastmoney"}, nil
	})
	if err != nil {
		out.Error = err.Error()
	} else if cn, ok := v.(cachedNews); ok {
		out.Items = cn.items
		out.Source = cn.source
	}
	return out, nil
}

// rssMatches returns the newest 阅读 articles whose title or summary mentions any keyword.
func (m *Module) rssMatches(ctx context.Context, keywords []string, limit int) []NewsItem {
	if !rsscontract.ListArticlesV1.Available(m.Broker) {
		return []NewsItem{}
	}
	seen := map[string]bool{}
	var arts []rsscontract.Article
	for _, kw := range keywords {
		if len([]rune(kw)) < 2 {
			continue
		}
		res, err := rsscontract.ListArticlesV1.Invoke(ctx, m.Broker, m.ID(), rsscontract.ListArticlesReq{Query: kw, Limit: limit})
		if err != nil {
			continue
		}
		for _, a := range res.Articles {
			if !seen[a.ID] {
				seen[a.ID] = true
				arts = append(arts, a)
			}
		}
	}
	sort.Slice(arts, func(i, j int) bool { return arts[i].SortAt.After(arts[j].SortAt) })
	out := []NewsItem{}
	for _, a := range arts {
		if len(out) >= limit {
			break
		}
		title := a.Title
		if a.TitleZh != "" {
			title = a.TitleZh
		}
		out = append(out, NewsItem{Title: title, URL: a.URL, Time: a.SortAt.In(shanghai).Format("2006-01-02 15:04"), Source: a.FeedTitle, Digest: truncateRunes(stripTags(a.Summary), 120)})
	}
	return out
}
