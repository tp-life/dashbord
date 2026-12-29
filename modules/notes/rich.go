package notes

import (
	"context"
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"strconv"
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
 *   <span data-color="red">…</span>      text colour (named preset or #rrggbb)
 *   <mark data-color="yellow">…</mark>   background colour (named preset or #rrggbb[aa])
 *   <u>…</u>                             underline
 *   <time datetime="2026-12-01">…</time> date
 *   <span data-event="ID">…</span>       schedule event
 *   <div data-calendar="week"></div>     calendar block
 *   <div data-market="cn:sh600519" data-period="intraday"></div>  market quote & trend chart block
 *   <div data-collect="ITEM_ID"></div>   收藏 item card (static card when published)
 *   <div data-audio="URL" data-name="…" data-size="…" data-duration="…"></div>  voice / audio block
 *   <div data-file="URL" data-name="…" data-size="…" data-mime="…"></div>       file attachment block
 *   <span data-plugin-chip="id:kind" data-ref="…">…</span>        plugin reference chip (plugins.go)
 *   <div data-plugin-block="id:kind" data-ref="…" data-snapshot="…"></div>  plugin card (plugins.go)
 *
 * Published pages pass through exactly these tags; any other raw HTML is still dropped, so a page
 * can never carry scripts or handlers written into a note.
 */

// NoteColors are the named colour presets the editor offers (text and background).
var NoteColors = []string{
	"gray", "slate", "brown", "red", "rose",
	"orange", "amber", "yellow", "lime", "green", "teal",
	"cyan", "sky", "blue", "indigo", "purple", "pink",
}

var (
	colorAlt        = strings.Join(NoteColors, "|")
	hexColorToken   = `#[0-9a-fA-F]{6}(?:[0-9a-fA-F]{2})?`
	colorTagHexRe   = regexp.MustCompile(`^<(span|mark) data-color="(` + hexColorToken + `)">$`)
	allowedInlineRe = regexp.MustCompile(`^(?:<(?:span|mark) data-color="(?:` + colorAlt + `|` + hexColorToken + `)">|<span data-event="[A-Za-z0-9_-]{1,64}">|` + pluginChipOpen + `|<time datetime="\d{4}-\d{2}-\d{2}">|<u>|</(?:span|mark|u|time)>)$`)
	calendarBlockRe = regexp.MustCompile(`^<div data-calendar="(week|month|upcoming)"></div>\s*$`)
	calendarOutRe   = regexp.MustCompile(`<div data-calendar="(week|month|upcoming)"></div>`)
	marketBlockRe   = regexp.MustCompile(`^<div data-market="([A-Za-z0-9:._-]{3,64})"(?: data-period="(intraday|1m|5m|15m|1h|4h|1d|1w|1M)")?></div>\s*$`)
	marketOutRe     = regexp.MustCompile(`<div data-market="([A-Za-z0-9:._-]{3,64})"(?: data-period="(intraday|1m|5m|15m|1h|4h|1d|1w|1M)")?></div>`)
	warningBlockRe  = regexp.MustCompile(`^<div data-warning="([A-Za-z0-9_-]{8,64})"></div>\s*$`)
	collectBlockRe  = regexp.MustCompile(`^<div data-collect="([A-Za-z0-9_-]{8,64})"></div>\s*$`)
	diagramDivRe    = regexp.MustCompile(`^<div((?:\s+data-(?:diagram|title|height)="[^"<>]*")+)\s*></div>\s*$`)
	diagramAttrRe   = regexp.MustCompile(`\s+data-(diagram|title|height)="([^"<>]*)"`)
	diagramIDValRe  = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	mermaidSlotRe   = regexp.MustCompile(`^<div data-mermaid-svg="([a-f0-9]{64})"></div>\s*$`)
	attachDivRe     = regexp.MustCompile(`^<div((?:\s+data-(?:audio|file|name|size|duration|mime)="[^"<>]*")+)\s*></div>\s*$`)
	attachAttrRe    = regexp.MustCompile(`\s+data-(audio|file|name|size|duration|mime)="([^"<>]*)"`)
	safeLocalRelRe  = regexp.MustCompile(`^(?:/api/notes/assets/|assets/)(?:prot_)?[a-f0-9]{24}\.[a-z0-9]{1,10}$`)
	safeDataURIRe   = regexp.MustCompile(`^data:[a-zA-Z0-9.+/-]+;base64,[A-Za-z0-9+/=]+$`)
	eventOutRe      = regexp.MustCompile(`<span data-event="([A-Za-z0-9_-]{1,64})">(.*?)</span>`)
)

func safeAttachmentURL(raw string) bool {
	u := strings.TrimSpace(raw)
	if u == "" {
		return false
	}
	if safeLocalRelRe.MatchString(u) || safeDataURIRe.MatchString(u) {
		return true
	}
	parsed, err := url.Parse(u)
	if err != nil || parsed.Host == "" {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

func formatBytesLabel(raw string) string {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return ""
	}
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.2f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.2f GB", float64(n)/(1024*1024*1024))
	}
}

func formatDurationLabel(raw string) string {
	sec, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || sec <= 0 {
		return ""
	}
	m, s := sec/60, sec%60
	return fmt.Sprintf("%02d:%02d", m, s)
}

func attachmentDownloadHref(rawURL, displayName string) string {
	if strings.HasPrefix(rawURL, localAssetPrefix) {
		q := "download=1"
		if displayName != "" {
			q += "&filename=" + url.QueryEscape(displayName)
		}
		return rawURL + "?" + q
	}
	return rawURL
}

func renderAttachmentBlock(raw string) (string, bool) {
	m := attachDivRe.FindStringSubmatch(raw)
	if m == nil {
		return "", false
	}
	attrs := map[string]string{}
	for _, am := range attachAttrRe.FindAllStringSubmatch(m[1], -1) {
		attrs[am[1]] = html.UnescapeString(am[2])
	}
	if audioURL := strings.TrimSpace(attrs["audio"]); audioURL != "" {
		if !safeAttachmentURL(audioURL) {
			return "", false
		}
		name := strings.TrimSpace(attrs["name"])
		if name == "" {
			name = "语音备忘"
		}
		var meta []string
		if d := formatDurationLabel(attrs["duration"]); d != "" {
			meta = append(meta, d)
		}
		if sz := formatBytesLabel(attrs["size"]); sz != "" {
			meta = append(meta, sz)
		}
		dlHref := attachmentDownloadHref(audioURL, name)
		var b strings.Builder
		b.WriteString(`<div class="note-audio"><div class="note-audio-head"><span class="note-audio-name">🎙️ `)
		b.WriteString(html.EscapeString(name))
		b.WriteString(`</span>`)
		if len(meta) > 0 {
			b.WriteString(`<span class="note-audio-meta">`)
			b.WriteString(html.EscapeString(strings.Join(meta, " · ")))
			b.WriteString(`</span>`)
		}
		fmt.Fprintf(&b, `<a class="note-attach-dl" href="%s" download="%s" rel="noopener noreferrer">下载</a></div>`,
			html.EscapeString(dlHref), html.EscapeString(name))
		fmt.Fprintf(&b, `<audio controls preload="metadata" src="%s"></audio></div>`, html.EscapeString(audioURL))
		return b.String(), true
	}
	if fileURL := strings.TrimSpace(attrs["file"]); fileURL != "" {
		if !safeAttachmentURL(fileURL) {
			return "", false
		}
		name := strings.TrimSpace(attrs["name"])
		if name == "" {
			name = "附件文件"
		}
		sz := formatBytesLabel(attrs["size"])
		dlHref := attachmentDownloadHref(fileURL, name)
		var b strings.Builder
		b.WriteString(`<div class="note-file"><div class="note-file-info"><span class="note-file-name">📎 `)
		b.WriteString(html.EscapeString(name))
		b.WriteString(`</span>`)
		if sz != "" {
			b.WriteString(`<span class="note-file-meta">`)
			b.WriteString(html.EscapeString(sz))
			b.WriteString(`</span>`)
		}
		fmt.Fprintf(&b, `</div><a class="note-attach-dl" href="%s" download="%s" rel="noopener noreferrer">下载文件</a></div>`,
			html.EscapeString(dlHref), html.EscapeString(name))
		return b.String(), true
	}
	return "", false
}

// richHTML renders the allowed inline tags and rich blocks; other raw HTML is omitted.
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
	tag := b.String()
	if m := colorTagHexRe.FindStringSubmatch(tag); m != nil {
		prop := "color"
		if m[1] == "mark" {
			prop = "background-color"
		}
		hex := strings.ToLower(m[2])
		_, _ = fmt.Fprintf(w, `<%s data-color="%s" style="%s:%s">`, m[1], hex, prop, hex)
	} else if allowedInlineRe.MatchString(tag) {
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
	raw := strings.TrimSpace(b.String())
	if m := calendarBlockRe.FindStringSubmatch(raw); m != nil {
		// Placeholder filled in by fillSchedule after conversion.
		_, _ = fmt.Fprintf(w, "<div data-calendar=\"%s\"></div>\n", m[1])
	} else if m := pluginBlockRe.FindStringSubmatch(raw); m != nil {
		_, _ = w.WriteString(renderPluginCard(m[1], m[2], m[3]) + "\n")
	} else if m := marketBlockRe.FindStringSubmatch(raw); m != nil {
		// Placeholder filled in by fillMarket after conversion.
		if m[2] != "" {
			_, _ = fmt.Fprintf(w, "<div data-market=\"%s\" data-period=\"%s\"></div>\n", m[1], m[2])
		} else {
			_, _ = fmt.Fprintf(w, "<div data-market=\"%s\"></div>\n", m[1])
		}
	} else if m := warningBlockRe.FindStringSubmatch(raw); m != nil {
		// Placeholder filled in by fillWarnings after conversion.
		_, _ = fmt.Fprintf(w, "<div data-warning=\"%s\"></div>\n", m[1])
	} else if m := collectBlockRe.FindStringSubmatch(raw); m != nil {
		// Placeholder filled in by fillCollect after conversion.
		_, _ = fmt.Fprintf(w, "<div data-collect=\"%s\"></div>\n", m[1])
	} else if m := diagramDivRe.FindStringSubmatch(raw); m != nil {
		// Placeholder filled in by fillDiagrams after conversion.
		attrs := map[string]string{}
		for _, am := range diagramAttrRe.FindAllStringSubmatch(m[1], -1) {
			attrs[am[1]] = html.UnescapeString(am[2])
		}
		if diagramIDValRe.MatchString(attrs["diagram"]) {
			_, _ = fmt.Fprintf(w, `<div data-diagram="%s" data-title="%s"></div>`+"\n", attrs["diagram"], html.EscapeString(attrs["title"]))
		} else {
			_, _ = w.WriteString("<!-- raw HTML omitted -->\n")
		}
	} else if m := mermaidSlotRe.FindStringSubmatch(raw); m != nil {
		_, _ = fmt.Fprintf(w, "<div data-mermaid-svg=\"%s\"></div>\n", m[1])
	} else if rendered, ok := renderAttachmentBlock(raw); ok {
		_, _ = w.WriteString(rendered + "\n")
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

// ---------------------------------------------------------------- market data

// MarketSnapshot is one instrument's price and price curve rendered into a published note.
type MarketSnapshot struct {
	Ref       string
	Name      string
	Code      string
	Exchange  string
	Period    string
	Price     string
	Change    string
	ChangePct float64
	Time      string
	Series    []float64
	Base      float64
	UpGreen   bool
}

// MarketSource gives rendered notes access to live market quotes and chart points (wired in main).
type MarketSource interface {
	Snapshot(ctx context.Context, ref, period string) (MarketSnapshot, error)
}

// 外部提供者只有快照时明确标注，避免把单点价格当作旧笔记请求的历史周期。
var marketPeriodLabel = map[string]string{
	"snapshot": "快照",
	"intraday": "分时",
	"1m":       "1分",
	"5m":       "5分",
	"15m":      "15分",
	"1h":       "1时",
	"4h":       "4时",
	"1d":       "日K",
	"1w":       "周K",
	"1M":       "月K",
}

// fillMarket replaces market block placeholders with a static HTML + inline SVG snapshot card.
func fillMarket(body string, src MarketSource) string {
	return marketOutRe.ReplaceAllStringFunc(body, func(s string) string {
		m := marketOutRe.FindStringSubmatch(s)
		ref, period := m[1], m[2]
		if src == nil {
			return `<div class="note-mkt"><div class="note-mkt-head"><strong>` + html.EscapeString(ref) + `</strong><span class="note-mkt-meta">行情走势</span></div></div>`
		}
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		snap, err := src.Snapshot(ctx, ref, period)
		if err != nil {
			return `<div class="note-mkt"><div class="note-mkt-head"><strong>` + html.EscapeString(ref) + `</strong><span class="note-mkt-meta">暂无法获取行情</span></div></div>`
		}
		return renderMarketCard(snap)
	})
}

// renderMarketCard 输入展示快照 s，返回转义后的卡片 HTML，无外部错误。缺失涨幅基准时仅显示价格。
func renderMarketCard(s MarketSnapshot) string {
	name := s.Name
	if name == "" {
		name = s.Ref
	}
	periodLabel := marketPeriodLabel[s.Period]
	if periodLabel == "" {
		periodLabel = "分时"
	}
	toneCls := "flat"
	stroke := "#64748b"
	fill := "rgba(100,116,139,0.12)"
	if s.ChangePct > 0 {
		toneCls = "rise"
		if s.UpGreen {
			stroke, fill = "#059669", "rgba(5,150,105,0.12)"
		} else {
			stroke, fill = "#e11d48", "rgba(225,29,72,0.12)"
		}
	} else if s.ChangePct < 0 {
		toneCls = "fall"
		if s.UpGreen {
			stroke, fill = "#e11d48", "rgba(225,29,72,0.12)"
		} else {
			stroke, fill = "#059669", "rgba(5,150,105,0.12)"
		}
	}
	var b strings.Builder
	cls := "note-mkt"
	if s.UpGreen {
		cls += " up-green"
	}
	b.WriteString(`<div class="` + cls + `"><div class="note-mkt-head"><div class="note-mkt-id"><strong>` + html.EscapeString(name) + `</strong>`)
	if s.Code != "" {
		b.WriteString(`<span class="note-mkt-code">` + html.EscapeString(s.Code) + `</span>`)
	}
	if s.Exchange != "" {
		b.WriteString(`<span class="note-mkt-tag">` + html.EscapeString(s.Exchange) + `</span>`)
	}
	b.WriteString(`<span class="note-mkt-tag">` + html.EscapeString(periodLabel) + `</span></div>`)
	if s.Price != "" {
		pctStr := fmt.Sprintf("%+.2f%%", s.ChangePct)
		if s.ChangePct == 0 {
			pctStr = "0.00%"
		}
		b.WriteString(`<div class="note-mkt-quote ` + toneCls + `"><span class="note-mkt-price">` + html.EscapeString(s.Price) + `</span>`)
		if s.Change != "" {
			b.WriteString(`<span class="note-mkt-chg">` + html.EscapeString(s.Change) + ` ` + html.EscapeString(pctStr) + `</span>`)
		} else if s.Period != "snapshot" || s.Base > 0 {
			b.WriteString(`<span class="note-mkt-chg">` + html.EscapeString(pctStr) + `</span>`)
		}
		b.WriteString(`</div>`)
	}
	b.WriteString(`</div>`)
	if len(s.Series) >= 2 {
		b.WriteString(renderMarketSVG(s.Series, s.Base, stroke, fill))
	}
	if s.Time != "" {
		b.WriteString(`<div class="note-mkt-foot">行情快照 · ` + html.EscapeString(s.Time) + `</div>`)
	}
	b.WriteString(`</div>`)
	return b.String()
}

func renderMarketSVG(vals []float64, base float64, stroke, fill string) string {
	const w, h = 560.0, 120.0
	const padY = 8.0
	lo, hi := vals[0], vals[0]
	for _, v := range vals {
		if v < lo {
			lo = v
		}
		if v > hi {
			hi = v
		}
	}
	if base > 0 {
		if base < lo {
			lo = base
		}
		if base > hi {
			hi = base
		}
	}
	span := hi - lo
	if span <= 0 {
		span = math.Abs(hi) * 0.001
		if span == 0 {
			span = 1
		}
	}
	yOf := func(v float64) float64 {
		return h - padY - ((v-lo)/span)*(h-padY*2)
	}
	var line strings.Builder
	for i, v := range vals {
		x := float64(i) / float64(len(vals)-1) * w
		y := yOf(v)
		if i == 0 {
			fmt.Fprintf(&line, "M%.1f,%.1f", x, y)
		} else {
			fmt.Fprintf(&line, " L%.1f,%.1f", x, y)
		}
	}
	area := fmt.Sprintf("%s L%.1f,%.1f L0,%.1f Z", line.String(), w, h, h)
	var baseLine string
	if base > 0 {
		by := yOf(base)
		baseLine = fmt.Sprintf(`<line x1="0" x2="%.0f" y1="%.1f" y2="%.1f" stroke="var(--line)" stroke-width="1" stroke-dasharray="4 4"/>`, w, by, by)
	}
	return fmt.Sprintf(`<svg class="note-mkt-svg" viewBox="0 0 %.0f %.0f" preserveAspectRatio="none" aria-hidden="true">%s<path d="%s" fill="%s"/><path d="%s" fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round"/></svg>`, w, h, baseLine, area, fill, line.String(), stroke)
}
