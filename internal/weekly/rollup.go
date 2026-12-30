// 月报与季报复用各数据所有者提供的统计。宿主只负责时间范围、调度和结果展示。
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

// MonthBounds 接收 key（string，月份）、loc（*time.Location，当地时区），返回月份和左闭右开区间，格式错误使用本月。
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

// QuarterBounds 接收 key（string，季度）、loc（*time.Location，当地时区），返回季度和左闭右开区间，格式错误使用本季度。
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

// mountRollup 接收 r（chi.Router），登记周期回顾，无返回值，路由冲突由宿主处理。
func (w *Module) mountRollup(r chi.Router) {
	r.Get("/weekly/rollup", w.handleRollup)
}

// handleRollup 接收 wtr（http.ResponseWriter）、r（*http.Request），写回周期统计，无返回值，失败来源单独标记。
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

// marketActivity 接收 ctx（context.Context）、from 和 to（time.Time，查询区间）。
// 返回行情贡献及是否应展示。未安装或停用时跳过，读取失败单独标记，不能当作零次。
func (w *Module) marketActivity(ctx context.Context, from, to time.Time) (module.WeeklySection, bool) {
	if !broker.Available(w.Broker, "market-v2.activity.v1") {
		return module.WeeklySection{}, false
	}
	// 只接受非负计数，区分缺少字段与确实没有预警。
	type activity struct {
		Count *int `json:"count"`
	}
	res, err := broker.Invoke[map[string]time.Time, activity](ctx, w.Broker, w.ID(), "market-v2.activity.v1", map[string]time.Time{"from": from, "to": to})
	if err != nil || res.Count == nil || *res.Count < 0 {
		return module.WeeklySection{Module: "market", Title: "行情", Error: "行情统计暂不可用"}, true
	}
	return module.WeeklySection{Module: "market", Title: "行情", LocalOnly: true, Metrics: []module.WeeklyMetric{{Label: "本机预警记录", Current: *res.Count, NoPrevious: true}}}, true
}
