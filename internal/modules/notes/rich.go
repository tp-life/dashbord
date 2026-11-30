package notes

import (
	"fmt"
	"html"
	"regexp"
	"strings"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	gmrenderer "github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/util"
)

/*
 * Rich text in notes is stored as a few inline HTML tags inside the Markdown (Markdown itself has
 * no colour or underline):
 *
 *   <span data-color="red">…</span>   text colour      <mark data-color="yellow">…</mark>  background
 *   <u>…</u>                          underline        <time datetime="2026-12-01">…</time> date
 *   <span data-event="ID">…</span>    schedule event   <div data-calendar="week"></div>    calendar block
 *
 * Published pages pass through exactly these tags; any other raw HTML is still dropped, so a page
 * can never carry scripts or handlers written into a note.
 */

// NoteColors are the colour names the editor offers (text and background).
var NoteColors = []string{"gray", "brown", "orange", "yellow", "green", "blue", "purple", "pink", "red"}

var (
	colorAlt        = strings.Join(NoteColors, "|")
	allowedInlineRe = regexp.MustCompile(`^(?:<(?:span|mark) data-color="(?:` + colorAlt + `)">|<span data-event="[A-Za-z0-9_-]{1,64}">|<time datetime="\d{4}-\d{2}-\d{2}">|<u>|</(?:span|mark|u|time)>)$`)
	calendarBlockRe = regexp.MustCompile(`^<div data-calendar="(week|month|upcoming)"></div>\s*$`)
	calendarOutRe   = regexp.MustCompile(`<div data-calendar="(week|month|upcoming)"></div>`)
	eventOutRe      = regexp.MustCompile(`<span data-event="([A-Za-z0-9_-]{1,64})">(.*?)</span>`)
)

// richHTML renders the allowed inline tags and calendar blocks; other raw HTML is omitted.
type richHTML struct{}

func (richHTML) RegisterFuncs(reg gmrenderer.NodeRendererFuncRegisterer) {
	reg.Register(ast.KindRawHTML, renderRawHTML)
	reg.Register(ast.KindHTMLBlock, renderHTMLBlock)
}

func renderRawHTML(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkSkipChildren, nil
	}
	n := node.(*ast.RawHTML)
	var b strings.Builder
	for i := 0; i < n.Segments.Len(); i++ {
		s := n.Segments.At(i)
		b.Write(s.Value(source))
	}
	if tag := b.String(); allowedInlineRe.MatchString(tag) {
		_, _ = w.WriteString(tag)
	} else {
		_, _ = w.WriteString("<!-- raw HTML omitted -->")
	}
	return ast.WalkSkipChildren, nil
}

func renderHTMLBlock(w util.BufWriter, source []byte, node ast.Node, entering bool) (ast.WalkStatus, error) {
	if !entering {
		return ast.WalkContinue, nil
	}
	n := node.(*ast.HTMLBlock)
	var b strings.Builder
	for i := 0; i < n.Lines().Len(); i++ {
		s := n.Lines().At(i)
		b.Write(s.Value(source))
	}
	if m := calendarBlockRe.FindStringSubmatch(strings.TrimSpace(b.String())); m != nil {
		// Placeholder filled in by fillCalendar after conversion.
		_, _ = fmt.Fprintf(w, "<div data-calendar=\"%s\"></div>\n", m[1])
	} else {
		_, _ = w.WriteString("<!-- raw HTML omitted -->\n")
	}
	return ast.WalkContinue, nil
}

func richExtension() goldmark.Extender { return richExt{} }

type richExt struct{}

func (richExt) Extend(m goldmark.Markdown) {
	m.Renderer().AddOptions(gmrenderer.WithNodeRenderers(util.Prioritized(richHTML{}, 100)))
}

// ---------------------------------------------------------------- schedule data

// CalendarItem is one schedule occurrence shown in a note.
type CalendarItem struct {
	Title      string
	Start, End time.Time
	AllDay     bool
}

// CalendarSource gives rendered notes access to the schedule (wired up in main).
type CalendarSource interface {
	// Range returns occurrences overlapping [from, to), ordered by start.
	Range(from, to time.Time) ([]CalendarItem, error)
	// Event returns the next (or current) occurrence of an event.
	Event(id string) (CalendarItem, bool)
	Location() *time.Location
}

var weekdayCN = []string{"日", "一", "二", "三", "四", "五", "六"}

func dayStart(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location())
}

func weekStart(t time.Time) time.Time {
	d := dayStart(t)
	off := (int(d.Weekday()) + 6) % 7 // Monday first
	return d.AddDate(0, 0, -off)
}

func eventLabel(it CalendarItem, now time.Time) string {
	s := it.Start.In(now.Location())
	day := fmt.Sprintf("%d月%d日 周%s", s.Month(), s.Day(), weekdayCN[s.Weekday()])
	if s.Year() != now.Year() {
		day = fmt.Sprintf("%d年", s.Year()) + day
	}
	if it.AllDay {
		return "📅 " + it.Title + " · " + day
	}
	return "📅 " + it.Title + " · " + day + " " + s.Format("15:04")
}

// fillSchedule replaces calendar placeholders with a snapshot of the schedule and refreshes
// event chips with their current title and time. Without a source, calendars show a note.
func fillSchedule(body string, src CalendarSource, now time.Time) string {
	if src != nil {
		now = now.In(src.Location())
		body = eventOutRe.ReplaceAllStringFunc(body, func(s string) string {
			m := eventOutRe.FindStringSubmatch(s)
			if it, ok := src.Event(m[1]); ok {
				return `<span data-event="` + m[1] + `">` + html.EscapeString(eventLabel(it, now)) + `</span>`
			}
			return s
		})
	}
	return calendarOutRe.ReplaceAllStringFunc(body, func(s string) string {
		view := calendarOutRe.FindStringSubmatch(s)[1]
		if src == nil {
			return `<div class="note-cal"><p class="note-cal-empty">日程视图</p></div>`
		}
		return renderCalendar(view, src, now)
	})
}

func renderCalendar(view string, src CalendarSource, now time.Time) string {
	var from, to time.Time
	var title string
	switch view {
	case "month":
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		from, to = weekStart(first), weekStart(first).AddDate(0, 0, 42)
		title = fmt.Sprintf("%d年%d月", now.Year(), now.Month())
	case "week":
		from = weekStart(now)
		to = from.AddDate(0, 0, 7)
		title = fmt.Sprintf("本周 · %d月%d日 – %d月%d日", from.Month(), from.Day(), to.AddDate(0, 0, -1).Month(), to.AddDate(0, 0, -1).Day())
	default:
		from = dayStart(now)
		to = from.AddDate(0, 0, 7)
		title = "未来 7 天"
	}
	items, err := src.Range(from, to)
	if err != nil {
		return `<div class="note-cal"><p class="note-cal-empty">读取日程失败</p></div>`
	}
	byDay := map[string][]CalendarItem{}
	key := func(t time.Time) string { return t.Format("2006-01-02") }
	for _, it := range items {
		s, e := it.Start.In(now.Location()), it.End.In(now.Location())
		for d := dayStart(s); d.Before(to) && (d.Before(e) || d.Equal(dayStart(s))); d = d.AddDate(0, 0, 1) {
			if !d.Before(from) {
				byDay[key(d)] = append(byDay[key(d)], it)
			}
			if !it.AllDay {
				break
			}
		}
	}
	itemHTML := func(it CalendarItem) string {
		t := "全天"
		if !it.AllDay {
			t = it.Start.In(now.Location()).Format("15:04")
		}
		return `<li><span class="t">` + t + `</span> ` + html.EscapeString(it.Title) + `</li>`
	}
	var b strings.Builder
	b.WriteString(`<div class="note-cal"><div class="note-cal-title">📅 ` + html.EscapeString(title) + `</div>`)
	today := key(now)
	if view == "month" {
		b.WriteString(`<table class="note-cal-month"><thead><tr>`)
		for _, w := range []string{"一", "二", "三", "四", "五", "六", "日"} {
			b.WriteString("<th>" + w + "</th>")
		}
		b.WriteString("</tr></thead><tbody>")
		for i := 0; i < 42; i++ {
			d := from.AddDate(0, 0, i)
			if i%7 == 0 {
				b.WriteString("<tr>")
			}
			cls := ""
			if d.Month() != now.Month() {
				cls = "out"
			}
			if key(d) == today {
				cls += " today"
			}
			fmt.Fprintf(&b, `<td class="%s"><div class="d">%d</div>`, strings.TrimSpace(cls), d.Day())
			if list := byDay[key(d)]; len(list) > 0 {
				b.WriteString("<ul>")
				for j, it := range list {
					if j == 3 {
						fmt.Fprintf(&b, `<li class="more">还有 %d 项</li>`, len(list)-3)
						break
					}
					b.WriteString(itemHTML(it))
				}
				b.WriteString("</ul>")
			}
			b.WriteString("</td>")
			if i%7 == 6 {
				b.WriteString("</tr>")
			}
		}
		b.WriteString("</tbody></table></div>")
		return b.String()
	}
	empty := true
	for d := from; d.Before(to); d = d.AddDate(0, 0, 1) {
		list := byDay[key(d)]
		if len(list) == 0 && view == "upcoming" {
			continue
		}
		empty = false
		cls := "note-cal-day"
		if key(d) == today {
			cls += " today"
		}
		fmt.Fprintf(&b, `<div class="%s"><div class="h">%d月%d日 周%s</div>`, cls, d.Month(), d.Day(), weekdayCN[d.Weekday()])
		if len(list) == 0 {
			b.WriteString(`<p class="note-cal-empty">无安排</p>`)
		} else {
			b.WriteString("<ul>")
			for _, it := range list {
				b.WriteString(itemHTML(it))
			}
			b.WriteString("</ul>")
		}
		b.WriteString("</div>")
	}
	if empty {
		b.WriteString(`<p class="note-cal-empty">没有安排</p>`)
	}
	b.WriteString("</div>")
	return b.String()
}
