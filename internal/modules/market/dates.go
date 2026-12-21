package market

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"dashbord/internal/store"

	"github.com/tp-life/dashbord/modules/schedule"
	wbevents "github.com/tp-life/dashbord/pkg/workbench/events"
)

// Corporate dates of the starred A 股 stocks (财报披露, 股权登记, 除权除息): shown in the detail
// drawer and put on the 日程 calendar as read-only all-day items.

var emDataWebURL = "https://datacenter-web.eastmoney.com/api/data/v1/get"

// CorpEvent is one dated corporate event.
type CorpEvent struct {
	Ref    string `json:"ref"`
	Name   string `json:"name"`
	Kind   string `json:"kind"` // report | record | exdiv
	Date   string `json:"date"` // 2006-01-02 (Asia/Shanghai)
	Title  string `json:"title"`
	Detail string `json:"detail,omitempty"`
}

const corpTTL = 12 * time.Hour

func (c *cnClient) datacenter(ctx context.Context, report, filter, sortCol string, size int) ([]map[string]any, error) {
	q := url.Values{
		"reportName": {report}, "columns": {"ALL"}, "filter": {filter},
		"sortColumns": {sortCol}, "sortTypes": {"-1"}, "pageSize": {fmt.Sprint(size)}, "pageNumber": {"1"},
	}
	body, err := c.emGet(ctx, emDataWebURL+"?"+q.Encode(), "https://data.eastmoney.com/")
	if err != nil {
		return nil, err
	}
	var resp struct {
		Result *struct {
			Data []map[string]any `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, err
	}
	if resp.Result == nil {
		return nil, nil
	}
	return resp.Result.Data, nil
}

// corpEvents lists the recent and upcoming report and dividend dates of one stock, oldest first.
// Priority: Eastmoney datacenter-web (includes report appointments + dividends, cached 12h) ->
// Tencent jiankuang fhsp (dividend record / ex-dividend dates) fallback.
func (c *cnClient) corpEvents(ctx context.Context, code, name string) ([]CorpEvent, error) {
	evs, err := c.emCorpEvents(ctx, code, name)
	if err == nil {
		return evs, nil
	}
	evs2, err2 := c.qqCorpEvents(ctx, code, name)
	if err2 == nil {
		return evs2, nil
	}
	return nil, fmt.Errorf("%v；%v", err, err2)
}

func (c *cnClient) emCorpEvents(ctx context.Context, code, name string) ([]CorpEvent, error) {
	ref := "cn:" + code
	filter := `(SECURITY_CODE="` + code[2:] + `")`
	str := func(m map[string]any, k string) string {
		s, _ := m[k].(string)
		return strings.TrimSpace(s)
	}
	var out []CorpEvent
	reports, err := c.datacenter(ctx, "RPT_PUBLIC_BS_APPOIN", filter, "REPORT_DATE", 4)
	if err != nil {
		return nil, fmt.Errorf("东方财富披露日期: %w", err)
	}
	for _, r := range reports {
		// The latest of: actual date, third / second / first change, first appointment.
		var day string
		for _, k := range []string{"ACTUAL_PUBLISH_DATE", "THIRD_CHANGE_DATE", "SECOND_CHANGE_DATE", "FIRST_CHANGE_DATE", "FIRST_APPOINT_DATE"} {
			if v := dateOnly(str(r, k)); v != "" {
				day = v
				break
			}
		}
		if day == "" {
			continue
		}
		period := strings.ReplaceAll(str(r, "REPORT_TYPE_NAME"), " ", "")
		detail := "预约披露"
		if str(r, "ACTUAL_PUBLISH_DATE") != "" {
			detail = "已披露"
		}
		out = append(out, CorpEvent{Ref: ref, Name: name, Kind: "report", Date: day, Title: name + " " + period + "披露", Detail: detail})
	}
	bonus, err := c.datacenter(ctx, "RPT_SHAREBONUS_DET", filter, "PLAN_NOTICE_DATE", 4)
	if err == nil {
		for _, b := range bonus {
			plan := str(b, "IMPL_PLAN_PROFILE")
			if d := dateOnly(str(b, "EQUITY_RECORD_DATE")); d != "" {
				out = append(out, CorpEvent{Ref: ref, Name: name, Kind: "record", Date: d, Title: name + " 股权登记日", Detail: plan})
			}
			if d := dateOnly(str(b, "EX_DIVIDEND_DATE")); d != "" {
				out = append(out, CorpEvent{Ref: ref, Name: name, Kind: "exdiv", Date: d, Title: name + " 除权除息", Detail: plan})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	return out, nil
}

// corpEventsOf returns one stock's dates through the cache.
func (m *Module) corpEventsOf(ctx context.Context, r Ref, name string) ([]CorpEvent, error) {
	v, err := m.cached(ctx, "corp:"+r.Raw, corpTTL, func(ctx context.Context) (any, error) {
		// Watchlist names can be bare codes (starred before the first quote): prefer the quote's.
		if name == "" || strings.TrimLeft(name, "0123456789") == "" {
			qs, _ := m.quotes(ctx, []Ref{r})
			if n := qs[r.Raw].Name; n != "" {
				name = n
			}
		}
		return m.cn.corpEvents(ctx, r.Symbol, name)
	})
	if err != nil {
		return nil, err
	}
	return v.([]CorpEvent), nil
}

// CalendarSource is the module's adapter for the 日程 calendar.
func (m *Module) CalendarSource() schedule.ExternalSource { return &marketCalendar{m: m} }

type marketCalendar struct {
	m          *Module
	refreshing atomic.Bool
}

// CalendarItems serves cached dates only (the calendar must stay fast); missing or old entries
// are fetched in the background and show up on the next load.
func (c *marketCalendar) CalendarItems(from, to time.Time) ([]schedule.ExternalItem, error) {
	set, _ := c.m.st.GetMarketSettings()
	if set.CalendarOff {
		return nil, nil
	}
	watch, err := c.m.st.ListMarketWatch(store.MarketBoardCN)
	if err != nil {
		return nil, err
	}
	var out []schedule.ExternalItem
	var stale []store.MarketWatch
	for _, w := range watch {
		r, err := ParseRef(w.Ref)
		if err != nil || r.Kind != kindStock {
			continue
		}
		v, at := c.m.cache.peek("corp:" + r.Raw)
		if v == nil || elapsedSince(at, time.Now()) > corpTTL {
			stale = append(stale, w)
		}
		evs, _ := v.([]CorpEvent)
		for _, e := range evs {
			day, err := time.ParseInLocation("2006-01-02", e.Date, shanghai)
			if err != nil || !day.Before(to) || !day.Add(24*time.Hour).After(from) {
				continue
			}
			out = append(out, schedule.ExternalItem{
				ScheduleEvent: schedule.ScheduleEvent{
					ID: "market:" + e.Ref + ":" + e.Kind + ":" + e.Date, Title: e.Title, Description: e.Detail,
					StartAt: day, EndAt: day.Add(24 * time.Hour), AllDay: true, RemindMinutes: schedule.NoReminder, Repeat: schedule.RepeatNone,
				},
				Source: "market", Ref: e.Ref,
				Link: &wbevents.Link{Module: "market", Ref: e.Ref},
			})
		}
	}
	if len(stale) > 0 && c.refreshing.CompareAndSwap(false, true) {
		go func() {
			defer c.refreshing.Store(false)
			for _, w := range stale {
				r, _ := ParseRef(w.Ref)
				ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
				_, _ = c.m.corpEventsOf(ctx, r, w.Name)
				cancel()
			}
		}()
	}
	return out, nil
}

func (c *marketCalendar) SetItemReminded(schedule.ExternalItem, time.Time) error { return nil }
func (c *marketCalendar) ProjectName(string) string                              { return "" }
