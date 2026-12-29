// 周期回顾优先使用所有者注册的统计贡献，保留尚未迁移的历史统计入口。
package weekly

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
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

// collectExtendedSections 接受查询上下文、时间范围及已处理模块集合，返回其余统计项。
// 项目和部署通过内核 WeeklyReporter 独立贡献，未装配或停用时不查询其数据；其他旧查询失败沿用零值。
func (w *Module) collectExtendedSections(ctx context.Context, from, to time.Time, seen map[string]bool) []module.WeeklySection {
	db := w.st.DB()
	if db == nil {
		return nil
	}
	fromS := from.UTC().Format(time.RFC3339)
	toS := to.UTC().Format(time.RFC3339)
	var out []module.WeeklySection

	// countSQL 接收 q（固定 SQL 字符串）与 args（绑定参数），返回旧来源的计数。单条只读查询无需事务，失败沿用零值。
	countSQL := func(q string, args ...any) int {
		var n int
		_ = db.QueryRowContext(ctx, q, args...).Scan(&n)
		return n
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
		// 仅查询当前设备区间内的流水数量。缺失时省略，不能把查询失败表述为零次。
		if w.Broker != nil {
			type activity struct {
				Count int `json:"count"`
			}
			res, err := broker.Invoke[map[string]time.Time, activity](ctx, w.Broker, w.ID(), "market-v2.activity.v1", map[string]time.Time{"from": from, "to": to})
			if err == nil {
				out = append(out, module.WeeklySection{Module: "market", Title: "行情", Metrics: []module.WeeklyMetric{{Label: "本机预警记录", Current: res.Count, NoPrevious: true}}})
			}
		}
	}
	if !seen["github"] && w.blockEnabled("github") {
		noted := countSQL(`SELECT COUNT(*) FROM github_star_meta WHERE updated_at >= ? AND updated_at < ?`, fromS, toS)
		out = append(out, module.WeeklySection{
			Module: "github", Title: "GitHub",
			Metrics: []module.WeeklyMetric{{Label: "整理 Star 批注", Current: noted, NoPrevious: true}},
		})
	}
	return out
}
