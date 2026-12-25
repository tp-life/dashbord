package market

import "time"

// A 股 session states.
const (
	statusPre     = "pre"     // 盘前（A 股 9:15 前 / 港股 9:00 前 / 美股 4:00–9:30 ET）
	statusAuction = "auction" // 集合竞价（9:15–9:30）
	statusOpen    = "open"    // 交易中
	statusLunch   = "lunch"   // 午间休市
	statusPost    = "post"    // 盘后（美股 16:00–20:00 ET）
	statusClosed  = "closed"  // 已收盘
	statusHoliday = "holiday" // 休市（周末 / 节假日）
)

var shanghai = func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("CST", 8*3600)
}()

var newYork = func() *time.Location {
	if loc, err := time.LoadLocation("America/New_York"); err == nil {
		return loc
	}
	return time.FixedZone("EST", -5*3600)
}()

// sessionStatus is the A 股 session at now. lastQuote is the timestamp of the latest index quote
// (zero if unknown); a weekday whose session should have started but has no quote dated today is a
// holiday, which avoids shipping a holiday calendar.
func sessionStatus(now, lastQuote time.Time) string {
	t := now.In(shanghai)
	if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return statusHoliday
	}
	mins := t.Hour()*60 + t.Minute()
	if mins >= 9*60+35 && !lastQuote.IsZero() {
		lq := lastQuote.In(shanghai)
		if lq.Year() != t.Year() || lq.YearDay() != t.YearDay() {
			return statusHoliday
		}
	}
	switch {
	case mins < 9*60+15:
		return statusPre
	case mins < 9*60+30:
		return statusAuction
	case mins < 11*60+30:
		return statusOpen
	case mins < 13*60:
		return statusLunch
	case mins < 15*60:
		return statusOpen
	}
	return statusClosed
}

// hkSessionStatus is the HKEX trading session (HKT = Asia/Shanghai):
// 09:00–09:30 auction, 09:30–12:00 morning, 12:00–13:00 lunch, 13:00–16:00 afternoon.
func hkSessionStatus(now, lastQuote time.Time) string {
	t := now.In(shanghai)
	if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return statusHoliday
	}
	mins := t.Hour()*60 + t.Minute()
	if mins >= 9*60+35 && !lastQuote.IsZero() {
		lq := lastQuote.In(shanghai)
		if lq.Year() != t.Year() || lq.YearDay() != t.YearDay() {
			return statusHoliday
		}
	}
	switch {
	case mins < 9*60:
		return statusPre
	case mins < 9*60+30:
		return statusAuction
	case mins < 12*60:
		return statusOpen
	case mins < 13*60:
		return statusLunch
	case mins < 16*60:
		return statusOpen
	}
	return statusClosed
}

// usSessionStatus is the US equity session (America/New_York, handles DST):
// 04:00–09:30 pre-market, 09:30–16:00 regular trading, 16:00–20:00 after-hours.
func usSessionStatus(now, lastQuote time.Time) string {
	t := now.In(newYork)
	if wd := t.Weekday(); wd == time.Saturday || wd == time.Sunday {
		return statusHoliday
	}
	mins := t.Hour()*60 + t.Minute()
	if mins >= 9*60+40 && !lastQuote.IsZero() {
		lq := lastQuote.In(newYork)
		if lq.Year() != t.Year() || lq.YearDay() != t.YearDay() {
			return statusHoliday
		}
	}
	switch {
	case mins < 4*60:
		return statusClosed
	case mins < 9*60+30:
		return statusPre
	case mins < 16*60:
		return statusOpen
	case mins < 20*60:
		return statusPost
	}
	return statusClosed
}

// sessionLive reports whether prices move in this state (fast refresh).
func sessionLive(s string) bool { return s == statusOpen || s == statusAuction }

// sessionExtended reports whether quotes / alerts should be treated as active (includes US pre/post).
func sessionExtended(exchange, s string) bool {
	if sessionLive(s) {
		return true
	}
	return exchange == exUS && (s == statusPre || s == statusPost)
}

func exchangeLocation(exchange string) *time.Location {
	if exchange == exUS {
		return newYork
	}
	return shanghai
}

// sessionTag keys a cache entry to the exchange's local trading date and session phase so
// crossing midnight or transitioning sessions (e.g. pre -> open, open -> closed) refreshes at once.
func sessionTag(now time.Time, exchange, status string) string {
	return now.In(exchangeLocation(exchange)).Format("2006-01-02") + ":" + status
}
