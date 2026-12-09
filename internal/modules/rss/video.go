package rss

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// VideoRef identifies a parsed video link.
type VideoRef struct {
	Platform string `json:"platform"` // youtube | bilibili
	VideoID  string `json:"video_id"` // YT 11-char ID or Bilibili BV...
	URL      string `json:"url"`
}

// SubtitleSegment is one normalized timestamped subtitle segment.
type SubtitleSegment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// VideoChapter is one timestamped chapter in the AI video summary.
type VideoChapter struct {
	TimeS   int      `json:"time_s"`
	TimeStr string   `json:"time_str"`
	Title   string   `json:"title"`
	Points  []string `json:"points"`
}

// VideoSummary is the structured AI summary cached per (video, lang, model).
type VideoSummary struct {
	OneLiner      string         `json:"one_liner"`
	Audience      string         `json:"audience"`
	WorthWatching string         `json:"worth_watching"`
	Chapters      []VideoChapter `json:"chapters"`
	KeyPoints     []string       `json:"key_points"`
	Glossary      []struct {
		Term    string `json:"term"`
		Explain string `json:"explain"`
	} `json:"glossary"`
	Model string `json:"model,omitempty"`
}

var (
	ytIDRe         = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
	biliBVRe       = regexp.MustCompile(`BV[0-9A-Za-z]{10}`)
	ytCanonicalRe  = regexp.MustCompile(`rel=["']canonical["'][^>]*href=["']https?://(?:www\.)?youtube\.com/channel/(UC[A-Za-z0-9_-]{22})`)
	ytRSSLinkRe    = regexp.MustCompile(`youtube\.com/feeds/videos\.xml\?channel_id=(UC[A-Za-z0-9_-]{22})`)
	ytExternalIDRe = regexp.MustCompile(`"externalId"\s*:\s*"(UC[A-Za-z0-9_-]{22})"`)
	ytBrowseIDRe   = regexp.MustCompile(`"browseId"\s*:\s*"(UC[A-Za-z0-9_-]{22})"`)
	ytChanIDRe     = regexp.MustCompile(`"channelId"\s*:\s*"(UC[A-Za-z0-9_-]{22})"`)
	ytChanURLRe    = regexp.MustCompile(`youtube\.com/channel/(UC[A-Za-z0-9_-]{22})`)
	biliMidRe      = regexp.MustCompile(`(?:space\.bilibili\.com/|m\.bilibili\.com/space/)(\d+)`)
	vttTimeRe    = regexp.MustCompile(`(\d{1,2}:)?(\d{2}):(\d{2})[.,](\d{3})\s*-->\s*(\d{1,2}:)?(\d{2}):(\d{2})[.,](\d{3})`)
	vttTagRe     = regexp.MustCompile(`<[^>]+>`)
)

// ParseVideoURL parses YouTube and Bilibili video URLs (use ExpandShortVideoURL first for b23.tv).
func ParseVideoURL(raw string) (*VideoRef, error) {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil, errors.New("无效的视频链接")
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	host = strings.TrimPrefix(host, "m.")

	switch {
	case host == "youtu.be":
		id := strings.Trim(u.Path, "/")
		if idx := strings.IndexByte(id, '/'); idx >= 0 {
			id = id[:idx]
		}
		if ytIDRe.MatchString(id) {
			return &VideoRef{Platform: "youtube", VideoID: id, URL: "https://www.youtube.com/watch?v=" + id}, nil
		}
	case host == "youtube.com" || host == "youtube-nocookie.com":
		if v := u.Query().Get("v"); ytIDRe.MatchString(v) {
			return &VideoRef{Platform: "youtube", VideoID: v, URL: "https://www.youtube.com/watch?v=" + v}, nil
		}
		parts := strings.Split(strings.Trim(u.Path, "/"), "/")
		if len(parts) >= 2 && (parts[0] == "shorts" || parts[0] == "embed" || parts[0] == "live") && ytIDRe.MatchString(parts[1]) {
			return &VideoRef{Platform: "youtube", VideoID: parts[1], URL: "https://www.youtube.com/watch?v=" + parts[1]}, nil
		}
	case strings.HasSuffix(host, "bilibili.com"):
		if m := biliBVRe.FindString(u.Path); m != "" {
			return &VideoRef{Platform: "bilibili", VideoID: m, URL: "https://www.bilibili.com/video/" + m}, nil
		}
	}
	return nil, errors.New("暂仅支持 YouTube 与 Bilibili 视频链接")
}

// ExpandShortVideoURL resolves b23.tv short URLs via HTTP redirect.
func ExpandShortVideoURL(ctx context.Context, client *http.Client, raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	if !strings.EqualFold(u.Hostname(), "b23.tv") {
		return raw
	}
	if client == nil {
		client = &http.Client{Timeout: 8 * time.Second}
	}
	c := *client
	c.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return raw
	}
	resp, err := c.Do(req)
	if err != nil {
		return raw
	}
	_ = resp.Body.Close()
	if loc := resp.Header.Get("Location"); loc != "" {
		return loc
	}
	return raw
}

// ParseVTT parses WebVTT subtitles into normalized segments and removes overlapping duplicates.
func ParseVTT(raw string) []SubtitleSegment {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	var segs []SubtitleSegment
	for i := 0; i < len(lines); i++ {
		m := vttTimeRe.FindStringSubmatch(lines[i])
		if m == nil {
			continue
		}
		start := parseVTTStamp(m[1], m[2], m[3], m[4])
		end := parseVTTStamp(m[5], m[6], m[7], m[8])
		var textLines []string
		for i++; i < len(lines) && strings.TrimSpace(lines[i]) != ""; i++ {
			clean := strings.TrimSpace(vttTagRe.ReplaceAllString(lines[i], ""))
			if clean != "" {
				textLines = append(textLines, clean)
			}
		}
		txt := strings.TrimSpace(strings.Join(textLines, " "))
		if txt == "" {
			continue
		}
		if len(segs) > 0 && segs[len(segs)-1].Text == txt {
			segs[len(segs)-1].End = end
			continue
		}
		segs = append(segs, SubtitleSegment{Start: start, End: end, Text: txt})
	}
	return MergeShortSegments(segs, 1.5, 24)
}

func parseVTTStamp(hStr, mStr, sStr, msStr string) float64 {
	h := 0
	if hStr != "" {
		h, _ = strconv.Atoi(strings.TrimSuffix(hStr, ":"))
	}
	mn, _ := strconv.Atoi(mStr)
	sc, _ := strconv.Atoi(sStr)
	ms, _ := strconv.Atoi(msStr)
	return float64(h*3600+mn*60+sc) + float64(ms)/1000.0
}

// ParseBilibiliSubJSON parses Bilibili's {"body":[{"from":0.5,"to":2.1,"content":"..."}]} format.
func ParseBilibiliSubJSON(raw []byte) ([]SubtitleSegment, error) {
	var doc struct {
		Body []struct {
			From    float64 `json:"from"`
			To      float64 `json:"to"`
			Content string  `json:"content"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	segs := make([]SubtitleSegment, 0, len(doc.Body))
	for _, b := range doc.Body {
		t := strings.TrimSpace(b.Content)
		if t != "" {
			segs = append(segs, SubtitleSegment{Start: b.From, End: b.To, Text: t})
		}
	}
	return MergeShortSegments(segs, 1.5, 24), nil
}

// MergeShortSegments merges consecutive short cues separated by <= maxGapSec until reaching minChars.
func MergeShortSegments(segs []SubtitleSegment, maxGapSec float64, minChars int) []SubtitleSegment {
	if len(segs) <= 1 {
		return segs
	}
	var out []SubtitleSegment
	cur := segs[0]
	for i := 1; i < len(segs); i++ {
		next := segs[i]
		gap := next.Start - cur.End
		if len([]rune(cur.Text)) < minChars && gap <= maxGapSec && !endsSentence(cur.Text) {
			cur.Text = strings.TrimSpace(cur.Text + " " + next.Text)
			cur.End = next.End
		} else {
			out = append(out, cur)
			cur = next
		}
	}
	out = append(out, cur)
	return out
}

func endsSentence(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	r := []rune(s)
	last := r[len(r)-1]
	return last == '.' || last == '!' || last == '?' || last == '。' || last == '！' || last == '？'
}

// ChunkTranscript splits long subtitle streams on sentence boundaries around maxChars (~8k tokens ≈ 20k chars)
// while keeping exact segment timestamps intact.
func ChunkTranscript(segs []SubtitleSegment, maxChars int) [][]SubtitleSegment {
	if maxChars <= 0 {
		maxChars = 20000
	}
	if len(segs) == 0 {
		return nil
	}
	var chunks [][]SubtitleSegment
	var cur []SubtitleSegment
	curLen := 0
	for _, s := range segs {
		lineLen := len(s.Text) + 12
		if len(cur) > 0 && curLen+lineLen > maxChars {
			chunks = append(chunks, cur)
			cur = nil
			curLen = 0
		}
		cur = append(cur, s)
		curLen += lineLen
	}
	if len(cur) > 0 {
		chunks = append(chunks, cur)
	}
	return chunks
}

func FormatTimestamp(sec float64) string {
	s := int(sec)
	if s < 0 {
		s = 0
	}
	h := s / 3600
	m := (s % 3600) / 60
	sc := s % 60
	if h > 0 {
		return fmt.Sprintf("%02d:%02d:%02d", h, m, sc)
	}
	return fmt.Sprintf("%02d:%02d", m, sc)
}

func formatTranscriptLines(segs []SubtitleSegment) string {
	var sb strings.Builder
	for _, s := range segs {
		sb.WriteString(fmt.Sprintf("[%s] %s\n", FormatTimestamp(s.Start), s.Text))
	}
	return sb.String()
}

// ResolveYtDlp resolves the yt-dlp binary path from machine-local setting or PATH.
func ResolveYtDlp(localPath string) (string, error) {
	if p := strings.TrimSpace(localPath); p != "" {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
		return "", fmt.Errorf("配置的 yt-dlp 路径无效: %s", p)
	}
	if p, err := exec.LookPath("yt-dlp"); err == nil {
		return p, nil
	}
	return "", errors.New("未找到 yt-dlp，请先安装（如 brew install yt-dlp / pip install yt-dlp）或在阅读设置中配置路径")
}

// ---------------------------------------------------------------- HTTP Routes

func (m *Module) mountVideo(r chi.Router) {
	r.Get("/rss/video/search", m.handleVideoSearch)
	r.Post("/rss/video/paste", m.handlePasteVideo)
	r.Get("/rss/articles/{id}/video/subtitles", m.handleVideoSubtitles)
	r.Post("/rss/articles/{id}/video/summary", m.handleVideoSummary)
	r.Get("/rss/video/ytdlp", m.handleYtDlpStatus)
	r.Put("/rss/video/local-settings", m.handleSaveLocalSettings)
	r.Post("/rss/video/ytdlp/update", m.handleYtDlpUpdate)
}

func (m *Module) handlePasteVideo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		URL       string `json:"url"`
		Title     string `json:"title"`
		Author    string `json:"author"`
		Thumbnail string `json:"thumbnail"`
		DurationS int    `json:"duration_s"`
	}
	if err := decode(w, r, &body); err != nil || strings.TrimSpace(body.URL) == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请粘贴有效的视频链接"))
		return
	}
	expanded := ExpandShortVideoURL(r.Context(), m.client, body.URL)
	ref, err := ParseVideoURL(expanded)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	title := strings.TrimSpace(body.Title)
	author := strings.TrimSpace(body.Author)
	thumb := normalizeMediaURL(body.Thumbnail)
	dur := body.DurationS
	if ref.Platform == "youtube" {
		if thumb == "" {
			thumb = fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", ref.VideoID)
		}
		if title == "" || author == "" {
			if t, a := m.fetchYouTubeOEmbed(r.Context(), ref.URL); t != "" {
				if title == "" {
					title = t
				}
				if author == "" {
					author = a
				}
			}
		}
	} else if ref.Platform == "bilibili" {
		if title == "" || author == "" || thumb == "" || dur <= 0 {
			if t, a, pic, d := m.fetchBilibiliMeta(r.Context(), ref.VideoID); t != "" {
				if title == "" {
					title = t
				}
				if author == "" {
					author = a
				}
				if thumb == "" {
					thumb = normalizeMediaURL(pic)
				}
				if dur <= 0 {
					dur = d
				}
			}
		}
	}
	if title == "" {
		title = fmt.Sprintf("[%s] %s", strings.ToUpper(ref.Platform), ref.VideoID)
	}
	art, err := m.st.UpsertPastedVideo(ref.Platform, ref.VideoID, ref.URL, title, author, thumb, dur)
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	m.changed("添加视频笔记: " + art.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"article": art})
}

func (m *Module) fetchYouTubeOEmbed(ctx context.Context, videoURL string) (title, author string) {
	u := "https://www.youtube.com/oembed?format=json&url=" + url.QueryEscape(videoURL)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", ""
	}
	resp, err := m.httpClientFor(ctx, true).Do(req)
	if err != nil || resp.StatusCode >= 400 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return "", ""
	}
	defer resp.Body.Close()
	var doc struct {
		Title      string `json:"title"`
		AuthorName string `json:"author_name"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&doc) == nil {
		return doc.Title, doc.AuthorName
	}
	return "", ""
}

func (m *Module) fetchBilibiliMeta(ctx context.Context, bvid string) (title, author, pic string, duration int) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.bilibili.com/x/web-interface/view?bvid="+url.QueryEscape(bvid), nil)
	if err != nil {
		return
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Dashbord/1.0)")
	resp, err := m.client.Do(req)
	if err != nil || resp.StatusCode >= 400 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return
	}
	defer resp.Body.Close()
	var doc struct {
		Data struct {
			Title    string `json:"title"`
			Pic      string `json:"pic"`
			Duration int    `json:"duration"`
			Owner    struct {
				Name string `json:"name"`
			} `json:"owner"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&doc) == nil {
		return doc.Data.Title, doc.Data.Owner.Name, doc.Data.Pic, doc.Data.Duration
	}
	return
}

// detectFeedKind inspects a raw subscription URL and infers whether it is a YouTube channel,
// Bilibili UP space, generic RSS feed, or a single video URL that should be added via video paste.
func detectFeedKind(rawURL string) (kind string, isSingleVideo bool) {
	uStr := strings.TrimSpace(rawURL)
	if uStr == "" {
		return store.FeedKindRSS, false
	}
	if !strings.Contains(uStr, "://") {
		uStr = "https://" + uStr
	}
	if _, err := ParseVideoURL(uStr); err == nil {
		return "", true
	}
	u, err := url.Parse(uStr)
	if err != nil || u.Host == "" {
		return store.FeedKindRSS, false
	}
	host := strings.ToLower(strings.TrimPrefix(u.Hostname(), "www."))
	host = strings.TrimPrefix(host, "m.")
	switch {
	case host == "youtube.com" || host == "youtube-nocookie.com":
		return store.FeedKindYouTube, false
	case (host == "space.bilibili.com" || host == "bilibili.com") && biliMidRe.MatchString(uStr):
		return store.FeedKindBilibili, false
	case host == "b23.tv":
		return "", true
	default:
		return store.FeedKindRSS, false
	}
}

// extractYouTubeChannelID finds the channel's own UC... identifier from a YouTube channel page HTML.
func extractYouTubeChannelID(html string) string {
	for _, re := range []*regexp.Regexp{ytCanonicalRe, ytRSSLinkRe, ytExternalIDRe, ytBrowseIDRe, ytChanIDRe} {
		if m := re.FindStringSubmatch(html); len(m) == 2 {
			return m[1]
		}
	}
	return ""
}

// resolveYouTubeChannelFeed converts a YouTube channel/playlist URL (@handle, /channel/UC..., /c/..., /user/..., /playlist?list=...) to its official Atom feed.
func (m *Module) resolveYouTubeChannelFeed(ctx context.Context, rawURL string) (string, error) {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" {
		return "", errors.New("请输入有效的 YouTube 频道地址")
	}
	if !strings.Contains(rawURL, "://") {
		rawURL = "https://" + rawURL
	}
	if strings.Contains(rawURL, "youtube.com/feeds/videos.xml") {
		return rawURL, nil
	}
	if m := ytChanURLRe.FindStringSubmatch(rawURL); len(m) == 2 {
		return "https://www.youtube.com/feeds/videos.xml?channel_id=" + m[1], nil
	}
	if u, err := url.Parse(rawURL); err == nil {
		if listID := strings.TrimSpace(u.Query().Get("list")); listID != "" && strings.HasPrefix(u.Path, "/playlist") {
			return "https://www.youtube.com/feeds/videos.xml?playlist_id=" + url.QueryEscape(listID), nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Cookie", "CONSENT=PENDING+987; SOCS=CAI")
	resp, err := m.httpClientFor(ctx, true).Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if chanID := extractYouTubeChannelID(string(body)); chanID != "" {
		return "https://www.youtube.com/feeds/videos.xml?channel_id=" + chanID, nil
	}
	return "", errors.New("无法从页面解析 YouTube channel_id，请直接填入频道 /channel/UC... 地址或 feeds/videos.xml 地址")
}

// enrichVideoArticles tags parsed YouTube / Bilibili articles with media_kind="video" and video_id.
func enrichVideoArticles(arts []store.RSSArticle) {
	for i := range arts {
		if ref, err := ParseVideoURL(arts[i].URL); err == nil {
			arts[i].MediaKind = "video"
			arts[i].VideoID = ref.Platform + ":" + ref.VideoID
			if arts[i].Image == "" && ref.Platform == "youtube" {
				arts[i].Image = fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", ref.VideoID)
			}
		}
	}
}

func (m *Module) loadOrFetchSubtitles(ctx context.Context, art *store.RSSArticle, force bool) ([]SubtitleSegment, string, string, error) {
	vidKey := art.VideoID
	if vidKey == "" {
		if ref, err := ParseVideoURL(art.URL); err == nil {
			vidKey = ref.Platform + ":" + ref.VideoID
		}
	}
	if vidKey == "" {
		return nil, "", "error", errors.New("非视频条目")
	}
	if !force {
		if cached, err := m.st.GetVideoSubtitleCache(vidKey); err == nil {
			if cached.Status == "none" {
				return nil, "", "none", nil
			}
			if len(cached.SegmentsGz) > 0 {
				if segs, err := decompressSegments(cached.SegmentsGz); err == nil {
					return segs, cached.Lang, "ok", nil
				}
			}
		}
	}

	parts := strings.SplitN(vidKey, ":", 2)
	if len(parts) != 2 {
		return nil, "", "error", errors.New("无效的 video_id")
	}
	platform, vid := parts[0], parts[1]

	var segs []SubtitleSegment
	var lang string
	var err error
	if platform == "youtube" {
		segs, lang, err = m.fetchYouTubeSubtitles(ctx, vid)
	} else if platform == "bilibili" {
		segs, lang, err = m.fetchBilibiliSubtitles(ctx, vid)
	} else {
		return nil, "", "error", errors.New("不支持的视频平台")
	}
	if err != nil {
		return nil, "", "error", err
	}
	if len(segs) == 0 {
		_ = m.st.SaveVideoSubtitleCache(store.VideoSubtitleCache{VideoKey: vidKey, Status: "none"})
		return nil, "", "none", nil
	}
	if gz, cerr := compressSegments(segs); cerr == nil {
		_ = m.st.SaveVideoSubtitleCache(store.VideoSubtitleCache{VideoKey: vidKey, Lang: lang, SegmentsGz: gz, Status: "ok"})
	}
	return segs, lang, "ok", nil
}

func (m *Module) fetchYouTubeSubtitles(ctx context.Context, ytID string) ([]SubtitleSegment, string, error) {
	loc, _ := m.st.GetRSSLocalSettings()
	bin, err := ResolveYtDlp(loc.YtDlpPath)
	if err != nil {
		return nil, "", err
	}
	cfg := m.settings()
	langs := cfg.SubtitleLangs
	if strings.TrimSpace(langs) == "" {
		langs = "zh.*,en.*"
	}
	tmpDir, err := os.MkdirTemp("", "dashbord-yt-*")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmpDir)

	tctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	args := []string{
		"--skip-download",
		"--write-subs",
		"--write-auto-subs",
		"--sub-langs", langs,
		"--sub-format", "vtt",
		"-o", filepath.Join(tmpDir, "sub.%(ext)s"),
	}
	if _, pStr := m.proxyURL(ctx); pStr != "" {
		args = append(args, "--proxy", pStr)
	}
	args = append(args, "https://www.youtube.com/watch?v="+ytID)
	cmd := exec.CommandContext(tctx, bin, args...)
	out, runErr := cmd.CombinedOutput()
	if errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return nil, "", errors.New("yt-dlp 获取字幕超时")
	}
	matches, _ := filepath.Glob(filepath.Join(tmpDir, "*.vtt"))
	if len(matches) == 0 {
		if runErr != nil {
			return nil, "", fmt.Errorf("未获取到字幕（yt-dlp: %s）", strings.TrimSpace(string(out)))
		}
		return nil, "", nil
	}
	// Prefer Chinese subtitle if multiple VTTs downloaded
	chosen := matches[0]
	for _, p := range matches {
		if strings.Contains(filepath.Base(p), ".zh") {
			chosen = p
			break
		}
	}
	raw, err := os.ReadFile(chosen)
	if err != nil {
		return nil, "", err
	}
	base := filepath.Base(chosen)
	lang := "en"
	if segParts := strings.Split(base, "."); len(segParts) >= 3 {
		lang = segParts[len(segParts)-2]
	}
	return ParseVTT(string(raw)), lang, nil
}

func (m *Module) fetchBilibiliSubtitles(ctx context.Context, bvid string) ([]SubtitleSegment, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.bilibili.com/x/web-interface/view?bvid="+url.QueryEscape(bvid), nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; Dashbord/1.0)")
	resp, err := m.client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	var view struct {
		Data struct {
			Subtitle struct {
				List []struct {
					Lan         string `json:"lan"`
					SubtitleURL string `json:"subtitle_url"`
				} `json:"list"`
			} `json:"subtitle"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&view); err != nil {
		return nil, "", err
	}
	if len(view.Data.Subtitle.List) == 0 {
		return nil, "", nil
	}
	sub := view.Data.Subtitle.List[0]
	subURL := sub.SubtitleURL
	if strings.HasPrefix(subURL, "//") {
		subURL = "https:" + subURL
	}
	if subURL == "" {
		return nil, "", nil
	}
	sreq, err := http.NewRequestWithContext(ctx, http.MethodGet, subURL, nil)
	if err != nil {
		return nil, "", err
	}
	sresp, err := m.client.Do(sreq)
	if err != nil {
		return nil, "", err
	}
	defer sresp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(sresp.Body, 4<<20))
	if err != nil {
		return nil, "", err
	}
	segs, err := ParseBilibiliSubJSON(raw)
	return segs, sub.Lan, err
}

func (m *Module) handleVideoSubtitles(w http.ResponseWriter, r *http.Request) {
	art, err := m.st.GetRSSArticle(chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	force := r.URL.Query().Get("force") == "1"
	segs, lang, status, err := m.loadOrFetchSubtitles(r.Context(), art, force)
	if err != nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": "error", "error": err.Error(), "segments": []SubtitleSegment{}})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": status, "lang": lang, "segments": segs})
}

func (m *Module) handleVideoSummary(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady(w) {
		return
	}
	art, err := m.st.GetRSSArticle(chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	force := r.URL.Query().Get("force") == "1"
	segs, lang, status, err := m.loadOrFetchSubtitles(r.Context(), art, false)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if status != "ok" || len(segs) == 0 {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("该视频暂无可用字幕，无法生成结构化摘要"))
		return
	}
	cacheKey := fmt.Sprintf("%s|%s", art.VideoID, lang)
	if !force {
		if raw, model, _, err := m.st.GetVideoSummaryCache(cacheKey); err == nil {
			var sum VideoSummary
			if json.Unmarshal([]byte(raw), &sum) == nil {
				sum.Model = model
				httpx.WriteJSON(w, http.StatusOK, sum)
				return
			}
		}
	}

	chunks := ChunkTranscript(segs, 20000)
	transcriptForSummary := ""
	if len(chunks) == 1 {
		transcriptForSummary = formatTranscriptLines(chunks[0])
	} else {
		// Hierarchical chunk summarization preserving original timestamps (docs/plans/video-notes.md §6).
		var partials []string
		for idx, ch := range chunks {
			p := fmt.Sprintf("这是视频「%s」第 %d/%d 段字幕，请提取本段的带时间戳章节要点（严格保留原始 [MM:SS] 时间戳）：\n\n%s",
				art.Title, idx+1, len(chunks), formatTranscriptLines(ch))
			if r1, e1 := m.AI.Stream(r.Context(), ai.Request{
				System:   "你是技术视频速读专家，只提取真实字幕内容与原始时间戳。",
				Messages: []ai.Message{{Role: "user", Content: p}},
			}, nil); e1 == nil {
				partials = append(partials, r1.Text)
			}
		}
		transcriptForSummary = strings.Join(partials, "\n\n---\n\n")
	}

	prompt := fmt.Sprintf(`请根据以下视频字幕生成结构化中文学习摘要，严格输出 JSON（不要额外说明）：
{
  "one_liner": "一句话概括核心内容",
  "audience": "适合谁看",
  "worth_watching": "值不值得完整看及建议看哪段",
  "chapters": [{"time_s": 0, "time_str": "00:00", "title": "章节标题", "points": ["要点1","要点2"]}],
  "key_points": ["5-10 条核心知识点"],
  "glossary": [{"term": "专业术语", "explain": "简明解释"}]
}

要求：chapters 中的 time_s 和 time_str 必须严格来自字幕中的真实时间戳！

视频标题：%s
字幕/分段要点：
%s`, art.Title, transcriptForSummary)

	res, err := m.AI.Stream(r.Context(), ai.Request{
		System:   "你是严谨的技术视频学习助手，严格输出合法 JSON。",
		Messages: []ai.Message{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	s := strings.TrimSpace(res.Text)
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			s = s[i : j+1]
		}
	}
	var sum VideoSummary
	if json.Unmarshal([]byte(s), &sum) != nil {
		sum.OneLiner = art.Title
		sum.KeyPoints = []string{res.Text}
	}
	sum.Model = res.Model
	if raw, err := json.Marshal(sum); err == nil {
		_ = m.st.SaveVideoSummaryCache(cacheKey, string(raw), res.Model)
	}
	httpx.WriteJSON(w, http.StatusOK, sum)
}

func (m *Module) handleYtDlpStatus(w http.ResponseWriter, r *http.Request) {
	loc, _ := m.st.GetRSSLocalSettings()
	bin, err := ResolveYtDlp(loc.YtDlpPath)
	ver := ""
	errStr := ""
	if err != nil {
		errStr = err.Error()
	} else {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if out, e := exec.CommandContext(ctx, bin, "--version").Output(); e == nil {
			ver = strings.TrimSpace(string(out))
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"local_path": loc.YtDlpPath,
		"resolved":   bin,
		"version":    ver,
		"error":      errStr,
	})
}

func (m *Module) handleSaveLocalSettings(w http.ResponseWriter, r *http.Request) {
	var body store.RSSLocalSettings
	if err := decode(w, r, &body); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := m.st.SaveRSSLocalSettings(body); err != nil {
		writeStoreErr(w, err)
		return
	}
	m.handleYtDlpStatus(w, r)
}

func (m *Module) handleYtDlpUpdate(w http.ResponseWriter, r *http.Request) {
	loc, _ := m.st.GetRSSLocalSettings()
	bin, err := ResolveYtDlp(loc.YtDlpPath)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	out, uerr := exec.CommandContext(ctx, bin, "-U").CombinedOutput()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"ok":     uerr == nil,
		"output": strings.TrimSpace(string(out)),
	})
}

// buildVideoContext provides transcript + summary context for Companion chat on video entries.
func (m *Module) buildVideoContext(art *store.RSSArticle) string {
	var sb strings.Builder
	if art.VideoID != "" {
		if cached, err := m.st.GetVideoSubtitleCache(art.VideoID); err == nil && len(cached.SegmentsGz) > 0 {
			if segs, err := decompressSegments(cached.SegmentsGz); err == nil && len(segs) > 0 {
				sb.WriteString("【视频字幕】\n")
				sb.WriteString(formatTranscriptLines(segs))
			}
		}
	}
	return sb.String()
}

// videoSummaryMarkdown builds structured Markdown with timestamped links for "存为笔记".
func (m *Module) videoSummaryMarkdown(art *store.RSSArticle) string {
	if art.VideoID == "" {
		return ""
	}
	lang := "en"
	if cached, err := m.st.GetVideoSubtitleCache(art.VideoID); err == nil && cached.Lang != "" {
		lang = cached.Lang
	}
	raw, _, _, err := m.st.GetVideoSummaryCache(fmt.Sprintf("%s|%s", art.VideoID, lang))
	if err != nil {
		return ""
	}
	var sum VideoSummary
	if json.Unmarshal([]byte(raw), &sum) != nil {
		return ""
	}
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("> 来源：[%s](%s)\n\n", art.Title, art.URL))
	if sum.OneLiner != "" {
		sb.WriteString("## 一句话概括\n\n" + sum.OneLiner + "\n\n")
	}
	if sum.Audience != "" || sum.WorthWatching != "" {
		sb.WriteString(fmt.Sprintf("- 适合谁看：%s\n- 观看建议：%s\n\n", sum.Audience, sum.WorthWatching))
	}
	if len(sum.Chapters) > 0 {
		sb.WriteString("## 章节与时间戳\n\n")
		for _, ch := range sum.Chapters {
			link := art.URL
			if strings.Contains(link, "youtube.com/watch") {
				link = fmt.Sprintf("%s&t=%ds", link, ch.TimeS)
			} else if strings.Contains(link, "bilibili.com/video") {
				link = fmt.Sprintf("%s?t=%d", link, ch.TimeS)
			}
			sb.WriteString(fmt.Sprintf("### [%s](%s) %s\n\n", ch.TimeStr, link, ch.Title))
			for _, pt := range ch.Points {
				sb.WriteString("- " + pt + "\n")
			}
			sb.WriteString("\n")
		}
	}
	if len(sum.KeyPoints) > 0 {
		sb.WriteString("## 核心要点\n\n")
		for _, kp := range sum.KeyPoints {
			sb.WriteString("- " + kp + "\n")
		}
		sb.WriteString("\n")
	}
	if len(sum.Glossary) > 0 {
		sb.WriteString("## 术语表\n\n")
		for _, g := range sum.Glossary {
			sb.WriteString(fmt.Sprintf("- **%s**：%s\n", g.Term, g.Explain))
		}
	}
	return sb.String()
}

func compressSegments(segs []SubtitleSegment) ([]byte, error) {
	raw, err := json.Marshal(segs)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	if _, err := gz.Write(raw); err != nil {
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func decompressSegments(gzBytes []byte) ([]SubtitleSegment, error) {
	r, err := gzip.NewReader(bytes.NewReader(gzBytes))
	if err != nil {
		return nil, err
	}
	defer r.Close()
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var segs []SubtitleSegment
	if err := json.Unmarshal(raw, &segs); err != nil {
		return nil, err
	}
	return segs, nil
}
