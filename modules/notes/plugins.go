package notes

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"math"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"github.com/microcosm-cc/bluemonday"
)

/*
 * Frontend plugin references inside notes (docs/plans/Dashbord 插件系统架构设计方案.md §6.6):
 *
 *   <span data-plugin-chip="pomodoro-player:track" data-ref="rain">🎧 雨声</span>      inline chip
 *   <div data-plugin-block="pomodoro-player:session" data-ref="2026-12-04" data-snapshot="…"></div>
 *
 * data-snapshot is base64url JSON (≤ 16 KB) of the plugin's NoteSnapshotPayload, saved with the
 * note so a published page (and the editor, when the plugin is off) renders without the plugin.
 * Published pages draw it as a standard .note-plugin-card: every field is escaped, the sparkline
 * SVG is generated here from numbers only, and optional html passes a strict bluemonday policy.
 */

const maxPluginSnapshot = 16 << 10

var (
	pluginRefChars = `[A-Za-z0-9._:/@+=%~-]{1,256}`
	pluginTarget   = `[a-z0-9][a-z0-9-]{1,47}:[a-z0-9][a-z0-9_-]{0,47}`
	pluginBlockRe  = regexp.MustCompile(`^<div data-plugin-block="(` + pluginTarget + `)" data-ref="(` + pluginRefChars + `)"(?: data-snapshot="([A-Za-z0-9_-]*)")?></div>\s*$`)
	pluginBlockAny = regexp.MustCompile(`(?m)^ {0,3}<div data-plugin-block="(` + pluginTarget + `)" data-ref="(` + pluginRefChars + `)"(?: data-snapshot="([A-Za-z0-9_-]*)")?></div>[ \t]*$`)
	pluginChipOpen = `<span data-plugin-chip="` + pluginTarget + `" data-ref="` + pluginRefChars + `">`
	pluginChipAny  = regexp.MustCompile(`<span data-plugin-chip="` + pluginTarget + `" data-ref="` + pluginRefChars + `">(.*?)</span>`)
)

// PluginSnapshot mirrors the SDK's NoteSnapshotPayload.
type PluginSnapshot struct {
	Card *struct {
		Title    string `json:"title"`
		Subtitle string `json:"subtitle"`
		Badge    string `json:"badge"`
		Cover    string `json:"cover"`
		URL      string `json:"url"`
		Metrics  []struct {
			Label string `json:"label"`
			Value string `json:"value"`
			Tone  string `json:"tone"`
		} `json:"metrics"`
		Summary   string `json:"summary"`
		Sparkline *struct {
			Points []float64 `json:"points"`
			Tone   string    `json:"tone"`
		} `json:"sparkline"`
		UpdatedAt string `json:"updatedAt"`
	} `json:"card"`
	HTML string `json:"html"`
}

// DecodePluginSnapshot parses a data-snapshot attribute ("" → nil).
func DecodePluginSnapshot(enc string) *PluginSnapshot {
	if enc == "" || len(enc) > maxPluginSnapshot {
		return nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(enc, "="))
	if err != nil {
		return nil
	}
	var s PluginSnapshot
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return &s
}

var (
	pluginPolicyOnce sync.Once
	pluginPolicy     *bluemonday.Policy
)

func pluginHTMLPolicy() *bluemonday.Policy {
	pluginPolicyOnce.Do(func() {
		p := bluemonday.UGCPolicy()
		p.RequireNoFollowOnLinks(true)
		p.AddTargetBlankToFullyQualifiedLinks(true)
		p.AllowURLSchemes("http", "https")
		pluginPolicy = p
	})
	return pluginPolicy
}

func safeHTTPURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return ""
	}
	return u.String()
}

var toneColor = map[string]string{"ok": "#059669", "warn": "#d97706", "error": "#e11d48", "info": "#2563eb", "muted": "#64748b"}

// pluginSparkline draws a polyline from numbers only (never plugin-provided SVG).
func pluginSparkline(points []float64, tone string) string {
	var pts []float64
	for _, p := range points {
		if !math.IsNaN(p) && !math.IsInf(p, 0) {
			pts = append(pts, p)
		}
	}
	if len(pts) < 2 {
		return ""
	}
	if len(pts) > 500 {
		pts = pts[len(pts)-500:]
	}
	lo, hi := pts[0], pts[0]
	for _, p := range pts {
		lo, hi = math.Min(lo, p), math.Max(hi, p)
	}
	if hi == lo {
		hi, lo = hi+1, lo-1
	}
	const w, h = 600.0, 80.0
	var b strings.Builder
	for i, p := range pts {
		x := float64(i) / float64(len(pts)-1) * w
		y := h - 4 - (p-lo)/(hi-lo)*(h-8)
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%.1f,%.1f", x, y)
	}
	color := toneColor[tone]
	if color == "" {
		color = toneColor["info"]
	}
	return `<svg class="note-plugin-spark" viewBox="0 0 600 80" preserveAspectRatio="none" aria-hidden="true"><polyline fill="none" stroke="` +
		color + `" stroke-width="2" vector-effect="non-scaling-stroke" stroke-linejoin="round" points="` + b.String() + `"/></svg>`
}

func pluginLabel(target string) (string, string) {
	id, kind, _ := strings.Cut(target, ":")
	return id, kind
}

// renderPluginCard renders a plugin block as a static card from its saved snapshot.
func renderPluginCard(target, ref, enc string) string {
	id, kind := pluginLabel(target)
	snap := DecodePluginSnapshot(enc)
	var b strings.Builder
	b.WriteString(`<div class="note-plugin-card" data-plugin="` + html.EscapeString(id) + `" data-kind="` + html.EscapeString(kind) + `">`)
	if snap == nil || (snap.Card == nil && strings.TrimSpace(snap.HTML) == "") {
		b.WriteString(`<div class="note-plugin-head"><strong>` + html.EscapeString(ref) + `</strong><span class="note-plugin-src">插件引用 · ` + html.EscapeString(id) + `</span></div></div>`)
		return b.String()
	}
	if c := snap.Card; c != nil {
		if cover := safeHTTPURL(c.Cover); cover != "" {
			b.WriteString(`<img class="note-plugin-cover" src="` + html.EscapeString(cover) + `" alt="" loading="lazy">`)
		}
		b.WriteString(`<div class="note-plugin-head"><span class="note-plugin-title">`)
		title := html.EscapeString(clipRunes(c.Title, 200))
		if title == "" {
			title = html.EscapeString(ref)
		}
		if u := safeHTTPURL(c.URL); u != "" {
			b.WriteString(`<a href="` + html.EscapeString(u) + `" rel="nofollow noopener" target="_blank">` + title + `</a>`)
		} else {
			b.WriteString(`<strong>` + title + `</strong>`)
		}
		b.WriteString(`</span>`)
		if c.Badge != "" {
			b.WriteString(`<span class="note-plugin-badge">` + html.EscapeString(clipRunes(c.Badge, 40)) + `</span>`)
		}
		b.WriteString(`</div>`)
		if c.Subtitle != "" {
			b.WriteString(`<div class="note-plugin-sub">` + html.EscapeString(clipRunes(c.Subtitle, 300)) + `</div>`)
		}
		if len(c.Metrics) > 0 {
			b.WriteString(`<div class="note-plugin-metrics">`)
			for i, m := range c.Metrics {
				if i >= 8 {
					break
				}
				cls := "v"
				if _, ok := toneColor[m.Tone]; ok {
					cls += " " + m.Tone
				}
				b.WriteString(`<div class="note-plugin-metric"><span class="l">` + html.EscapeString(clipRunes(m.Label, 40)) + `</span><span class="` +
					cls + `">` + html.EscapeString(clipRunes(m.Value, 60)) + `</span></div>`)
			}
			b.WriteString(`</div>`)
		}
		if c.Sparkline != nil {
			b.WriteString(pluginSparkline(c.Sparkline.Points, c.Sparkline.Tone))
		}
		if c.Summary != "" {
			b.WriteString(`<p class="note-plugin-summary">` + html.EscapeString(clipRunes(c.Summary, 2000)) + `</p>`)
		}
	}
	if s := strings.TrimSpace(snap.HTML); s != "" {
		b.WriteString(`<div class="note-plugin-html">` + pluginHTMLPolicy().Sanitize(s) + `</div>`)
	}
	foot := "来自插件 " + id
	if snap.Card != nil && snap.Card.UpdatedAt != "" {
		foot += " · " + clipRunes(snap.Card.UpdatedAt, 40)
	}
	b.WriteString(`<div class="note-plugin-foot">` + html.EscapeString(foot) + `</div></div>`)
	return b.String()
}

func clipRunes(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// PluginRefsToMarkdown rewrites plugin blocks and chips into readable plain Markdown (for .md
// publishing): blocks become a short quote summarising the snapshot, chips keep their label.
func PluginRefsToMarkdown(content string) string {
	content = pluginBlockAny.ReplaceAllStringFunc(content, func(s string) string {
		m := pluginBlockAny.FindStringSubmatch(s)
		id, _ := pluginLabel(m[1])
		snap := DecodePluginSnapshot(m[3])
		if snap == nil || snap.Card == nil {
			return "> 插件引用（" + id + "）：" + m[2]
		}
		c := snap.Card
		title := strings.TrimSpace(c.Title)
		if title == "" {
			title = m[2]
		}
		if u := safeHTTPURL(c.URL); u != "" {
			title = "[" + title + "](" + u + ")"
		}
		lines := []string{"> **" + title + "**"}
		if c.Subtitle != "" {
			lines = append(lines, "> "+clipRunes(c.Subtitle, 300))
		}
		var ms []string
		for _, mt := range c.Metrics {
			ms = append(ms, mt.Label+" "+mt.Value)
		}
		if len(ms) > 0 {
			lines = append(lines, "> "+strings.Join(ms, " · "))
		}
		if c.Summary != "" {
			lines = append(lines, "> "+strings.ReplaceAll(clipRunes(c.Summary, 600), "\n", " "))
		}
		lines = append(lines, "> — 来自插件 "+id)
		return strings.Join(lines, "\n")
	})
	return pluginChipAny.ReplaceAllString(content, "$1")
}
