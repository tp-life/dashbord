package rss

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Bilibili support for the video workbench (docs/plans/clipper.md §3.4-1): BV links, b23.tv short
// links, metadata from the public view API and open CC subtitles from the player API. Subtitles
// that need a logged-in session (most AI subtitles) come from the browser extension instead
// (POST /api/rss/articles/{id}/video/subtitles), or from yt-dlp when it is installed.

var (
	bvIDRe = regexp.MustCompile(`^BV[0-9A-Za-z]{10}$`)
	// bilibiliAPI is the API origin (a variable so tests can point it at a local server).
	bilibiliAPI = "https://api.bilibili.com"
)

const biliUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/130.0 Safari/537.36"

// parseBilibiliURL recognizes bilibili.com/video/BV… (any subdomain); the ?p= page is kept.
func parseBilibiliURL(u *url.URL, host string) *VideoRef {
	if host != "bilibili.com" && !strings.HasSuffix(host, ".bilibili.com") {
		return nil
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "video" || !bvIDRe.MatchString(parts[1]) {
		return nil
	}
	canon := "https://www.bilibili.com/video/" + parts[1] + "/"
	if p, err := strconv.Atoi(u.Query().Get("p")); err == nil && p > 1 {
		canon += "?p=" + strconv.Itoa(p)
	}
	return &VideoRef{Platform: "bilibili", VideoID: parts[1], URL: canon}
}

// isShortVideoLink reports whether raw is a b23.tv short link (resolved by following its redirect).
func isShortVideoLink(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	return err == nil && strings.EqualFold(strings.TrimPrefix(u.Hostname(), "www."), "b23.tv")
}

// resolveVideoURL parses a video link, resolving b23.tv short links by reading (not following
// automatically) up to three redirects.
func (m *Module) resolveVideoURL(ctx context.Context, raw string) (*VideoRef, error) {
	raw = strings.TrimSpace(raw)
	for i := 0; i < 3 && isShortVideoLink(raw); i++ {
		next, err := m.redirectTarget(ctx, raw)
		if err != nil {
			return nil, fmt.Errorf("解析 b23.tv 短链失败: %w", err)
		}
		raw = next
	}
	return ParseVideoURL(raw)
}

func (m *Module) redirectTarget(ctx context.Context, raw string) (string, error) {
	base := m.ClientFor(ctx, raw)
	c := *base
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", biliUA)
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	resp.Body.Close()
	loc := resp.Header.Get("Location")
	if loc == "" {
		return "", errors.New("短链没有跳转地址")
	}
	ref, err := resp.Request.URL.Parse(loc)
	if err != nil {
		return "", err
	}
	return ref.String(), nil
}

// biliGet fetches a bilibili API URL and decodes {code, message, data} into data.
func (m *Module) biliGet(ctx context.Context, rawURL string, data any) error {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", biliUA)
	req.Header.Set("Referer", "https://www.bilibili.com/")
	resp, err := m.ClientFor(ctx, rawURL).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("B 站接口返回 HTTP %d", resp.StatusCode)
	}
	var env struct {
		Code    int             `json:"code"`
		Message string          `json:"message"`
		Data    json.RawMessage `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&env); err != nil {
		return fmt.Errorf("B 站接口返回格式错误: %w", err)
	}
	if env.Code != 0 {
		return fmt.Errorf("B 站接口错误 %d: %s", env.Code, env.Message)
	}
	if data == nil {
		return nil
	}
	return json.Unmarshal(env.Data, data)
}

type biliView struct {
	BVID     string `json:"bvid"`
	AID      int64  `json:"aid"`
	CID      int64  `json:"cid"`
	Title    string `json:"title"`
	Pic      string `json:"pic"`
	Duration int    `json:"duration"`
	Owner    struct {
		Name string `json:"name"`
	} `json:"owner"`
	Pages []struct {
		CID      int64  `json:"cid"`
		Page     int    `json:"page"`
		Part     string `json:"part"`
		Duration int    `json:"duration"`
	} `json:"pages"`
}

func (m *Module) fetchBilibiliView(ctx context.Context, bvid string) (*biliView, error) {
	var v biliView
	if err := m.biliGet(ctx, bilibiliAPI+"/x/web-interface/view?bvid="+url.QueryEscape(bvid), &v); err != nil {
		return nil, err
	}
	if strings.HasPrefix(v.Pic, "//") {
		v.Pic = "https:" + v.Pic
	}
	v.Pic = strings.Replace(v.Pic, "http://", "https://", 1)
	return &v, nil
}

// pageOf returns the ?p= page of a bilibili URL (1 when absent).
func pageOf(rawURL string) int {
	if u, err := url.Parse(rawURL); err == nil {
		if p, err := strconv.Atoi(u.Query().Get("p")); err == nil && p > 0 {
			return p
		}
	}
	return 1
}

// cidFor picks the part (分 P) a URL points at.
func (v *biliView) cidFor(page int) (cid int64, title string, dur int) {
	for _, p := range v.Pages {
		if p.Page == page {
			t := v.Title
			if len(v.Pages) > 1 && p.Part != "" {
				t += " · P" + strconv.Itoa(p.Page) + " " + p.Part
			}
			return p.CID, t, p.Duration
		}
	}
	return v.CID, v.Title, v.Duration
}

// subtitleLangRank orders bilibili subtitle tracks: human Chinese first, then AI Chinese, then the
// rest in the order given.
func subtitleLangRank(lan string) int {
	switch l := strings.ToLower(lan); {
	case l == "zh-cn" || l == "zh-hans" || l == "zh":
		return 0
	case strings.HasPrefix(l, "zh"):
		return 1
	case l == "ai-zh":
		return 2
	case strings.HasPrefix(l, "ai-"):
		return 4
	default:
		return 3
	}
}

// fetchBilibiliSubtitles reads the open CC subtitles of a video (part chosen by ?p=).
func (m *Module) fetchBilibiliSubtitles(ctx context.Context, bvid, pageURL string) ([]SubtitleSegment, string, error) {
	v, err := m.fetchBilibiliView(ctx, bvid)
	if err != nil {
		return nil, "", err
	}
	cid, _, _ := v.cidFor(pageOf(pageURL))
	var player struct {
		Subtitle struct {
			Subtitles []struct {
				Lan         string `json:"lan"`
				SubtitleURL string `json:"subtitle_url"`
			} `json:"subtitles"`
		} `json:"subtitle"`
	}
	q := url.Values{"bvid": {bvid}, "cid": {strconv.FormatInt(cid, 10)}}
	if err := m.biliGet(ctx, bilibiliAPI+"/x/player/v2?"+q.Encode(), &player); err != nil {
		return nil, "", err
	}
	best := -1
	for i, s := range player.Subtitle.Subtitles {
		if s.SubtitleURL == "" {
			continue
		}
		if best < 0 || subtitleLangRank(s.Lan) < subtitleLangRank(player.Subtitle.Subtitles[best].Lan) {
			best = i
		}
	}
	if best < 0 {
		return nil, "", nil
	}
	track := player.Subtitle.Subtitles[best]
	src := track.SubtitleURL
	if strings.HasPrefix(src, "//") {
		src = "https:" + src
	}
	segs, err := m.fetchBilibiliSubtitleBody(ctx, src)
	return segs, strings.TrimPrefix(track.Lan, "ai-"), err
}

func (m *Module) fetchBilibiliSubtitleBody(ctx context.Context, src string) ([]SubtitleSegment, error) {
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodGet, src, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", biliUA)
	req.Header.Set("Referer", "https://www.bilibili.com/")
	resp, err := m.ClientFor(ctx, src).Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("下载 B 站字幕失败（HTTP %d）", resp.StatusCode)
	}
	var body struct {
		Body []struct {
			From    float64 `json:"from"`
			To      float64 `json:"to"`
			Content string  `json:"content"`
		} `json:"body"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(&body); err != nil {
		return nil, fmt.Errorf("B 站字幕格式错误: %w", err)
	}
	segs := make([]SubtitleSegment, 0, len(body.Body))
	for _, b := range body.Body {
		segs = append(segs, SubtitleSegment{Start: b.From, End: b.To, Text: b.Content})
	}
	return NormalizeSegments(segs), nil
}

// maxSegments bounds subtitles accepted from clients (about 20 hours of speech).
const maxSegments = 20000

// NormalizeSegments cleans client- or API-provided subtitles: trims text, drops empty or
// non-finite cues, sorts by start time and fixes missing ends. It never invents timestamps.
func NormalizeSegments(in []SubtitleSegment) []SubtitleSegment {
	out := make([]SubtitleSegment, 0, len(in))
	for _, s := range in {
		s.Text = strings.TrimSpace(vttTagRe.ReplaceAllString(strings.ReplaceAll(s.Text, "\n", " "), ""))
		if s.Text == "" || s.Start < 0 || s.Start != s.Start || s.End != s.End || s.Start > 1e6 {
			continue
		}
		if len([]rune(s.Text)) > 2000 {
			s.Text = string([]rune(s.Text)[:2000])
		}
		out = append(out, s)
		if len(out) >= maxSegments {
			break
		}
	}
	for i := 1; i < len(out); i++ { // insertion sort: input is almost always already ordered
		for j := i; j > 0 && out[j].Start < out[j-1].Start; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	for i := range out {
		if out[i].End <= out[i].Start {
			if i+1 < len(out) && out[i+1].Start > out[i].Start {
				out[i].End = out[i+1].Start
			} else {
				out[i].End = out[i].Start + 2
			}
		}
	}
	return out
}
