package notes

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"html/template"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	chromahtml "github.com/alecthomas/chroma/v2/formatters/html"
	"github.com/yuin/goldmark"
	highlighting "github.com/yuin/goldmark-highlighting/v2"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
)

// Code themes offered in the UI (highlight.js names) and the chroma style that matches each
// for published pages.
var codeThemes = map[string]string{
	"github":           "github",
	"github-dark":      "github-dark",
	"atom-one-light":   "xcode",
	"atom-one-dark":    "onedark",
	"monokai":          "monokai",
	"nord":             "nord",
	"tokyo-night-dark": "tokyonight-night",
	"vs":               "vs",
}

// pageTheme is the palette and type of a published page.
type pageTheme struct {
	Font, Fg, Muted, Bg, Soft, Line, Link, InlineCode string
	// AutoDark keeps a dark variant for readers whose system is in dark mode.
	AutoDark bool
}

const sansFont = `-apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC","Hiragino Sans GB","Microsoft YaHei",sans-serif`

var pageThemes = map[string]pageTheme{
	"default": {Font: sansFont, Fg: "#1f2328", Muted: "#656d76", Bg: "#ffffff", Soft: "#f6f8fa", Line: "#d0d7de", Link: "#1f5fd6", InlineCode: "#b4262f", AutoDark: true},
	"github":  {Font: sansFont, Fg: "#1f2328", Muted: "#59636e", Bg: "#ffffff", Soft: "#f6f8fa", Line: "#d1d9e0", Link: "#0969da", InlineCode: "#1f2328"},
	"notion":  {Font: `ui-sans-serif,-apple-system,"Segoe UI","PingFang SC","Microsoft YaHei",sans-serif`, Fg: "#37352f", Muted: "#787774", Bg: "#ffffff", Soft: "#f7f6f3", Line: "#e9e9e7", Link: "#37352f", InlineCode: "#eb5757"},
	"serif":   {Font: `"Noto Serif SC","Source Han Serif SC","Songti SC",STSong,Georgia,serif`, Fg: "#222222", Muted: "#6b6b6b", Bg: "#ffffff", Soft: "#f5f5f2", Line: "#e2e2dc", Link: "#8a3b12", InlineCode: "#8a3b12"},
	"paper":   {Font: sansFont, Fg: "#3a3226", Muted: "#857a68", Bg: "#fbf7ef", Soft: "#f3ecdd", Line: "#e5dcc8", Link: "#9a5b13", InlineCode: "#9a4313"},
	"dark":    {Font: sansFont, Fg: "#dcdde0", Muted: "#8b8f97", Bg: "#1e1f22", Soft: "#2b2d31", Line: "#3a3d43", Link: "#6ea8fe", InlineCode: "#ff9b8f"},
}

// ValidTheme / ValidCodeTheme report whether a setting value is known.
func ValidTheme(t string) bool     { _, ok := pageThemes[t]; return ok }
func ValidCodeTheme(t string) bool { _, ok := codeThemes[t]; return ok }

var (
	mdMu    sync.Mutex
	mdCache = map[string]goldmark.Markdown{}
)

// renderer returns a goldmark instance highlighting code with the chroma style for codeTheme.
// Raw HTML in notes is dropped except for the few rich-text tags in rich.go, so a published page
// can never carry scripts written into a note.
func renderer(codeTheme string) goldmark.Markdown {
	style, ok := codeThemes[codeTheme]
	if !ok {
		style = "github"
	}
	mdMu.Lock()
	defer mdMu.Unlock()
	if m, ok := mdCache[style]; ok {
		return m
	}
	m := goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.Footnote, richExtension(),
			highlighting.NewHighlighting(highlighting.WithStyle(style), highlighting.WithFormatOptions(chromahtml.WithClasses(false), chromahtml.TabWidth(4)))),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	mdCache[style] = m
	return m
}

var noteAnchorRe = regexp.MustCompile(`(?s)<a href="#notes/[^"]*"[^>]*>(.*?)</a>`)

// RenderBody converts Markdown to an HTML fragment, filling calendar blocks, event chips,
// market snapshots, diagrams and pre-rendered Mermaid SVGs from opt.
func RenderBody(content string, opt PageOptions) (string, error) {
	// 普通发布无交互授权上下文，禁止解析或外发实时引用与段落私有标识。
	content = publicReferenceText(StripAnchors(content))
	if len(opt.MermaidSVGs) > 0 {
		content = replaceMermaidFencesWithSlots(content, opt.MermaidSVGs)
	}
	var buf bytes.Buffer
	if err := renderer(opt.CodeTheme).Convert([]byte(content), &buf); err != nil {
		return "", err
	}
	// Links to other notes only work inside the panel: keep their text.
	out := noteAnchorRe.ReplaceAllString(buf.String(), "$1")
	out = fillSchedule(out, opt.Calendar, time.Now())
	out = fillMarket(out, opt.Market)
	out = fillCollect(out, opt.Collect)
	out = fillDiagrams(out, opt.Diagrams)
	out = fillMermaidSVGs(out, opt.MermaidSVGs)
	return fillWarnings(out, opt.Warnings, opt.HideWarnings), nil
}

// RenderedDiagram holds a sanitized vector SVG and display title for HTML publishing.
type RenderedDiagram struct {
	Title string
	SVG   string
}

var (
	renderDiagramRe = regexp.MustCompile(`<div\b[^>]*\bdata-diagram="([A-Za-z0-9_-]{8,64})"(?:\s+data-title="([^"<>]*)")?[^>]*>\s*</div>`)
	renderMermaidRe = regexp.MustCompile(`<div\b[^>]*\bdata-mermaid-svg="([a-f0-9]{64})"[^>]*>\s*</div>`)
	mermaidFenceRe  = regexp.MustCompile("(?m)^```[ \t]*mermaid[^\\n]*\\n([\\s\\S]*?)^```[ \t]*$")
)

func replaceMermaidFencesWithSlots(md string, svgs map[string]string) string {
	return mermaidFenceRe.ReplaceAllStringFunc(md, func(block string) string {
		m := mermaidFenceRe.FindStringSubmatch(block)
		if len(m) < 2 {
			return block
		}
		code := strings.TrimSpace(m[1])
		sum := sha256.Sum256([]byte(code))
		hash := hex.EncodeToString(sum[:])
		if svgs[hash] == "" {
			return block
		}
		return "\n<div data-mermaid-svg=\"" + hash + "\"></div>\n"
	})
}

func fillDiagrams(doc string, diagrams map[string]RenderedDiagram) string {
	if !strings.Contains(doc, "data-diagram=") {
		return doc
	}
	return renderDiagramRe.ReplaceAllStringFunc(doc, func(m string) string {
		sub := renderDiagramRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		id := sub[1]
		fallbackTitle := ""
		if len(sub) > 2 {
			fallbackTitle = html.UnescapeString(sub[2])
		}
		d, ok := diagrams[id]
		if !ok || strings.TrimSpace(d.SVG) == "" {
			if fallbackTitle == "" {
				fallbackTitle = "图表"
			}
			return fmt.Sprintf(`<div class="note-diagram-missing">📊 %s（图表预览不可用）</div>`, html.EscapeString(fallbackTitle))
		}
		title := d.Title
		if title == "" {
			title = fallbackTitle
		}
		clean := SanitizeSVG(d.SVG)
		if clean == "" {
			return ""
		}
		var b strings.Builder
		b.WriteString(`<figure class="note-diagram note-diagram-x6"><div class="note-diagram-canvas">`)
		b.WriteString(clean)
		b.WriteString(`</div>`)
		if title != "" {
			fmt.Fprintf(&b, `<figcaption>%s</figcaption>`, html.EscapeString(title))
		}
		b.WriteString(`</figure>`)
		return b.String()
	})
}

func fillMermaidSVGs(doc string, svgs map[string]string) string {
	if !strings.Contains(doc, "data-mermaid-svg=") {
		return doc
	}
	return renderMermaidRe.ReplaceAllStringFunc(doc, func(m string) string {
		sub := renderMermaidRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		clean := SanitizeSVG(svgs[sub[1]])
		if clean == "" {
			return ""
		}
		return `<figure class="note-diagram note-diagram-mermaid"><div class="note-diagram-canvas">` + clean + `</div></figure>`
	})
}

// CollectSource resolves a 收藏 item for published notes: a static card (title, link, remark,
// excerpt) without file content or players.
type CollectSource interface {
	GetCollectForRender(id string) (title, url, kind, note, content, source string, ok bool)
}

var renderCollectRe = regexp.MustCompile(`<div\b[^>]*\bdata-collect="([A-Za-z0-9_-]{8,64})"[^>]*>\s*</div>`)

func fillCollect(doc string, src CollectSource) string {
	if !strings.Contains(doc, "data-collect=") {
		return doc
	}
	return renderCollectRe.ReplaceAllStringFunc(doc, func(m string) string {
		sub := renderCollectRe.FindStringSubmatch(m)
		if src == nil || len(sub) < 2 {
			return ""
		}
		title, link, kind, note, content, source, ok := src.GetCollectForRender(sub[1])
		if !ok {
			return ""
		}
		var b strings.Builder
		b.WriteString(`<div style="margin:1em 0;padding:12px 14px;border:1px solid var(--line);border-radius:8px;background:var(--soft)">`)
		if kind == "text" && content != "" {
			fmt.Fprintf(&b, `<blockquote style="margin:0 0 6px;padding-left:10px;border-left:3px solid var(--line)">%s</blockquote>`, html.EscapeString(content))
		}
		label := title
		if label == "" {
			label = link
		}
		safe := ""
		if u, err := url.Parse(link); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			safe = u.String()
		}
		if safe != "" {
			fmt.Fprintf(&b, `<div style="font-weight:600"><a href="%s" rel="noopener noreferrer">%s</a></div>`, html.EscapeString(safe), html.EscapeString(label))
		} else if label != "" {
			fmt.Fprintf(&b, `<div style="font-weight:600">%s</div>`, html.EscapeString(label))
		}
		if source != "" {
			fmt.Fprintf(&b, `<div style="font-size:12px;color:var(--muted)">%s</div>`, html.EscapeString(source))
		}
		if note != "" {
			fmt.Fprintf(&b, `<div style="margin-top:6px;font-size:14px">%s</div>`, html.EscapeString(note))
		}
		b.WriteString(`</div>`)
		return b.String()
	})
}

// WarningSource resolves a warning ID to text/level/status for published notes (without streak or buttons).
type WarningSource interface {
	GetSummaryForRender(id string) (text, level, status string, ok bool)
}

var renderWarningRe = regexp.MustCompile(`<div\b[^>]*\bdata-warning="([A-Za-z0-9_-]{8,64})"[^>]*>\s*</div>`)

func fillWarnings(doc string, src WarningSource, hide bool) string {
	if !strings.Contains(doc, "data-warning=") {
		return doc
	}
	return renderWarningRe.ReplaceAllStringFunc(doc, func(m string) string {
		if hide || src == nil {
			return ""
		}
		sub := renderWarningRe.FindStringSubmatch(m)
		if len(sub) < 2 {
			return ""
		}
		text, level, status, ok := src.GetSummaryForRender(sub[1])
		if !ok {
			return ""
		}
		border, bg, tag := "#d97706", "rgba(217,119,6,0.08)", "警示"
		switch level {
		case "critical":
			border, bg, tag = "#dc2626", "rgba(220,38,38,0.08)", "严重警示"
		case "notice":
			border, bg, tag = "#6b7280", "rgba(107,114,128,0.08)", "提醒"
		}
		if status == "resolved" {
			tag += " · 已解除"
		}
		return fmt.Sprintf(
			`<div style="margin:1em 0;padding:12px 14px;border-left:3px solid %s;background:%s;border-radius:6px"><div style="font-size:12px;font-weight:600;color:%s;margin-bottom:4px">%s</div><div>%s</div></div>`,
			border, bg, border, html.EscapeString(tag), html.EscapeString(text),
		)
	})
}

var pageTmpl = template.Must(template.New("page").Parse(`<!doctype html>
<html lang="zh-CN">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<meta name="generator" content="dashbord">
<title>{{.Title}}</title>
<style>
:root { color-scheme: {{if .Theme.AutoDark}}light dark{{else if eq .ThemeName "dark"}}dark{{else}}light{{end}}; --fg:{{.Theme.Fg}}; --muted:{{.Theme.Muted}}; --bg:{{.Theme.Bg}}; --soft:{{.Theme.Soft}}; --line:{{.Theme.Line}}; --link:{{.Theme.Link}}; --icode:{{.Theme.InlineCode}}; }
{{if .Theme.AutoDark}}@media (prefers-color-scheme: dark) { :root { --fg:#e6edf3; --muted:#8d96a0; --bg:#0d1117; --soft:#161b22; --line:#30363d; --link:#58a6ff; --icode:#ff9b8f; } }{{end}}
* { box-sizing: border-box; }
body { margin:0; background:var(--bg); color:var(--fg); font:16px/1.75 {{.Font}}; }
main { max-width:{{if .Wide}}1040px{{else}}760px{{end}}; margin:0 auto; padding:56px 24px 96px; }
header { margin-bottom:32px; }
header h1 { font-size:2.1em; line-height:1.25; margin:0 0 8px; }
header p { margin:0; color:var(--muted); font-size:13px; }
h1,h2,h3,h4 { line-height:1.3; margin:1.8em 0 .6em; }
h2 { font-size:1.5em; padding-bottom:.25em; border-bottom:1px solid var(--line); }
h3 { font-size:1.25em; }
a { color:var(--link); }
code { font:0.88em/1.5 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace; background:var(--soft); color:var(--icode); padding:.15em .35em; border-radius:4px; }
pre { padding:14px 16px; border-radius:8px; overflow:auto; border:1px solid var(--line); background:var(--soft); }
pre code { background:none; padding:0; color:inherit; font-size:13px; }
blockquote { margin:1em 0; padding:0 1em; color:var(--muted); border-left:3px solid var(--line); }
table { border-collapse:collapse; display:block; overflow:auto; margin:1em 0; }
th,td { border:1px solid var(--line); padding:6px 12px; }
th { background:var(--soft); }
img { max-width:100%; border-radius:6px; }
hr { border:0; border-top:1px solid var(--line); margin:2em 0; }
ul > li:has(> input[type=checkbox]) { list-style:none; margin-left:-1.4em; }
input[type=checkbox] { margin-right:.5em; }
.unlock { margin:48px 0; padding:28px; border:1px solid var(--line); border-radius:12px; background:var(--soft); text-align:center; }
.unlock p { margin:0 0 14px; }
.unlock div { display:flex; gap:8px; justify-content:center; flex-wrap:wrap; }
.unlock input { font:inherit; padding:8px 12px; border:1px solid var(--line); border-radius:8px; background:var(--bg); color:var(--fg); min-width:220px; }
.unlock button { font:inherit; padding:8px 18px; border:0; border-radius:8px; background:var(--link); color:#fff; cursor:pointer; }
.unlock button:disabled { opacity:.6; cursor:default; }
#unlock-msg { margin:12px 0 0; min-height:1.5em; color:var(--muted); font-size:14px; }
#unlock-msg.err { color:#d1242f; }
span[data-color=gray] { color:#787774; } span[data-color=slate] { color:#475569; } span[data-color=brown] { color:#9f6b53; } span[data-color=red] { color:#d44c47; } span[data-color=rose] { color:#e11d48; } span[data-color=orange] { color:#d9730d; } span[data-color=amber] { color:#d97706; } span[data-color=yellow] { color:#b8860b; } span[data-color=lime] { color:#65a30d; } span[data-color=green] { color:#448361; } span[data-color=teal] { color:#0d9488; } span[data-color=cyan] { color:#0891b2; } span[data-color=sky] { color:#0284c7; } span[data-color=blue] { color:#337ea9; } span[data-color=indigo] { color:#4f46e5; } span[data-color=purple] { color:#9065b0; } span[data-color=pink] { color:#c14c8a; }
mark { color:inherit; padding:0 .1em; border-radius:3px; background:rgba(233,168,0,.22); }
mark[data-color=gray] { background:rgba(120,119,116,.16); } mark[data-color=slate] { background:rgba(71,85,105,.16); } mark[data-color=brown] { background:rgba(159,107,83,.18); } mark[data-color=red] { background:rgba(212,76,71,.18); } mark[data-color=rose] { background:rgba(225,29,72,.17); } mark[data-color=orange] { background:rgba(217,115,13,.18); } mark[data-color=amber] { background:rgba(217,119,6,.19); } mark[data-color=yellow] { background:rgba(233,168,0,.22); } mark[data-color=lime] { background:rgba(101,163,13,.19); } mark[data-color=green] { background:rgba(68,131,97,.18); } mark[data-color=teal] { background:rgba(13,148,136,.18); } mark[data-color=cyan] { background:rgba(8,145,178,.18); } mark[data-color=sky] { background:rgba(2,132,199,.18); } mark[data-color=blue] { background:rgba(51,126,169,.18); } mark[data-color=indigo] { background:rgba(79,70,229,.17); } mark[data-color=purple] { background:rgba(144,101,176,.18); } mark[data-color=pink] { background:rgba(193,76,138,.18); }
.note-mkt { margin:1em 0; padding:14px 16px; border:1px solid var(--line); border-radius:10px; background:var(--soft); }
.note-mkt-head { display:flex; flex-wrap:wrap; align-items:baseline; justify-content:space-between; gap:8px; }
.note-mkt-id { display:flex; flex-wrap:wrap; align-items:center; gap:6px; }
.note-mkt-code { font:12px/1.4 ui-monospace,SFMono-Regular,Menlo,Consolas,monospace; color:var(--muted); }
.note-mkt-tag { font-size:11px; padding:1px 6px; border-radius:4px; border:1px solid var(--line); color:var(--muted); }
.note-mkt-quote { display:flex; align-items:baseline; gap:8px; font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace; font-variant-numeric:tabular-nums; }
.note-mkt-quote.rise { color:#e11d48; }
.note-mkt-quote.fall { color:#059669; }
.note-mkt.up-green .note-mkt-quote.rise { color:#059669; }
.note-mkt.up-green .note-mkt-quote.fall { color:#e11d48; }
.note-mkt-quote.flat { color:var(--muted); }
.note-mkt-price { font-size:20px; font-weight:600; }
.note-mkt-chg { font-size:13px; }
.note-mkt-svg { display:block; width:100%; height:120px; margin-top:10px; }
.note-mkt-foot { margin-top:6px; font-size:11px; color:var(--muted); }
.note-mkt-meta { font-size:12px; color:var(--muted); }
time, span[data-event] { display:inline-block; padding:0 .4em; border-radius:4px; background:var(--soft); border:1px solid var(--line); font-size:.9em; line-height:1.5; white-space:nowrap; }
.note-plugin-card { margin:1em 0; padding:14px 16px; border:1px solid var(--line); border-radius:10px; background:var(--soft); overflow:hidden; }
.note-plugin-cover { display:block; width:calc(100% + 32px); max-height:220px; object-fit:cover; margin:-14px -16px 12px; border-radius:0; }
.note-plugin-head { display:flex; flex-wrap:wrap; align-items:baseline; justify-content:space-between; gap:8px; }
.note-plugin-title { font-weight:600; }
.note-plugin-title a { text-decoration:none; }
.note-plugin-badge, .note-plugin-src { font-size:11px; padding:1px 6px; border-radius:4px; border:1px solid var(--line); color:var(--muted); }
.note-plugin-sub { margin-top:2px; font-size:13px; color:var(--muted); }
.note-plugin-metrics { display:grid; grid-template-columns:repeat(auto-fill,minmax(110px,1fr)); gap:8px; margin-top:10px; }
.note-plugin-metric { display:flex; flex-direction:column; }
.note-plugin-metric .l { font-size:11px; color:var(--muted); }
.note-plugin-metric .v { font-family:ui-monospace,SFMono-Regular,Menlo,Consolas,monospace; font-variant-numeric:tabular-nums; font-weight:600; }
.note-plugin-metric .v.ok { color:#059669; } .note-plugin-metric .v.warn { color:#d97706; } .note-plugin-metric .v.error { color:#e11d48; } .note-plugin-metric .v.info { color:var(--link); } .note-plugin-metric .v.muted { color:var(--muted); }
.note-plugin-spark { display:block; width:100%; height:64px; margin-top:10px; }
.note-plugin-summary { margin:8px 0 0; font-size:14px; }
.note-plugin-html { margin-top:8px; font-size:14px; }
.note-plugin-foot { margin-top:8px; font-size:11px; color:var(--muted); }
span[data-plugin-chip] { display:inline-block; padding:0 .45em; border-radius:99px; background:var(--soft); border:1px solid var(--line); font-size:.9em; line-height:1.5; white-space:nowrap; }
.note-cal { margin:1em 0; padding:12px 14px; border:1px solid var(--line); border-radius:10px; }
.note-cal-title { font-weight:600; margin-bottom:8px; }
.note-cal ul { list-style:none; margin:0; padding:0; }
.note-cal li { font-size:14px; line-height:1.5; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
.note-cal li .t { color:var(--muted); font-variant-numeric:tabular-nums; }
.note-cal li.more { color:var(--muted); font-size:12px; }
.note-cal-empty { margin:0; color:var(--muted); font-size:14px; }
.note-cal-day { display:flex; gap:12px; padding:6px 0; border-top:1px solid var(--line); }
.note-cal-day:first-of-type { border-top:0; }
.note-cal-day .h { flex:0 0 7.5em; color:var(--muted); font-size:14px; }
.note-cal-day.today .h { color:var(--link); font-weight:600; }
.note-cal-day ul, .note-cal-day p { flex:1; min-width:0; }
table.note-cal-month { display:table; width:100%; table-layout:fixed; margin:0; }
.note-cal-month th { font-weight:500; color:var(--muted); font-size:13px; padding:4px; background:none; }
.note-cal-month td { vertical-align:top; height:5.2em; padding:4px 6px; }
.note-cal-month td.out { color:var(--muted); opacity:.55; }
.note-cal-month td .d { font-size:13px; }
.note-cal-month td.today .d { display:inline-block; min-width:1.6em; text-align:center; border-radius:99px; background:var(--link); color:#fff; }
.note-cal-month li { font-size:12px; }
.note-audio { margin:1em 0; padding:12px 14px; border:1px solid var(--line); border-radius:10px; background:var(--soft); }
.note-audio-head { display:flex; flex-wrap:wrap; align-items:center; gap:8px; margin-bottom:8px; font-size:13px; }
.note-audio-name { font-weight:600; min-width:0; overflow:hidden; text-overflow:ellipsis; white-space:nowrap; }
.note-audio-meta, .note-file-meta { font-size:12px; color:var(--muted); font-variant-numeric:tabular-nums; }
.note-audio audio { display:block; width:100%; height:38px; }
.note-file { margin:1em 0; padding:11px 14px; border:1px solid var(--line); border-radius:10px; background:var(--soft); display:flex; align-items:center; justify-content:space-between; gap:12px; }
.note-file-info { display:flex; flex-wrap:wrap; align-items:baseline; gap:8px; min-width:0; }
.note-file-name { font-weight:600; font-size:14px; word-break:break-all; }
.note-attach-dl { margin-left:auto; flex-shrink:0; font-size:12px; padding:3px 10px; border:1px solid var(--line); border-radius:6px; background:var(--bg); text-decoration:none; color:var(--link); }
.note-diagram { margin:1.25em 0; border:1px solid var(--line); border-radius:10px; background:var(--soft); overflow:hidden; }
.note-diagram-canvas { padding:16px; overflow:auto; display:flex; justify-content:center; background:#ffffff; }
.note-diagram-canvas svg { max-width:100%; height:auto; display:block; }
.note-diagram figcaption { padding:8px 14px; font-size:12px; color:var(--muted); border-top:1px solid var(--line); text-align:center; }
.note-diagram-missing { margin:1em 0; padding:12px 14px; border:1px dashed var(--line); border-radius:8px; color:var(--muted); font-size:13px; }
{{if eq .ThemeName "dark"}}.note-diagram-x6 .note-diagram-canvas { background:#16181d; } .note-diagram-x6 .note-diagram-canvas svg { filter:invert(0.92) hue-rotate(180deg); }{{end}}
{{if .Theme.AutoDark}}@media (prefers-color-scheme: dark) { .note-diagram-x6 .note-diagram-canvas { background:#16181d; } .note-diagram-x6 .note-diagram-canvas svg { filter:invert(0.92) hue-rotate(180deg); } }{{end}}
</style>
</head>
<body>
<main>
<header><h1>{{if .Icon}}{{.Icon}} {{end}}{{.Title}}</h1><p>更新于 {{.Updated}}</p></header>
{{if .Sealed}}<form id="unlock" class="unlock" autocomplete="off">
<p>🔒 这篇笔记已加密，请输入密码查看。</p>
<div><input type="password" aria-label="密码" placeholder="密码" autocomplete="current-password"><button type="submit">解锁</button></div>
<p id="unlock-msg"></p>
</form>
<article id="sealed" hidden data-salt="{{.Sealed.Salt}}" data-iter="{{.Sealed.Iter}}" data-nonce="{{.Sealed.Nonce}}" data-data="{{.Sealed.Data}}" data-check="{{.Sealed.Check}}"></article>
<script>{{.Script}}</script>
{{else}}{{.Body}}{{end}}
</main>
</body>
</html>
`))

// PageOptions are the notebook appearance settings applied to a published page.
type PageOptions struct {
	Theme, CodeTheme string
	Wide             bool
	// Calendar fills calendar blocks and event chips (nil: placeholders only).
	Calendar CalendarSource
	// Market fills embedded market asset quote & chart blocks (nil: placeholders only).
	Market MarketSource
	// Warnings fills embedded self-warning blocks (text & level only; never streak/buttons).
	Warnings WarningSource
	// HideWarnings omits warning blocks from the published page when true.
	HideWarnings bool
	// Collect fills embedded 收藏 blocks with static cards (nil: blocks are dropped).
	Collect CollectSource
	// Diagrams fills embedded <div data-diagram="..."> blocks with sanitized inline vector SVGs.
	Diagrams map[string]RenderedDiagram
	// MermaidSVGs maps sha256(trimmed mermaid code) -> sanitized SVG for zero-JS HTML publishing.
	MermaidSVGs map[string]string
}

//go:embed unlock.js
var unlockJS string

// sealedPage carries the encrypted body of a password-protected page (all base64 / hex).
type sealedPage struct {
	Salt, Nonce, Data, Check string
	Iter                     int
}

// pageCheck is the password check value used by the page's non-WebCrypto fallback.
func pageCheck(key []byte) string {
	sum := sha256.Sum256(append([]byte("dashbord-note-check:"), key...))
	return hex.EncodeToString(sum[:])[:32]
}

// RenderPage returns a standalone HTML document for a note.
func RenderPage(title, icon, content string, updated time.Time, opt PageOptions) ([]byte, error) {
	body, err := RenderBody(content, opt)
	if err != nil {
		return nil, err
	}
	return renderDoc(title, icon, updated, opt, body, nil)
}

// RenderSealedPage returns a page whose body is encrypted with the note key (derived from the
// note password with salt / iter) and decrypted in the reader's browser after asking for it.
func RenderSealedPage(title, icon, content string, updated time.Time, opt PageOptions, key, salt []byte, iter int) ([]byte, error) {
	body, err := RenderBody(content, opt)
	if err != nil {
		return nil, err
	}
	sealed, err := seal(key, []byte(body), nil)
	if err != nil {
		return nil, err
	}
	enc := base64.StdEncoding.EncodeToString
	return renderDoc(title, icon, updated, opt, "", &sealedPage{
		Salt: enc(salt), Iter: iter, Nonce: enc(sealed[:12]), Data: enc(sealed[12:]), Check: pageCheck(key),
	})
}

func renderDoc(title, icon string, updated time.Time, opt PageOptions, body string, sp *sealedPage) ([]byte, error) {
	if title == "" {
		title = "无标题"
	}
	th, ok := pageThemes[opt.Theme]
	if !ok {
		opt.Theme, th = "default", pageThemes["default"]
	}
	var buf bytes.Buffer
	err := pageTmpl.Execute(&buf, map[string]any{
		"Title":     title,
		"Icon":      icon,
		"Updated":   updated.Local().Format("2006-01-02 15:04"),
		"Theme":     th,
		"ThemeName": opt.Theme,
		"Font":      template.CSS(th.Font),
		"Wide":      opt.Wide,
		"Body":      template.HTML(body), // goldmark output with raw HTML disabled
		"Sealed":    sp,
		"Script":    template.JS(unlockJS),
	})
	return buf.Bytes(), err
}
