package market

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func (m *Module) Mount(r chi.Router) {
	r.Route("/market", func(r chi.Router) {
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
	if raw := r.URL.Query().Get("refs"); raw != "" {
		refs := parseRefs(splitList(raw))
		if len(refs) == 0 || len(refs) > store.MaxMarketWatch {
			badRequest(w, errors.New("标的代码不正确"))
			return
		}
		got, errs := m.quotes(r.Context(), refs)
		items := []Quote{}
		for _, ref := range refs {
			if q, ok := got[ref.Raw]; ok {
				items = append(items, q)
			}
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "errors": errs, "fetched_at": time.Now()})
		return
	}
	board := r.URL.Query().Get("board")
	if board != store.MarketBoardCN && board != store.MarketBoardCrypto {
		badRequest(w, errors.New("board 只能是 cn 或 crypto"))
		return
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
	if len(refs) > store.MaxMarketWatch {
		refs = refs[:store.MaxMarketWatch]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"series": m.sparks(r.Context(), refs)})
}

func (m *Module) handleStatus(w http.ResponseWriter, r *http.Request) {
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"cn": m.cnStatus(r.Context()), "route": m.net.route(), "now": time.Now()})
}

// GET /market/search?board=cn|crypto&q=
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
	switch r.URL.Query().Get("board") {
	case store.MarketBoardCN:
		items, err := m.cn.search(r.Context(), q)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadGateway, err)
			return
		}
		if len(items) > 30 {
			items = items[:30]
		}
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items})
	case store.MarketBoardCrypto:
		items := m.searchCrypto(r.Context(), q, 40)
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"items": items, "route": m.net.route()})
	default:
		badRequest(w, errors.New("board 只能是 cn 或 crypto"))
	}
}

func (m *Module) handleIntraday(w http.ResponseWriter, r *http.Request) {
	ref, err := ParseRef(r.URL.Query().Get("ref"))
	if err != nil {
		badRequest(w, err)
		return
	}
	d, err := m.intraday(r.Context(), ref)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, d)
}

// GET /market/kline?ref=&period=1m|5m|15m|1h|4h|1d|1w|1M&before=<unix ms>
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
	if ref.Exchange == exCN {
		if _, ok := cnPeriods[period]; !ok {
			badRequest(w, errors.New("A 股只支持日 K、周 K、月 K"))
			return
		}
	}
	var before int64
	if b := r.URL.Query().Get("before"); b != "" {
		if before, err = strconv.ParseInt(b, 10, 64); err != nil || before < 0 {
			badRequest(w, errors.New("before 不正确"))
			return
		}
	}
	res, err := m.kline(r.Context(), ref, period, before)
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
		Ref  string `json:"ref"`
		Name string `json:"name"`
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
	item, err := m.st.AddMarketWatch(store.MarketWatch{Ref: ref.Raw, Board: ref.Board(), Name: name})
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
	if body.Board != store.MarketBoardCN && body.Board != store.MarketBoardCrypto || len(body.Refs) > store.MaxMarketWatch {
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
