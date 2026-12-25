package hot

import (
	"fmt"
	"io"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/net/html"
)

type trendingRepo struct {
	Author      string
	Name        string
	FullName    string
	URL         string
	Description string
	Language    string
	Stars       int
	Forks       int
	PeriodStars int
}

var (
	periodStarsRe  = regexp.MustCompile(`([\d,]+)\s+stars?\s+(?:today|this week|this month)`)
	reservedOwners = map[string]bool{
		"sponsors": true, "login": true, "signup": true, "orgs": true,
		"trending": true, "topics": true, "collections": true, "events": true,
		"features": true, "enterprise": true, "pricing": true, "about": true,
		"settings": true, "notifications": true, "marketplace": true, "explore": true,
	}
)

func parseTrendingHTML(r io.Reader) ([]trendingRepo, error) {
	doc, err := html.Parse(r)
	if err != nil {
		return nil, fmt.Errorf("解析页面失败: %w", err)
	}
	out := []trendingRepo{}
	seen := map[string]bool{}

	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "article" {
			if repo, ok := parseArticleNode(n); ok && !seen[repo.FullName] {
				seen[repo.FullName] = true
				out = append(out, repo)
			}
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out, nil
}

func parseArticleNode(art *html.Node) (trendingRepo, bool) {
	var repo trendingRepo
	h2 := findElement(art, func(n *html.Node) bool {
		return n.Data == "h2" || n.Data == "h1" || n.Data == "h3"
	})
	if h2 == nil {
		return repo, false
	}
	link := findElement(h2, func(n *html.Node) bool {
		return n.Data == "a" && attrVal(n, "href") != ""
	})
	if link == nil {
		return repo, false
	}
	author, name, ok := parseRepoHref(attrVal(link, "href"))
	if !ok {
		return repo, false
	}
	repo.Author = author
	repo.Name = name
	repo.FullName = author + "/" + name
	repo.URL = "https://github.com/" + repo.FullName

	if p := findElement(art, func(n *html.Node) bool { return n.Data == "p" }); p != nil {
		repo.Description = collapseSpace(nodeText(p))
	}
	if langNode := findElement(art, func(n *html.Node) bool {
		return attrVal(n, "itemprop") == "programmingLanguage"
	}); langNode != nil {
		repo.Language = collapseSpace(nodeText(langNode))
	}

	prefix := "/" + strings.ToLower(repo.FullName) + "/"
	var scanMeta func(n *html.Node)
	scanMeta = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "a":
				href := strings.ToLower(strings.TrimSpace(attrVal(n, "href")))
				if i := strings.IndexAny(href, "?#"); i >= 0 {
					href = href[:i]
				}
				switch {
				case href == prefix+"stargazers" || strings.HasSuffix(href, "/stargazers"):
					if v := parseCount(nodeText(n)); v > 0 || repo.Stars == 0 {
						repo.Stars = v
					}
				case href == prefix+"forks" || strings.HasSuffix(href, "/forks"):
					if v := parseCount(nodeText(n)); v > 0 || repo.Forks == 0 {
						repo.Forks = v
					}
				}
			case "span":
				txt := strings.ToLower(collapseSpace(nodeText(n)))
				if m := periodStarsRe.FindStringSubmatch(txt); len(m) == 2 {
					repo.PeriodStars = parseCount(m[1])
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			scanMeta(c)
		}
	}
	scanMeta(art)
	return repo, true
}

func parseRepoHref(raw string) (string, string, bool) {
	raw = strings.TrimSpace(raw)
	if u, err := url.Parse(raw); err == nil {
		if u.Host != "" && !strings.EqualFold(u.Host, "github.com") {
			return "", "", false
		}
		raw = u.Path
	}
	parts := strings.Split(strings.Trim(raw, "/"), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	if reservedOwners[strings.ToLower(parts[0])] {
		return "", "", false
	}
	return parts[0], parts[1], true
}

func parseCount(s string) int {
	s = strings.TrimSpace(strings.ReplaceAll(s, ",", ""))
	if s == "" {
		return 0
	}
	lower := strings.ToLower(s)
	mult := 1.0
	switch {
	case strings.HasSuffix(lower, "k"):
		mult = 1000
		lower = strings.TrimSuffix(lower, "k")
	case strings.HasSuffix(lower, "m"):
		mult = 1_000_000
		lower = strings.TrimSuffix(lower, "m")
	}
	if mult > 1 {
		f, err := strconv.ParseFloat(strings.TrimSpace(lower), 64)
		if err != nil {
			return 0
		}
		return int(f * mult)
	}
	n, err := strconv.Atoi(lower)
	if err != nil {
		return 0
	}
	return n
}

func findElement(root *html.Node, pred func(*html.Node) bool) *html.Node {
	var found *html.Node
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if found != nil {
			return
		}
		if n != root && n.Type == html.ElementNode && pred(n) {
			found = n
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return found
}

func attrVal(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, key) {
			return a.Val
		}
	}
	return ""
}

func nodeText(n *html.Node) string {
	var b strings.Builder
	var walk func(*html.Node)
	walk = func(cur *html.Node) {
		if cur.Type == html.TextNode {
			b.WriteString(cur.Data)
		}
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(n)
	return b.String()
}

func collapseSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
