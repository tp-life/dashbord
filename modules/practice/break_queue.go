// 分批复习适配器从原始事件计算当前待办。各入口复用同一选择结果，手动打开题库仍能看到真实到期日。
package practice

import (
	"dashbord/modules/practice/domain"
	"fmt"
	"time"
)

// batchProgress 描述本次队列未完成的积压和已延后数量。暂停仅隐藏派发，不伪造完成率。
type batchProgress struct {
	RefreshAfter   int64               `json:"refresh_after"`
	Window         domain.ReviewWindow `json:"window"`
	CardBacklog    int                 `json:"card_backlog"`
	CardHeld       int                 `json:"card_held"`
	ProblemBacklog int                 `json:"problem_backlog"`
	ProblemHeld    int                 `json:"problem_held"`
}

// batchStart 接收当前时刻和返学规则，返回确认时区的今日起点。未知时区仅在旧记录降级时沿用排期日界，无错误。
func batchStart(now time.Time, w domain.ReviewWindow) time.Time {
	if loc, err := time.LoadLocation(w.Zone); err == nil {
		now = now.In(loc)
	}
	return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
}

// problemBatch 接收当前时刻、休假投影、题目排期和暂停标记，返回可派发集合。历史重放时只读取作答所需字段，读取失败返回错误。
// 先重建今日首次作答前的状态。同一道题当日多次重做只占一个名额，撤销最后一条评分即可释放名额。
func (m *Module) problemBatch(now time.Time, w domain.ReviewWindow, states map[string]ScheduleState, skip map[string]bool) (domain.Batch, error) {
	var due []domain.BatchUnit
	done := 0
	start := batchStart(now, w)
	needHistory := false
	for slug, st := range states {
		if !skip[slug] && st.IsDue(now) {
			due = append(due, domain.BatchUnit{Key: slug, State: st})
		}
		if !w.Paused && w.Return != "" && st.LastAt != nil && !st.LastAt.Before(start) {
			needHistory = true
		}
	}
	if needHistory {
		rows, err := m.Store.db().Query("SELECT slug,id,finished_at,grade FROM practice_attempts WHERE deleted=0 ORDER BY finished_at,id")
		if err != nil {
			return domain.Batch{}, err
		}
		defer rows.Close()
		history := map[string][]ReviewEvent{}
		for rows.Next() {
			var slug string
			var e ReviewEvent
			if err = rows.Scan(&slug, &e.ID, &e.At, &e.Grade); err != nil {
				return domain.Batch{}, err
			}
			if last := states[slug].LastAt; last != nil && !last.Before(start) && e.At.Before(start) {
				history[slug] = append(history[slug], e)
			}
		}
		if err = rows.Err(); err != nil {
			return domain.Batch{}, err
		}
		policy := m.reviewPolicy()
		for _, events := range history {
			if w.Backlog(replayUnit(policy, events, now)) {
				done++
			}
		}
	}
	return w.Release(due, done, w.Problems), nil
}

// batchCardKey 接收卡片单元，返回只用于当前队列的稳定键。排序时挖空按数字顺序比较，无外部错误。
func batchCardKey(c CardUnit) string { return fmt.Sprintf("%s:%010d", c.Card.ID, c.Cloze) }

// cardsForWindow 接收规划时刻和休假规则，返回可发放卡片、待补量和延后量。常规每日总上限始终生效，无持久化操作。
// 到期卡优先于新卡。积压未完成时不再增加新单元，普通到期卡继续按原时间复习。
func (m *Module) cardsForWindow(now time.Time, w domain.ReviewWindow) ([]CardUnit, int, int) {
	cards, backlog, held, _ := m.cardBatches(now, w)
	return cards, backlog, held
}

// cardBatches 接收规划时刻 now 和休假窗口 w，返回正式队列、积压量、暂缓量及重练候选。只使用现有排期投影，不修改已确认的限额。
func (m *Module) cardBatches(now time.Time, w domain.ReviewWindow) ([]CardUnit, int, int, []CardUnit) {
	cfg, _ := m.Store.GetPracticeSettings()
	due, fresh, candidates, newToday, seenToday, done := m.cardReviewUnits(now, w)
	units := make([]domain.BatchUnit, 0, len(due))
	for _, u := range due {
		units = append(units, domain.BatchUnit{Key: batchCardKey(u), State: u.Schedule})
	}
	batch := w.Release(units, done, w.Cards)
	left := max(0, cfg.DailyMaxReviews-seenToday)
	queue := []CardUnit{}
	for _, u := range due {
		if len(queue) >= left {
			break
		}
		if batch.Allowed[batchCardKey(u)] {
			queue = append(queue, u)
		}
	}
	held := len(due) - len(queue)
	if !w.Paused && batch.Backlog == 0 {
		count := min(len(fresh), max(0, cfg.DailyNewCards-newToday), left-len(queue))
		queue = append(queue, fresh[:count]...)
	}
	return queue, batch.Backlog, held, candidates
}

// reviewRefreshAfter 接收排期时刻和休假投影，返回到下一次需要刷新页面的秒数，无错误。
// 排期日界和返学日界可以不同。各自取真实的次日零点，使用相对秒数避免浏览器与宿主时钟不一致。
func reviewRefreshAfter(now time.Time, w domain.ReviewWindow) int64 {
	end := time.Date(now.Year(), now.Month(), now.Day()+1, 0, 0, 0, 0, now.Location())
	if w.Return != "" {
		boundary := batchStart(now, w).AddDate(0, 0, 1)
		if boundary.Before(end) {
			end = boundary
		}
	}
	return max(1, end.Unix()-now.Unix())
}
