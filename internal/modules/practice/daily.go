package practice

import (
	"time"

	"dashbord/internal/store"
)

// defaultDailyList supplies the daily problem when LeetCode's own is not available.
const defaultDailyList = "lc:hot100"

const dailyRetryGap = 30 * time.Minute

var beijing = time.FixedZone("CST", 8*3600)

// beijingDate is the date leetcode.cn files the problem of the day under.
func beijingDate(now time.Time) string { return now.In(beijing).Format("2006-01-02") }

// refreshDaily fetches today's official problem in the background unless it is already cached. The
// page never waits for it: the plan shows a problem from a list until this one arrives. The result
// goes to cache.db and is not synced, since every device can fetch the same one.
func (m *Module) refreshDaily(now time.Time) {
	if _, err := m.Store.GetPracticeDailyCache(beijingDate(now)); err == nil {
		return
	}
	m.dailyMu.Lock()
	defer m.dailyMu.Unlock()
	if !m.dailyTry.IsZero() && now.Sub(m.dailyTry) < dailyRetryGap {
		return
	}
	m.dailyTry = now
	go func() {
		if m.fetchDaily() == nil {
			m.emitChanged()
		}
	}()
}

func (m *Module) fetchDaily() error {
	p, date, err := m.LC.FetchDaily(m.ctx)
	if err != nil {
		return err
	}
	if err := m.Store.UpsertPracticeProblems([]store.PracticeProblem{*p}); err != nil {
		return err
	}
	return m.Store.SavePracticeDailyCache(store.PracticeDailyCache{
		Date: date, Slug: p.Slug, PaidOnly: p.PaidOnly, FetchedAt: m.now().Unix(),
	})
}
