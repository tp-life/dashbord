package schedule

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"dashbord/internal/events"
	"dashbord/internal/holidays"
	"dashbord/internal/httpx"
)

// holidayRefreshEvery is how often the arrangement is checked for updates; the next year is
// usually announced in November and hardly ever changed afterwards.
const holidayRefreshEvery = 7 * 24 * time.Hour

var holidayClient = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{Proxy: http.ProxyFromEnvironment}}

// loadHolidays applies the downloaded years over the bundled ones.
func (m *Module) loadHolidays() time.Time {
	files, checked, err := m.st.HolidayYears()
	if err != nil {
		log.Printf("[schedule] 读取节假日缓存失败: %v", err)
	}
	for _, raw := range files {
		if y, days, err := holidays.Parse(raw); err == nil {
			holidays.Set(y, days)
		}
	}
	return checked
}

// refreshHolidays downloads this year and the next. A next year not announced yet is no error.
func (m *Module) refreshHolidays(ctx context.Context) error {
	year := m.now().In(m.Loc).Year()
	changed := false
	var firstErr error
	for _, y := range []int{year, year + 1} {
		raw, err := holidays.Fetch(ctx, holidayClient, y)
		if errors.Is(err, holidays.ErrNotPublished) {
			continue
		}
		if err == nil {
			err = m.st.SaveHolidayYear(y, raw, m.now())
		}
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if _, days, err := holidays.Parse(raw); err == nil && holidays.Set(y, days) {
			changed = true
		}
	}
	if changed {
		m.changed("更新节假日安排") // occurrences of the workdays rule may have moved
		m.Events.Publish(events.Event{Type: events.TypeHolidaysChanged, Source: m.ID(), Summary: "更新节假日安排"})
	}
	if firstErr != nil {
		return firstErr
	}
	return m.st.SaveHolidayYear(0, nil, m.now())
}

// holidayLoop keeps the arrangement current while holidays are shown.
func (m *Module) holidayLoop(ctx context.Context, checked time.Time) {
	t := time.NewTimer(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		cfg, err := m.st.GetScheduleSettings()
		if err == nil && cfg.ShowHolidays && m.now().Sub(checked) >= holidayRefreshEvery {
			if err := m.refreshHolidays(ctx); err != nil {
				if ctx.Err() == nil {
					log.Printf("[schedule] 更新节假日安排失败: %v", err)
				}
			} else {
				checked = m.now()
			}
		}
		t.Reset(6 * time.Hour)
	}
}

func (m *Module) writeHolidays(w http.ResponseWriter) {
	days, years := holidays.All()
	resp := map[string]any{"days": days, "years": years}
	if _, checked, err := m.st.HolidayYears(); err == nil && !checked.IsZero() {
		resp["checked_at"] = checked
	}
	httpx.WriteJSON(w, http.StatusOK, resp)
}

func (m *Module) handleHolidays(w http.ResponseWriter, _ *http.Request) { m.writeHolidays(w) }

func (m *Module) handleRefreshHolidays(w http.ResponseWriter, r *http.Request) {
	if err := m.refreshHolidays(r.Context()); err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	m.writeHolidays(w)
}
