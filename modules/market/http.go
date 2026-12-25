package market

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/workbench/httpx"

	"github.com/go-chi/chi/v5"
)

func (m *Module) Mount(r chi.Router) {
	r.Route("/market", func(r chi.Router) {
		r.Use(func(next http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Cache-Control", "no-store")
				next.ServeHTTP(w, r)
			})
		})
		r.Get("/quotes", m.handleQuotes)
		r.Get("/sparks", m.handleSparks)
		r.Get("/status", m.handleStatus)
		r.Get("/search", m.handleSearch)
		r.Get("/intraday", m.handleIntraday)
		r.Get("/kline", m.handleKline)
		r.Get("/detail/{section}", m.handleDetail)
		m.mountExtras(r)
		r.Get("/watchlist", m.handleWatchlist)
		r.Post("/watchlist", m.handleStar)
		r.Delete("/watchlist", m.handleUnstar)
		r.Put("/watchlist/order", m.handleReorder)
		r.Put("/watchlist/group", m.handleSetWatchGroup)
		r.Put("/watchlist/groups/rename", m.handleRenameWatchGroup)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handleSaveSettings)
	})
}

func badRequest(w http.ResponseWriter, err error) { httpx.WriteErr(w, http.StatusBadRequest, err) }

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// GET /market/quotes?board=cn|crypto — the board's starred (or default) list.
// GET /market/quotes?refs=a,b — specific instruments.
func (m *Module) handleQuotes(w http.ResponseWriter, r *http.Request) {
	fresh := r.URL.Query().Get("fresh") == "1"
	if raw := r.URL.Query().Get("refs"); raw != "" {
		refs := parseRefs(splitList(raw))
		if len(refs) == 0 || len(refs) > MaxMarketWatch {
			badRequest(w, errors.New("标的代码不正确"))
			return
		}
		if fresh {
			m.cn.resetPrimaryBreakers()
			m.cache.dropPrefix("q:")
		}
		got, errs := m.quotes(r.Context(), refs)
		items := []Quote{}
		for _, ref := range refs {
			if q, ok := got[ref.Raw]; ok {
				items = append(items, q)
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "errors": errs, "stale": len(errs) > 0 && len(items) > 0, "fetched_at": time.Now()})
		return
	}
	board := r.URL.Query().Get("board")
	if !ValidMarketBoard(board) {
		badRequest(w, errors.New("board 只能是 cn、hk、us 或 crypto"))
		return
	}
	if fresh {
		if board == MarketBoardCrypto {
			m.cache.dropPrefix("q:bn:")
			m.cache.dropPrefix("q:okx:")
			m.cache.drop("bn:perp:tickers")
			m.cache.drop("bn:perp:premium")
			m.cache.dropPrefix("okx:tickers:")
		} else {
			m.cn.resetPrimaryBreakers()
			m.cache.dropPrefix("q:" + board + ":")
		}
	}
	resp, err := m.boardQuotes(r.Context(), board)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

// GET /market/sparks?refs=a,b
func (m *Module) handleSparks(w http.ResponseWriter, r *http.Request) {
	refs := parseRefs(splitList(r.URL.Query().Get("refs")))
	if len(refs) > MaxMarketWatch {
		refs = refs[:MaxMarketWatch]
	}
	if r.URL.Query().Get("fresh") == "1" {
		m.cn.resetPrimaryBreakers()
		for _, ref := range refs {
			m.cache.drop("spark:" + ref.Raw)
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"series": m.sparks(r.Context(), refs)})
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"cn":    m.cnStatus(r.Context()),
		"hk":    m.hkStatus(r.Context()),
		"us":    m.usStatus(r.Context()),
		"route": m.net.route(),
		"now":   time.Now(),
	})
}

// GET /market/search?board=cn|hk|us|crypto|all&q=
func (m *Module) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": []SearchItem{}})
		return
	}
	if len([]rune(q)) > 30 {
		badRequest(w, errors.New("关键字太长"))
		return
	}
	board := r.URL.Query().Get("board")
	switch board {
	case MarketBoardCN, MarketBoardHK, MarketBoardUS:
		items, err := m.cn.search(r.Context(), board, q)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
		if len(items) > 30 {
			items = items[:30]
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	case MarketBoardCrypto:
		items := m.searchCrypto(r.Context(), q, 40)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "route": m.net.route()})
	case "all":
		boards := []string{MarketBoardCN, MarketBoardHK, MarketBoardUS}
		results := make([][]SearchItem, len(boards)+1)
		var wg sync.WaitGroup
		for i, b := range boards {
			wg.Add(1)
			go func(idx int, board string) {
				defer wg.Done()
				if got, err := m.cn.search(r.Context(), board, q); err == nil {
					if len(got) > 10 {
						got = got[:10]
					}
					results[idx] = got
				}
			}(i, b)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[len(boards)] = m.searchCrypto(r.Context(), q, 10)
		}()
		wg.Wait()
		items := []SearchItem{}
		for _, part := range results {
			items = append(items, part...)
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	default:
		badRequest(w, errors.New("board 只能是 cn、hk、us、crypto 或 all"))
	}
}

func (m *Module) handleIntraday(w http.ResponseWriter, r *http.Request) {
	ref, err := ParseRef(r.URL.Query().Get("ref"))
	if err != nil {
		badRequest(w, err)
		return
	}
	days := 1
	if r.URL.Query().Get("days") == "5" {
		days = 5
	}
	if r.URL.Query().Get("fresh") == "1" {
		if ref.isEquity() {
			m.cn.resetPrimaryBreakers()
		}
		if days == 5 {
			m.cache.drop("intraday5:" + ref.Raw)
		} else {
			m.cache.drop("intraday:" + ref.Raw)
		}
	}
	d, err := m.intradayDays(r.Context(), ref, days)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, d)
}

// GET /market/kline?ref=&period=1m|5m|15m|30m|60m|1h|4h|1d|1w|1M&before=<unix ms>&adjust=qfq|hfq|none
func (m *Module) handleKline(w http.ResponseWriter, r *http.Request) {
	ref, err := ParseRef(r.URL.Query().Get("ref"))
	if err != nil {
		badRequest(w, err)
		return
	}
	period := r.URL.Query().Get("period")
	if period == "" {
		period = "1d"
	}
	if _, ok := binanceIntervals[period]; !ok {
		badRequest(w, errors.New("不支持的周期"))
		return
	}
	if ref.isEquity() {
		if _, ok := cnPeriods[period]; !ok {
			badRequest(w, errors.New("股票只支持 5分、15分、30分、60分、日 K、周 K、月 K"))
			return
		}
	}
	adjust := r.URL.Query().Get("adjust")
	var before int64
	if b := r.URL.Query().Get("before"); b != "" {
		if before, err = strconv.ParseInt(b, 10, 64); err != nil || before < 0 {
			badRequest(w, errors.New("before 不正确"))
			return
		}
	}
	if r.URL.Query().Get("fresh") == "1" {
		if ref.isEquity() {
			m.cn.resetPrimaryBreakers()
		}
		m.cache.dropPrefix("kline:" + ref.Raw + ":" + period + ":")
	}
	res, err := m.klineAdjusted(r.Context(), ref, period, adjust, before)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleWatchlist(w http.ResponseWriter, r *http.Request) {
	list, err := m.st.ListMarketWatch(r.URL.Query().Get("board"))
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (m *Module) handleStar(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref   string `json:"ref"`
		Name  string `json:"name"`
		Group string `json:"group"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		badRequest(w, errors.New("请求格式不正确"))
		return
	}
	ref, err := ParseRef(body.Ref)
	if err != nil {
		badRequest(w, err)
		return
	}
	name := strings.TrimSpace(body.Name)
	if name == "" {
		// Look the name up so the watchlist reads well even before the next quote.
		ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
		got, _ := m.quotes(ctx, []Ref{ref})
		cancel()
		if q, ok := got[ref.Raw]; ok && q.Name != "" {
			name = q.Name
		} else {
			name = ref.defaultName()
		}
	}
	item, err := m.st.AddMarketWatch(MarketWatch{Ref: ref.Raw, Board: ref.Board(), Name: name, Group: body.Group})
	if err != nil {
		badRequest(w, err)
		return
	}
	m.changed("收藏 " + name)
	httpx.WriteJSON(w, http.StatusOK, item)
}

func (m *Module) handleUnstar(w http.ResponseWriter, r *http.Request) {
	ref, err := ParseRef(r.URL.Query().Get("ref"))
	if err != nil {
		badRequest(w, err)
		return
	}
	if err := m.st.RemoveMarketWatch(ref.Raw); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("取消收藏")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleReorder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Board string   `json:"board"`
		Refs  []string `json:"refs"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		badRequest(w, errors.New("请求格式不正确"))
		return
	}
	if !ValidMarketBoard(body.Board) || len(body.Refs) > MaxMarketWatch {
		badRequest(w, errors.New("参数不正确"))
		return
	}
	if err := m.st.ReorderMarketWatch(body.Board, body.Refs); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("调整收藏顺序")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleSetWatchGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ref   string `json:"ref"`
		Group string `json:"group"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		badRequest(w, errors.New("请求格式不正确"))
		return
	}
	ref, err := ParseRef(body.Ref)
	if err != nil {
		badRequest(w, err)
		return
	}
	if err := m.st.SetMarketWatchGroup(ref.Raw, body.Group); err != nil {
		if errors.Is(err, ErrNotFound) {
			httpx.WriteErr(w, http.StatusNotFound, errors.New("标的未收藏"))
			return
		}
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.changed("更新收藏分组")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleRenameWatchGroup(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Board string `json:"board"`
		From  string `json:"from"`
		To    string `json:"to"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&body); err != nil {
		badRequest(w, errors.New("请求格式不正确"))
		return
	}
	if err := m.st.RenameMarketWatchGroup(body.Board, body.From, body.To); err != nil {
		badRequest(w, err)
		return
	}
	m.changed("调整收藏分组")
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	s, err := m.st.GetMarketSettings()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, s)
}

func (m *Module) handleSaveSettings(w http.ResponseWriter, r *http.Request) {
	// Decode over the saved settings so a partial body keeps the other fields.
	s, _ := m.st.GetMarketSettings()
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<10)).Decode(&s); err != nil {
		badRequest(w, errors.New("请求格式不正确"))
		return
	}
	if err := m.st.SaveMarketSettings(s); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	saved, _ := m.st.GetMarketSettings()
	m.changed("行情设置")
	httpx.WriteJSON(w, http.StatusOK, saved)
}
