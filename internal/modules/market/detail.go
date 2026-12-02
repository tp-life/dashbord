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

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// News is the 资讯 of an instrument: web headlines plus matching articles of the 阅读 module.
type News struct {
	Ref   string     `json:"ref"`
	Items []NewsItem `json:"items"`
	RSS   []NewsItem `json:"rss"`
	Error string     `json:"error,omitempty"`
}

// Boards is the 板块 section: a stock's sectors, or for an index the day's best and worst 行业.
type Boards struct {
	Ref    string      `json:"ref"`
	Boards []BoardItem `json:"boards,omitempty"`
	Top    []BoardItem `json:"top,omitempty"`
	Bottom []BoardItem `json:"bottom,omitempty"`
}

var boardCodeRe = regexp.MustCompile(`^BK\d{4}$`)

// GET /market/detail/{section}?ref=&page= — one section of the detail drawer.
// Sections: book, trades, news, notices, flow, profile, boards, derivs, events; members?code=BK1277.
func (m *Module) handleDetail(w http.ResponseWriter, r *http.Request) {
	section := chi.URLParam(r, "section")
	q := r.URL.Query()
	if section == "members" {
		code := strings.ToUpper(q.Get("code"))
		if !boardCodeRe.MatchString(code) {
			badRequest(w, errors.New("板块代码不正确"))
			return
		}
		v, err := m.cached(r.Context(), "members:"+code, time.Minute, func(ctx context.Context) (any, error) {
			return m.cn.members(ctx, "b:"+code, false, 30)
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
	v, _, _, err := m.cache.get(key, ttl, func() (any, error) { return fetch(ctx) })
	if v != nil {
		return v, nil
	}
	return nil, err
}

func (m *Module) detail(ctx context.Context, section string, r Ref, page int) (any, error) {
	cn := r.Exchange == exCN
	stock := cn && r.Kind == kindStock
	live := !cn || sessionLive(m.cnStatus(ctx))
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
			items, err := m.cn.notices(ctx, r.Symbol, page)
			if err != nil {
				return nil, err
			}
			return map[string]any{"ref": r.Raw, "items": items}, nil
		})
	case "flow":
		if !stock {
			return nil, &badSection{"只有个股有资金流向"}
		}
		return m.cached(ctx, key, slow(time.Minute, 10*time.Minute), func(ctx context.Context) (any, error) { return m.cn.flow(ctx, r.Symbol) })
	case "profile":
		if !stock {
			return nil, &badSection{"只有个股有基本面资料"}
		}
		return m.cached(ctx, key, 12*time.Hour, func(ctx context.Context) (any, error) { return m.cn.profile(ctx, r.Symbol) })
	case "boards":
		if !cn {
			return nil, &badSection{"加密货币没有板块"}
		}
		return m.cached(ctx, key, slow(time.Minute, 10*time.Minute), func(ctx context.Context) (any, error) {
			if stock {
				b, err := m.cn.boards(ctx, r.Symbol)
				return Boards{Ref: r.Raw, Boards: b}, err
			}
			top, err := m.cn.topBoards(ctx, "2", false, 10)
			if err != nil {
				return nil, err
			}
			bottom, err := m.cn.topBoards(ctx, "2", true, 10)
			if err != nil {
				return nil, err
			}
			return Boards{Ref: r.Raw, Top: top, Bottom: bottom}, nil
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

// news combines a web search for the instrument's name with matching 阅读 articles.
func (m *Module) news(ctx context.Context, r Ref, page int) (any, error) {
	var keywords []string
	if r.isEquity() {
		qs, _ := m.quotes(ctx, []Ref{r})
		name := qs[r.Raw].Name
		if name == "" {
			return nil, errors.New("找不到该标的的名称")
		}
		keywords = []string{name}
		if r.Exchange == exUS && !strings.HasPrefix(r.Symbol, "us.") {
			keywords = append(keywords, strings.TrimPrefix(r.Raw, "us:"))
		}
	} else {
		keywords = coinKeywords(coinBase(r))
	}
	out := News{Ref: r.Raw, Items: []NewsItem{}, RSS: m.rssMatches(keywords, 20)}
	if len(keywords) > 0 {
		v, err := m.cached(ctx, fmt.Sprintf("news:%s:%d", keywords[0], page), 5*time.Minute, func(ctx context.Context) (any, error) {
			return m.cn.searchNews(ctx, keywords[0], page)
		})
		if err != nil {
			out.Error = err.Error()
		} else {
			out.Items = v.([]NewsItem)
		}
	}
	return out, nil
}

// rssMatches returns the newest 阅读 articles whose title or summary mentions any keyword.
func (m *Module) rssMatches(keywords []string, limit int) []NewsItem {
	if m.st == nil {
		return []NewsItem{}
	}
	seen := map[string]bool{}
	var arts []store.RSSArticle
	for _, kw := range keywords {
		if len([]rune(kw)) < 2 {
			continue
		}
		list, err := m.st.ListRSSArticles(store.RSSFilter{Query: kw, Limit: limit})
		if err != nil {
			continue
		}
		for _, a := range list {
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
