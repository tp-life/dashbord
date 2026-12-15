package rss

import (
	"bytes"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/microcosm-cc/bluemonday"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	policyOnce sync.Once
	policy     *bluemonday.Policy
)

// embedSrc are the iframe sources kept in article bodies (video players).
var embedSrc = regexp.MustCompile(`^https://(www\.youtube(-nocookie)?\.com/embed/|player\.bilibili\.com/|player\.vimeo\.com/video/)`)

func sanitizer() *bluemonday.Policy {
	policyOnce.Do(func() {
		p := bluemonday.UGCPolicy()
		p.RequireNoReferrerOnLinks(true)
		p.AddTargetBlankToFullyQualifiedLinks(true)
		p.AllowElements("figure", "figcaption", "picture", "mark", "details", "summary")
		p.AllowAttrs("srcset", "sizes", "type", "media").OnElements("source")
		p.AllowElements("source")
		p.AllowAttrs("srcset", "sizes").OnElements("img")
		p.AllowAttrs("src", "controls", "preload", "poster", "width", "height").OnElements("audio", "video")
		p.AllowAttrs("src").Matching(embedSrc).OnElements("iframe")
		p.AllowAttrs("allowfullscreen", "width", "height", "frameborder").OnElements("iframe")
		p.AllowAttrs("class").Matching(regexp.MustCompile(`^language-[\w+-]+$`)).OnElements("code")
		policy = p
	})
	return policy
}

// lazySrcAttrs are attributes lazy-loading scripts keep the real image URL in.
var lazySrcAttrs = []string{"data-src", "data-original", "data-lazy-src", "data-actualsrc", "data-url"}

// sanitizeHTML resolves relative URLs against base, promotes lazy-loaded image sources and
// removes everything but safe formatting markup.
func sanitizeHTML(raw string, base *url.URL) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if !htmlTagRe.MatchString(raw) {
		// Plain text: keep paragraphs.
		var b strings.Builder
		for _, p := range strings.Split(raw, "\n\n") {
			if p = strings.TrimSpace(p); p != "" {
				b.WriteString("<p>" + html.EscapeString(p) + "</p>")
			}
		}
		return b.String()
	}
	nodes, err := html.ParseFragment(strings.NewReader(raw), &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div})
	if err == nil {
		var buf bytes.Buffer
		for _, n := range nodes {
			fixURLs(n, base)
			_ = html.Render(&buf, n)
		}
		raw = buf.String()
	}
	return strings.TrimSpace(sanitizer().Sanitize(raw))
}

func fixURLs(n *html.Node, base *url.URL) {
	if n.Type == html.ElementNode {
		if n.Data == "img" {
			src := attr(n, "src")
			if src == "" || strings.HasPrefix(src, "data:") {
				for _, k := range lazySrcAttrs {
					if v := attr(n, k); v != "" {
						setAttr(n, "src", v)
						break
					}
				}
			}
		}
		for i, a := range n.Attr {
			switch a.Key {
			case "href", "src", "poster":
				if strings.HasPrefix(a.Val, "#") || strings.HasPrefix(a.Val, "mailto:") {
					continue
				}
				if v := absURL(base, a.Val); v != "" {
					n.Attr[i].Val = v
				}
			case "srcset":
				n.Attr[i].Val = fixSrcset(a.Val, base)
			}
		}
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		fixURLs(c, base)
	}
}

func fixSrcset(v string, base *url.URL) string {
	parts := strings.Split(v, ",")
	for i, p := range parts {
		f := strings.Fields(strings.TrimSpace(p))
		if len(f) == 0 {
			continue
		}
		if u := absURL(base, f[0]); u != "" {
			f[0] = u
		}
		parts[i] = strings.Join(f, " ")
	}
	return strings.Join(parts, ", ")
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

func setAttr(n *html.Node, key, val string) {
	for i, a := range n.Attr {
		if a.Key == key {
			n.Attr[i].Val = val
			return
		}
	}
	n.Attr = append(n.Attr, html.Attribute{Key: key, Val: val})
}

var (
	tagRe   = regexp.MustCompile(`(?s)<(script|style)[^>]*>.*?</(script|style)>|<[^>]+>`)
	spaceRe = regexp.MustCompile(`\s+`)
	imgRe   = regexp.MustCompile(`<img[^>]+src="([^"]+)"`)
	// htmlTagRe tells HTML from plain text (which may still contain a literal "<").
	htmlTagRe = regexp.MustCompile(`</?[a-zA-Z][^>]*>|<!--|&[a-z]+;|&#\d+;`)
)

func stripTags(s string) string { return tagRe.ReplaceAllString(s, " ") }

// plainText returns the visible text of an HTML fragment with collapsed whitespace.
func plainText(h string) string {
	return strings.TrimSpace(spaceRe.ReplaceAllString(html.UnescapeString(stripTags(h)), " "))
}

var inlineTagRe = regexp.MustCompile(`(?i)</?(?:a|abbr|b|bdi|bdo|big|cite|code|del|dfn|em|font|i|ins|kbd|mark|q|s|samp|small|span|strong|sub|sup|tt|u|var|wbr)(?:\s[^>]*)?/?>`)

// searchText is plainText for matching words: inline markup inside a word does not split it.
func searchText(h string) string { return plainText(inlineTagRe.ReplaceAllString(h, "")) }

// excerpt returns at most n runes of the visible text.
func excerpt(h string, n int) string {
	return clip(searchText(h), n)
}

func clip(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:n])) + "…"
}

func firstImage(h string) string {
	if m := imgRe.FindStringSubmatch(h); m != nil {
		return html.UnescapeString(m[1])
	}
	return ""
}
