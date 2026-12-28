package weekly

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
)

// MonthBounds returns [from, to) local-time bounds for "YYYY-MM" (defaults to current month).
func MonthBounds(key string, loc *time.Location) (label string, from, to time.Time) {
	now := time.Now().In(loc)
	y, m := now.Year(), now.Month()
	if parts := strings.Split(strings.TrimSpace(key), "-"); len(parts) == 2 {
		if py, err1 := strconv.Atoi(parts[0]); err1 == nil && py >= 2000 && py <= 2100 {
			if pm, err2 := strconv.Atoi(parts[1]); err2 == nil && pm >= 1 && pm <= 12 {
				y, m = py, time.Month(pm)
			}
		}
	}
	from = time.Date(y, m, 1, 0, 0, 0, 0, loc)
	to = from.AddDate(0, 1, 0)
	return fmt.Sprintf("%04d-%02d", y, int(m)), from, to
}

// QuarterBounds returns [from, to) local-time bounds for "YYYY-Qn" (defaults to current quarter).
func QuarterBounds(key string, loc *time.Location) (label string, from, to time.Time) {
	now := time.Now().In(loc)
	y := now.Year()
	q := (int(now.Month())-1)/3 + 1
	if parts := strings.Split(strings.ToUpper(strings.TrimSpace(key)), "-Q"); len(parts) == 2 {
		if py, err1 := strconv.Atoi(parts[0]); err1 == nil && py >= 2000 && py <= 2100 {
			if pq, err2 := strconv.Atoi(parts[1]); err2 == nil && pq >= 1 && pq <= 4 {
				y, q = py, pq
			}
		}
	}
	startMonth := time.Month((q-1)*3 + 1)
	from = time.Date(y, startMonth, 1, 0, 0, 0, 0, loc)
	to = from.AddDate(0, 3, 0)
	return fmt.Sprintf("%04d-Q%d", y, q), from, to
}

func (w *Module) mountRollup(r chi.Router) {
	r.Get("/weekly/rollup", w.handleRollup)
}

func (w *Module) handleRollup(wtr http.ResponseWriter, r *http.Request) {
	period := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("period")))
	key := strings.TrimSpace(r.URL.Query().Get("key"))
	loc := time.Local

	var label string
	var from, to time.Time
	switch period {
	case "quarter":
		label, from, to = QuarterBounds(key, loc)
	default:
		period = "month"
		label, from, to = MonthBounds(key, loc)
	}
	sections := w.CollectWeeklySections(r.Context(), from, to)
	httpx.WriteJSON(wtr, http.StatusOK, map[string]any{
		"period":   period,
		"label":    label,
		"from":     from.Format(time.RFC3339),
		"to":       to.Format(time.RFC3339),
		"sections": sections,
	})
}

// collectExtendedSections gathers the 7 additional F4 domains (projects, collect, books, assets,
// market, github, deploy) across any [from, to) window so weekly, monthly and quarterly rollups
// share the exact same full-workspace coverage.
func (w *Module) collectExtendedSections(ctx context.Context, from, to time.Time, seen map[string]bool) []module.WeeklySection {
	db := w.st.DB()
	if db == nil {
		return nil
	}
	fromS := from.UTC().Format(time.RFC3339)
	toS := to.UTC().Format(time.RFC3339)
	var out []module.WeeklySection

	countSQL := func(q string, args ...any) int {
		var n int
		_ = db.QueryRowContext(ctx, q, args...).Scan(&n)
		return n
	}

	if !seen["projects"] && w.blockEnabled("projects") {
		done := countSQL(`SELECT COUNT(*) FROM projects_tasks WHERE status='done' AND done_at >= ? AND done_at < ?`, fromS, toS)
		created := countSQL(`SELECT COUNT(*) FROM projects_tasks WHERE created_at >= ? AND created_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "projects", Title: "项目与任务",
			Metrics: []module.WeeklyMetric{
				{Label: "完成任务", Current: done, NoPrevious: true},
				{Label: "新建任务", Current: created, NoPrevious: true},
			},
		})
	}
	if !seen["collect"] && w.blockEnabled("collect") {
		added := countSQL(`SELECT COUNT(*) FROM collect_items WHERE created_at >= ? AND created_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "collect", Title: "收藏",
			Metrics: []module.WeeklyMetric{{Label: "新增收藏", Current: added, NoPrevious: true}},
		})
	}
	if !seen["books"] && w.blockEnabled("rss") {
		ann := countSQL(`SELECT COUNT(*) FROM book_annotations WHERE created_at >= ? AND created_at < ?`, fromS, toS)
		finished := countSQL(`SELECT COUNT(*) FROM books WHERE finished_at >= ? AND finished_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "books", Title: "书架",
			Metrics: []module.WeeklyMetric{
				{Label: "新增书摘划线", Current: ann, NoPrevious: true},
				{Label: "读完书籍", Current: finished, NoPrevious: true},
			},
		})
	}
	if !seen["assets"] && w.blockEnabled("assets") {
		added := countSQL(`SELECT COUNT(*) FROM assets WHERE trashed_at IS NULL AND created_at >= ? AND created_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "assets", Title: "素材中心",
			Metrics: []module.WeeklyMetric{{Label: "新增素材", Current: added, NoPrevious: true}},
		})
	}
	if !seen["market"] && w.blockEnabled("market") {
		alerts := countSQL(`SELECT COUNT(*) FROM market_alerts WHERE triggered_at >= ? AND triggered_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "market", Title: "行情",
			Metrics: []module.WeeklyMetric{{Label: "触发价格预警", Current: alerts, NoPrevious: true}},
		})
	}
	if !seen["github"] && w.blockEnabled("github") {
		noted := countSQL(`SELECT COUNT(*) FROM github_star_meta WHERE updated_at >= ? AND updated_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "github", Title: "GitHub",
			Metrics: []module.WeeklyMetric{{Label: "整理 Star 批注", Current: noted, NoPrevious: true}},
		})
	}
	if !seen["deploy"] && w.blockEnabled("deploy") {
		deploys := countSQL(`SELECT COUNT(*) FROM deployments WHERE last_deployed_at >= ? AND last_deployed_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "deploy", Title: "部署",
			Metrics: []module.WeeklyMetric{{Label: "活跃部署更新", Current: deploys, NoPrevious: true}},
		})
	}
	return out
}
