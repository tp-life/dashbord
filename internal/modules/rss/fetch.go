package rss

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"dashbord/internal/store"

	"github.com/mmcdole/gofeed"
	ext "github.com/mmcdole/gofeed/extensions"
	"golang.org/x/net/html"
)

const (
	userAgent     = "Mozilla/5.0 (compatible; dashbord-rss/1.0; +https://github.com/)"
	fetchTimeout  = 20 * time.Second
	maxFeedBytes  = 8 << 20
	maxPageBytes  = 4 << 20
	maxItemsFetch = 100
)

// errNotModified means the server answered 304 (nothing new since the last fetch).
var errNotModified = errors.New("not modified")

func newClient() *http.Client {
	return &http.Client{
		Timeout: fetchTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("重定向次数过多")
			}
			return nil
		},
	}
}

// get fetches u with conditional headers; it returns the body (at most limit bytes).
func get(ctx context.Context, c *http.Client, u, etag, lastMod, accept string, limit int64) (body []byte, resp *http.Response, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, nil, fmt.Errorf("地址无效: %w", err)
	}
	req.Header.Set("User-Agent", userAgent)
	req.Header.Set("Accept", accept)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	if lastMod != "" {
		req.Header.Set("If-Modified-Since", lastMod)
	}
	resp, err = c.Do(req)
	if err != nil {
		return nil, nil, simplifyNetErr(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotModified {
		return nil, resp, errNotModified
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, resp, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err = io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, resp, simplifyNetErr(err)
	}
	if int64(len(body)) > limit {
		return nil, resp, fmt.Errorf("内容过大（超过 %d MB）", limit>>20)
	}
	return body, resp, nil
}

func simplifyNetErr(err error) error {
	msg := err.Error()
	switch {
	case strings.Contains(msg, "Client.Timeout") || strings.Contains(msg, "deadline exceeded"):
		return errors.New("请求超时")
	case strings.Contains(msg, "no such host"):
		return errors.New("域名无法解析")
	case strings.Contains(msg, "connection refused"):
		return errors.New("连接被拒绝")
	case strings.Contains(msg, "certificate"):
		return errors.New("TLS 证书无效")
	}
	return err
}

// parsedFeed is the normalized result of fetching a feed document.
type parsedFeed struct {
	Title    string
	SiteURL  string
	Articles []store.RSSArticle
}

// parseFeed turns an RSS / Atom / JSON Feed document into articles. feedURL resolves relative links.
func parseFeed(body []byte, feedURL string) (*parsedFeed, error) {
	fp := gofeed.NewParser()
	feed, err := fp.Parse(bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("不是有效的 RSS / Atom 订阅: %w", err)
	}
	base, _ := url.Parse(feedURL)
	out := &parsedFeed{Title: strings.TrimSpace(feed.Title), SiteURL: absURL(base, feed.Link)}
	if out.SiteURL != "" {
		if b, err := url.Parse(out.SiteURL); err == nil {
			base = b
		}
	}
	for i, it := range feed.Items {
		if i >= maxItemsFetch {
			break
		}
		if a, ok := normalizeItem(it, base); ok {
			out.Articles = append(out.Articles, a)
		}
	}
	return out, nil
}

func normalizeItem(it *gofeed.Item, base *url.URL) (store.RSSArticle, bool) {
	link := absURL(base, strings.TrimSpace(it.Link))
	if link == "" && len(it.Links) > 0 {
		link = absURL(base, it.Links[0])
	}
	title := strings.TrimSpace(html.UnescapeString(stripTags(it.Title)))
	guid := strings.TrimSpace(it.GUID)
	if guid == "" {
		guid = link
	}
	if guid == "" && title != "" {
		pub := ""
		if it.PublishedParsed != nil {
			pub = it.PublishedParsed.Format(time.RFC3339)
		}
		guid = title + "|" + pub
	}
	if guid == "" {
		return store.RSSArticle{}, false
	}
	pageBase := base
	if link != "" {
		if u, err := url.Parse(link); err == nil {
			pageBase = u
		}
	}
	raw := it.Content
	if strings.TrimSpace(raw) == "" {
		raw = it.Description
	}
	content := sanitizeHTML(raw, pageBase)
	a := store.RSSArticle{
		GUID:    guid,
		URL:     link,
		Title:   title,
		Content: content,
		Summary: excerpt(content, 200),
	}
	if a.Title == "" {
		a.Title = excerpt(content, 60)
	}
	if a.Title == "" {
		a.Title = "(无标题)"
	}
	if it.PublishedParsed != nil {
		t := *it.PublishedParsed
		a.PublishedAt = &t
	} else if it.UpdatedParsed != nil {
		t := *it.UpdatedParsed
		a.PublishedAt = &t
	}
	if it.Author != nil {
		a.Author = strings.TrimSpace(it.Author.Name)
	} else if len(it.Authors) > 0 && it.Authors[0] != nil {
		a.Author = strings.TrimSpace(it.Authors[0].Name)
	}
	if a.Author == "" && it.DublinCoreExt != nil && len(it.DublinCoreExt.Creator) > 0 {
		a.Author = strings.TrimSpace(it.DublinCoreExt.Creator[0])
	}
	a.Author = clip(a.Author, 100)
	if it.Image != nil {
		a.Image = absURL(pageBase, it.Image.URL)
	}
	for _, enc := range it.Enclosures {
		if enc == nil || enc.URL == "" {
			continue
		}
		switch {
		case strings.HasPrefix(enc.Type, "audio/") && a.Audio == "":
			a.Audio = absURL(pageBase, enc.URL)
		case strings.HasPrefix(enc.Type, "image/") && a.Image == "":
			a.Image = absURL(pageBase, enc.URL)
		}
	}
	if a.Image == "" {
		a.Image = mediaImage(it.Extensions, pageBase)
	}
	if a.Image == "" && it.ITunesExt != nil && it.ITunesExt.Image != "" {
		a.Image = absURL(pageBase, it.ITunesExt.Image)
	}
	if a.Audio != "" && it.ITunesExt != nil {
		a.DurationS = parseDurationText(it.ITunesExt.Duration)
	}
	if a.Image == "" {
		a.Image = firstImage(content)
	}
	return a, true
}

// mediaImage reads media:thumbnail / media:content (Media RSS).
func mediaImage(exts ext.Extensions, base *url.URL) string {
	media, ok := exts["media"]
	if !ok {
		return ""
	}
	for _, name := range []string{"thumbnail", "content", "group"} {
		for _, e := range media[name] {
			if u := e.Attrs["url"]; u != "" && (name == "thumbnail" || e.Attrs["medium"] == "image" || strings.HasPrefix(e.Attrs["type"], "image/")) {
				return absURL(base, u)
			}
			for _, child := range e.Children["thumbnail"] {
				if u := child.Attrs["url"]; u != "" {
					return absURL(base, u)
				}
			}
		}
	}
	return ""
}

func absURL(base *url.URL, ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	u, err := url.Parse(ref)
	if err != nil {
		return ""
	}
	if base != nil {
		u = base.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

// discoverFeed finds the feed URLs a web page advertises with <link rel="alternate">.
func discoverFeed(body []byte, pageURL string) []string {
	base, _ := url.Parse(pageURL)
	doc, err := html.Parse(bytes.NewReader(body))
	if err != nil {
		return nil
	}
	var out []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && n.Data == "body" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "link" {
			var rel, typ, href string
			for _, a := range n.Attr {
				switch strings.ToLower(a.Key) {
				case "rel":
					rel = strings.ToLower(a.Val)
				case "type":
					typ = strings.ToLower(a.Val)
				case "href":
					href = a.Val
				}
			}
			if strings.Contains(rel, "alternate") && (strings.Contains(typ, "rss") || strings.Contains(typ, "atom") || strings.Contains(typ, "feed+json")) {
				if u := absURL(base, href); u != "" {
					out = append(out, u)
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return out
}

// looksLikeHTML reports whether body is a web page rather than a feed document.
func looksLikeHTML(body []byte, contentType string) bool {
	if strings.Contains(contentType, "html") && !strings.Contains(contentType, "xhtml+xml") {
		return true
	}
	head := strings.ToLower(string(body[:min(len(body), 1024)]))
	return strings.Contains(head, "<!doctype html") || strings.Contains(head, "<html")
}

const feedAccept = "application/rss+xml, application/atom+xml, application/feed+json, application/xml;q=0.9, text/xml;q=0.9, */*;q=0.5"

// resolveFeed fetches rawURL; when it is a web page, it follows the first advertised feed.
// It returns the feed URL actually used and its parsed content.
func resolveFeed(ctx context.Context, c *http.Client, rawURL string) (string, *parsedFeed, error) {
	u := strings.TrimSpace(rawURL)
	if !strings.Contains(u, "://") {
		u = "https://" + u
	}
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "https") || pu.Host == "" {
		return "", nil, errors.New("请输入 http(s) 开头的订阅地址或网站地址")
	}
	u = pu.String()
	body, resp, err := get(ctx, c, u, "", "", feedAccept, maxFeedBytes)
	if err != nil {
		return "", nil, err
	}
	final := resp.Request.URL.String()
	if looksLikeHTML(body, resp.Header.Get("Content-Type")) {
		cands := discoverFeed(body, final)
		if len(cands) == 0 {
			return "", nil, errors.New("这个网页没有声明 RSS / Atom 订阅地址，请直接填写订阅地址")
		}
		body, _, err = get(ctx, c, cands[0], "", "", feedAccept, maxFeedBytes)
		if err != nil {
			return "", nil, fmt.Errorf("读取 %s 失败: %w", cands[0], err)
		}
		u = cands[0]
	}
	pf, err := parseFeed(body, u)
	if err != nil {
		return "", nil, err
	}
	return u, pf, nil
}
