package hot

import (
	"errors"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

const maxHistory = 200

// historyEntry is one topic of a past day, or one search hit.
type historyEntry struct {
	ID        string   `json:"id"` // cluster ID, opens the details
	Title     string   `json:"title"`
	URL       string   `json:"url"`
	Category  string   `json:"category"`
	Platforms []string `json:"platforms"`
	BestRank  int      `json:"best_rank,omitempty"`
	FirstTS   int64    `json:"first_ts"`
	LastTS    int64    `json:"last_ts"`
	Matched   []string `json:"matched_keywords,omitempty"`
	Seen      bool     `json:"seen,omitempty"`
	score     float64
}

// historyEntries folds items into topics. stats holds the numbers of the day; without it (search) the
// whole time an item was listed counts.
func historyEntries(items []store.HotItem, stats map[string]store.HotDayStat, watch, block []string, seen map[string]bool) []*historyEntry {
	sourceN := map[string]int{}
	for _, it := range items {
		sourceN[it.Source] = max(sourceN[it.Source], stats[it.ID].BestRank)
	}
	byID := map[string]*historyEntry{}
	best := map[string]float64{}
	out := []*historyEntry{}
	for _, it := range items {
		if len(store.HotMatches(it.Title, block)) > 0 {
			continue
		}
		id := it.ClusterID
		if id == "" {
			id = it.ID
		}
		st, daily := stats[it.ID]
		if !daily {
			st = store.HotDayStat{FirstTS: it.FirstSeen, LastTS: it.LastSeen}
		}
		e := byID[id]
		if e == nil {
			e = &historyEntry{ID: id, Category: "general", FirstTS: st.FirstTS}
			byID[id] = e
			out = append(out, e)
		}
		s := 0.01
		if st.BestRank > 0 {
			s = 1 - float64(st.BestRank-1)/float64(max(1, sourceN[it.Source]))
			if e.BestRank == 0 || st.BestRank < e.BestRank {
				e.BestRank = st.BestRank
			}
		}
		if s > best[id] {
			best[id] = s
			e.Title, e.URL = it.Title, it.URL
		}
		e.FirstTS, e.LastTS = min(e.FirstTS, st.FirstTS), max(e.LastTS, st.LastTS)
		e.Seen = e.Seen || seen[it.ID]
		if MetaFor(it.Source).Category == "tech" {
			e.Category = "tech"
		}
		if !slices.Contains(e.Platforms, it.Source) {
			e.Platforms = append(e.Platforms, it.Source)
		}
		for _, w := range store.HotMatches(it.Title, watch) {
			if !slices.Contains(e.Matched, w) {
				e.Matched = append(e.Matched, w)
			}
		}
	}
	for id, e := range byID {
		// A topic that stayed up all day outranks one that peaked for a moment.
		e.score = best[id]*(1+0.5*float64(len(e.Platforms)-1)) + 0.5*float64(e.LastTS-e.FirstTS)/86400
	}
	return out
}

func (m *Module) historyRules() (watch, block []string, seen map[string]bool, err error) {
	kws, err := m.st.ListHotKeywords()
	if err != nil {
		return nil, nil, nil, err
	}
	watch, block = store.HotWords(kws)
	seen, err = m.st.ListHotSeen()
	return watch, block, seen, err
}

func (m *Module) handleSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请输入搜索词"))
		return
	}
	watch, block, seen, err := m.historyRules()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	items, err := m.st.SearchHotItems(q, maxHistory+1)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	more := len(items) > maxHistory
	if more {
		items = items[:maxHistory]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": historyEntries(items, nil, watch, block, seen), "more": more})
}

// handleHistory lists the topics of one local day, best first.
func (m *Module) handleHistory(w http.ResponseWriter, r *http.Request) {
	day, err := time.ParseInLocation("2006-01-02", r.URL.Query().Get("date"), time.Local)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("日期格式错误"))
		return
	}
	cat := r.URL.Query().Get("category")
	watch, block, seen, err := m.historyRules()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	items, stats, err := m.st.ListHotItemsBetween(day.Unix(), day.AddDate(0, 0, 1).Unix())
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	out := []*historyEntry{}
	for _, e := range historyEntries(items, stats, watch, block, seen) {
		if cat != "tech" && cat != "general" || e.Category == cat {
			out = append(out, e)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].score != out[j].score {
			return out[i].score > out[j].score
		}
		return out[i].ID < out[j].ID
	})
	total := len(out)
	if total > maxHistory {
		out = out[:maxHistory]
	}
	oldest := ""
	if ts := m.st.OldestHotSample(); ts > 0 {
		oldest = time.Unix(ts, 0).Format("2006-01-02")
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"entries": out, "total": total, "oldest": oldest})
}
