package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"golang.org/x/net/html"
	"golang.org/x/net/html/charset"
)

const metaMaxBytes = 1 << 20

var errPrivateTarget = errors.New("不允许访问内网地址")

// pageMeta is what a link preview needs; only portable fields (no local paths).
type pageMeta struct {
	Title       string
	SiteName    string
	Description string
	Cover       string
	Favicon     string
	Author      string
	VideoID     string
	DurationS   int
	Published   string
}

func (p pageMeta) metaMap() map[string]any {
	out := map[string]any{}
	set := func(k, v string) {
		if v = strings.TrimSpace(v); v != "" {
			out[k] = v
		}
	}
	set("site", p.SiteName)
	set("description", p.Description)
	set("cover", p.Cover)
	set("favicon", p.Favicon)
	set("author", p.Author)
	set("video_id", p.VideoID)
	set("published_at", p.Published)
	if p.DurationS > 0 {
		out["duration_s"] = p.DurationS
	}
	return out
}

func applyMeta(in *store.CollectItemInput, meta pageMeta) {
	if strings.TrimSpace(in.Title) == "" {
		in.Title = meta.Title
	}
	for k, v := range meta.metaMap() {
		if _, ok := in.Meta[k]; !ok {
			in.Meta[k] = v
		}
	}
	if in.Kind == store.CollectKindLink && in.Content == "" && meta.Description != "" {
		in.Content = clip(meta.Description, 600)
	}
}

func clip(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}

var (
	ytIDRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	bvRe       = regexp.MustCompile(`(?i)\b(BV[0-9A-Za-z]{10})\b`)
	audioExtRe = regexp.MustCompile(`(?i)\.(mp3|m4a|aac|ogg|opus|wav|flac)(\?.*)?$`)
	videoExtRe = regexp.MustCompile(`(?i)\.(mp4|webm|mov|m4v|mkv)(\?.*)?$`)
)

// VideoRef identifies a known video platform URL ("youtube:<id>" / "bilibili:<BV>").
func VideoRef(raw string) (platform, id string) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return "", ""
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	host = strings.TrimPrefix(host, "m.")
	switch {
	case host == "youtu.be":
		if v := strings.Split(strings.Trim(u.Path, "/"), "/")[0]; ytIDRe.MatchString(v) {
			return "youtube", v
		}
	case host == "youtube.com" || host == "youtube-nocookie.com" || host == "music.youtube.com":
		if v := u.Query().Get("v"); ytIDRe.MatchString(v) {
			return "youtube", v
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") && ytIDRe.MatchString(parts[1]) {
			return "youtube", parts[1]
		}
	case host == "bilibili.com" || host == "b23.tv" || strings.HasSuffix(host, ".bilibili.com"):
		if m := bvRe.FindStringSubmatch(u.Path); m != nil {
			return "bilibili", m[1]
		}
	}
	return "", ""
}

// DetectKind guesses the collect kind of a pasted URL (the user can change it).
func DetectKind(raw string) string {
	if p, _ := VideoRef(raw); p != "" {
		return store.CollectKindVideo
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return store.CollectKindLink
	}
	switch {
	case audioExtRe.MatchString(u.Path):
		return store.CollectKindAudio
	case videoExtRe.MatchString(u.Path):
		return store.CollectKindVideo
	}
	return store.CollectKindLink
}

func (m *Module) publicOnly() bool { return m.PublicOnly != nil && m.PublicOnly() }

// checkFetchable refuses non-http(s) URLs and, in server mode, hosts resolving to private addresses.
func (m *Module) checkFetchable(ctx context.Context, raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("只支持 http/https 链接")
	}
	if !m.publicOnly() {
		return nil
	}
	host := u.Hostname()
	if ip, err := netip.ParseAddr(host); err == nil {
		if httpx.BlockedIP(ip) {
			return errPrivateTarget
		}
		return nil
	}
	addrs, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return fmt.Errorf("无法解析域名: %w", err)
	}
	for _, a := range addrs {
		if httpx.BlockedIP(a) {
			return errPrivateTarget
		}
	}
	return nil
}

// client returns an HTTP client for raw: the reader's proxy-aware client when available; in server
// mode without a proxy the dialer refuses private addresses at connect time (also after redirects).
func (m *Module) client(ctx context.Context, raw string) *http.Client {
	if m.Pages != nil && !m.publicOnly() {
		return m.Pages.ClientFor(ctx, raw)
	}
	tr := &http.Transport{
		Proxy:                 nil,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}
	if m.publicOnly() {
		tr.DialContext = (&net.Dialer{Timeout: 8 * time.Second, Control: httpx.PublicOnlyControl(errPrivateTarget)}).DialContext
	}
	return &http.Client{Transport: tr, Timeout: 15 * time.Second}
}

// fetchMeta reads title / Open Graph / favicon from a page (first 1 MB), with oEmbed for YouTube.
func (m *Module) fetchMeta(ctx context.Context, raw string) (pageMeta, error) {
	var meta pageMeta
	if err := m.checkFetchable(ctx, raw); err != nil {
		return meta, err
	}
	platform, vid := VideoRef(raw)
	if platform != "" {
		meta.VideoID = platform + ":" + vid
	}
	if platform == "youtube" {
		meta.Cover = "https://i.ytimg.com/vi/" + vid + "/hqdefault.jpg"
		meta.SiteName = "YouTube"
		if t, a := m.youtubeOEmbed(ctx, vid); t != "" {
			meta.Title, meta.Author = t, a
			return meta, nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return meta, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Dashbord/1.0; +collect)")
	req.Header.Set("Accept", "text/html,application/xhtml+xml;q=0.9,*/*;q=0.5")
	resp, err := m.client(ctx, raw).Do(req)
	if err != nil {
		return meta, fmt.Errorf("抓取失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return meta, fmt.Errorf("抓取失败: HTTP %d", resp.StatusCode)
	}
	ct := resp.Header.Get("Content-Type")
	if ct != "" && !strings.Contains(ct, "html") && !strings.Contains(ct, "xml") {
		return meta, nil // not a page (audio / pdf …): keep defaults
	}
	r, err := charset.NewReader(io.LimitReader(resp.Body, metaMaxBytes), ct)
	if err != nil {
		r = io.LimitReader(resp.Body, metaMaxBytes)
	}
	parsePageMeta(r, resp.Request.URL, &meta)
	if meta.Favicon == "" {
		meta.Favicon = resp.Request.URL.Scheme + "://" + resp.Request.URL.Host + "/favicon.ico"
	}
	return meta, nil
}

func parsePageMeta(r io.Reader, base *url.URL, meta *pageMeta) {
	z := html.NewTokenizer(r)
	inTitle := false
	var title strings.Builder
	abs := func(v string) string {
		if v == "" {
			return ""
		}
		if u, err := base.Parse(strings.TrimSpace(v)); err == nil && (u.Scheme == "http" || u.Scheme == "https") {
			return u.String()
		}
		return ""
	}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			goto done
		case html.StartTagToken, html.SelfClosingTagToken:
			name, hasAttr := z.TagName()
			tag := string(name)
			if tag == "body" {
				goto done
			}
			attrs := map[string]string{}
			for hasAttr {
				var k, v []byte
				k, v, hasAttr = z.TagAttr()
				attrs[strings.ToLower(string(k))] = string(v)
			}
			switch tag {
			case "title":
				inTitle = tt == html.StartTagToken
			case "meta":
				key := strings.ToLower(attrs["property"])
				if key == "" {
					key = strings.ToLower(attrs["name"])
				}
				val := strings.TrimSpace(attrs["content"])
				if val == "" {
					continue
				}
				switch key {
				case "og:title", "twitter:title":
					if meta.Title == "" {
						meta.Title = val
					}
				case "og:site_name", "application-name":
					if meta.SiteName == "" {
						meta.SiteName = val
					}
				case "og:description", "description", "twitter:description":
					if meta.Description == "" {
						meta.Description = val
					}
				case "og:image", "og:image:url", "twitter:image":
					if meta.Cover == "" {
						meta.Cover = abs(val)
					}
				case "author", "article:author":
					if meta.Author == "" && !strings.HasPrefix(val, "http") {
						meta.Author = val
					}
				case "article:published_time", "og:video:release_date":
					if meta.Published == "" {
						meta.Published = val
					}
				case "og:video:duration", "video:duration", "duration":
					var d int
					if _, err := fmt.Sscanf(val, "%d", &d); err == nil && d > 0 {
						meta.DurationS = d
					}
				}
			case "link":
				rel := strings.ToLower(attrs["rel"])
				if (rel == "icon" || rel == "shortcut icon" || rel == "apple-touch-icon") && meta.Favicon == "" {
					meta.Favicon = abs(attrs["href"])
				}
			}
		case html.TextToken:
			if inTitle {
				title.Write(z.Text())
			}
		case html.EndTagToken:
			if name, _ := z.TagName(); string(name) == "title" {
				inTitle = false
			}
		}
	}
done:
	if meta.Title == "" {
		meta.Title = strings.Join(strings.Fields(title.String()), " ")
	}
	meta.Title = clip(meta.Title, 300)
	meta.Description = clip(meta.Description, 600)
}

func (m *Module) youtubeOEmbed(ctx context.Context, vid string) (title, author string) {
	u := "https://www.youtube.com/oembed?format=json&url=" + url.QueryEscape("https://www.youtube.com/watch?v="+vid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", ""
	}
	resp, err := m.client(ctx, u).Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return "", ""
	}
	var doc struct {
		Title      string `json:"title"`
		AuthorName string `json:"author_name"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&doc) == nil {
		return doc.Title, doc.AuthorName
	}
	return "", ""
}
