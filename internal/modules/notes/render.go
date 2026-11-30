package notes

import (
	"bytes"
	"html/template"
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
// Raw HTML in notes is not passed through (goldmark's default), so a published page can never
// carry scripts written into a note.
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
		goldmark.WithExtensions(extension.GFM, extension.Footnote,
			highlighting.NewHighlighting(highlighting.WithStyle(style), highlighting.WithFormatOptions(chromahtml.WithClasses(false), chromahtml.TabWidth(4)))),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	mdCache[style] = m
	return m
}

// RenderBody converts Markdown to an HTML fragment.
func RenderBody(content, codeTheme string) (string, error) {
	var buf bytes.Buffer
	if err := renderer(codeTheme).Convert([]byte(content), &buf); err != nil {
		return "", err
	}
	return buf.String(), nil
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
</style>
</head>
<body>
<main>
<header><h1>{{if .Icon}}{{.Icon}} {{end}}{{.Title}}</h1><p>更新于 {{.Updated}}</p></header>
{{.Body}}
</main>
</body>
</html>
`))

// PageOptions are the notebook appearance settings applied to a published page.
type PageOptions struct {
	Theme, CodeTheme string
	Wide             bool
}

// RenderPage returns a standalone HTML document for a note.
func RenderPage(title, icon, content string, updated time.Time, opt PageOptions) ([]byte, error) {
	body, err := RenderBody(content, opt.CodeTheme)
	if err != nil {
		return nil, err
	}
	if title == "" {
		title = "无标题"
	}
	th, ok := pageThemes[opt.Theme]
	if !ok {
		opt.Theme, th = "default", pageThemes["default"]
	}
	var buf bytes.Buffer
	err = pageTmpl.Execute(&buf, map[string]any{
		"Title":     title,
		"Icon":      icon,
		"Updated":   updated.Local().Format("2006-01-02 15:04"),
		"Theme":     th,
		"ThemeName": opt.Theme,
		"Font":      template.CSS(th.Font),
		"Wide":      opt.Wide,
		"Body":      template.HTML(body), // goldmark output with raw HTML disabled
	})
	return buf.Bytes(), err
}
