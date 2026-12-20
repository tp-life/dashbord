package schedule

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/httpx"
)

const holidayRefreshEvery = 7 * 24 * time.Hour

var holidayClient = &http.Client{
	Timeout:   15 * time.Second,
	Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
}

func (m *Module) loadHolidays() time.Time {
	files, checked, err := m.st.HolidayYears()
	if err != nil {
		log.Printf("[schedule] 读取节假日缓存失败: %v", err)
	}
	for _, raw := range files {
		if y, days, err := ParseHolidayYear(raw); err == nil {
			SetHolidayYear(y, days)
		}
	}
	return checked
}

func (m *Module) refreshHolidays(ctx context.Context) error {
	year := m.now().In(m.Loc).Year()
	changed := false
	var firstErr error
	for _, y := range []int{year, year + 1} {
		raw, err := FetchHolidayYear(ctx, holidayClient, y)
		if errors.Is(err, ErrHolidaysNotPublished) {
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
		if _, days, err := ParseHolidayYear(raw); err == nil && SetHolidayYear(y, days) {
			changed = true
		}
	}
	if changed {
		m.changed("更新节假日安排")
		if m.Events != nil {
			m.Events.Publish(events.Event{Type: EventTypeHolidaysChanged, Source: m.ID(), Summary: "更新节假日安排"})
		}
	}
	if firstErr != nil {
		return firstErr
	}
	return m.st.SaveHolidayYear(0, nil, m.now())
}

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
	days, years := AllHolidays()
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
