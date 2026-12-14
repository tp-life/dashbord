package rss

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// Generic sites (docs/plans/clipper.md §7.3.1, phase 4): TED, Vimeo, 抖音, TikTok, X and the
// other sites yt-dlp knows become platform=web study entries, video_id = web:<extractor>:<id>.
// There is no site-specific code: yt-dlp identifies the media, downloads official subtitles and,
// for speech-to-text, the audio. yt-dlp is a local install (Reading settings › yt-dlp path); when
// it is missing the entry is refused with that hint. Live streams and playlists are refused.

const maxYtDlpJSON = 32 << 20 // --dump-single-json of a long video lists every format

// ytDlpInfo is the part of yt-dlp's --dump-single-json output the study entry needs.
type ytDlpInfo struct {
	Type         string  `json:"_type"`
	ID           string  `json:"id"`
	ExtractorKey string  `json:"extractor_key"`
	Title        string  `json:"title"`
	Uploader     string  `json:"uploader"`
	Channel      string  `json:"channel"`
	Creator      string  `json:"creator"`
	Thumbnail    string  `json:"thumbnail"`
	WebpageURL   string  `json:"webpage_url"`
	Duration     float64 `json:"duration"`
	IsLive       bool    `json:"is_live"`
	LiveStatus   string  `json:"live_status"`
}

var webIDUnsafe = regexp.MustCompile(`[^A-Za-z0-9._\-]+`)

// webMediaID is the stable media ID of a yt-dlp result: lower-case extractor + its own ID.
func webMediaID(info *ytDlpInfo) string {
	ex := strings.ToLower(webIDUnsafe.ReplaceAllString(info.ExtractorKey, ""))
	id := webIDUnsafe.ReplaceAllString(info.ID, "_")
	if len(id) > 120 {
		id = id[:120]
	}
	if ex == "" || id == "" {
		return ""
	}
	return ex + ":" + id
}

// checkPublicURL refuses, in server mode, URLs whose host is loopback, private or link-local:
// yt-dlp makes its own connections, so the transport guard of the HTTP client does not apply.
func (m *Module) checkPublicURL(ctx context.Context, raw string) error {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return errors.New("只支持 http(s) 链接")
	}
	if m.PublicOnly == nil || !m.PublicOnly() {
		return nil
	}
	host := u.Hostname()
	var addrs []netip.Addr
	if ip, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{ip}
	} else {
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		addrs, err = net.DefaultResolver.LookupNetIP(tctx, "ip", host)
		if err != nil {
			return fmt.Errorf("解析域名失败: %w", err)
		}
	}
	for _, a := range addrs {
		if httpx.BlockedIP(a.Unmap()) {
			return errors.New("服务器模式不允许访问内网或本机地址")
		}
	}
	return nil
}

// probeWebMedia asks yt-dlp what a page holds, without downloading anything.
func (m *Module) probeWebMedia(ctx context.Context, raw string) (*ytDlpInfo, error) {
	if err := m.checkPublicURL(ctx, raw); err != nil {
		return nil, err
	}
	loc, _ := m.st.GetRSSLocalSettings()
	bin, err := ResolveYtDlp(loc.YtDlpPath)
	if err != nil {
		return nil, err
	}
	args := []string{"--dump-single-json", "--no-playlist", "--skip-download", "--no-warnings", "--flat-playlist"}
	if _, pStr := m.proxyURL(ctx); pStr != "" {
		args = append(args, "--proxy", pStr)
	}
	args = append(args, "--", raw)
	tctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var stdout, stderr bytes.Buffer
	cmd := exec.CommandContext(tctx, bin, args...)
	cmd.Stdout = &limitedWriter{w: &stdout, n: maxYtDlpJSON}
	cmd.Stderr = &limitedWriter{w: &stderr, n: 64 << 10}
	runErr := cmd.Run()
	if errors.Is(tctx.Err(), context.DeadlineExceeded) {
		return nil, errors.New("yt-dlp 解析超时")
	}
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "Unsupported URL") {
			return nil, errors.New("yt-dlp 也不支持这个链接")
		}
		return nil, fmt.Errorf("yt-dlp 解析失败: %s", clip(msg, 300))
	}
	var info ytDlpInfo
	if err := json.Unmarshal(stdout.Bytes(), &info); err != nil {
		return nil, errors.New("yt-dlp 输出无法解析")
	}
	return &info, nil
}

type limitedWriter struct {
	w interface{ Write([]byte) (int, error) }
	n int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	n := len(p)
	if l.n <= 0 {
		return n, nil
	}
	if len(p) > l.n {
		p = p[:l.n]
	}
	l.n -= len(p)
	_, err := l.w.Write(p)
	return n, err
}

// studyWeb makes a study entry for any page yt-dlp understands.
func (m *Module) studyWeb(ctx context.Context, raw string, in studyBody) (*store.RSSArticle, error) {
	info, err := m.probeWebMedia(ctx, raw)
	if err != nil {
		alt := playerURL(raw)
		if alt == "" {
			return nil, err
		}
		altInfo, altErr := m.probeWebMedia(ctx, alt)
		if altErr != nil {
			return nil, err // the site page's reason is the useful one
		}
		info = altInfo
	}
	switch {
	case info.Type == "playlist" || info.Type == "multi_video":
		return nil, errors.New("这是一个播放列表或合集：请粘贴其中一条的链接")
	case info.IsLive || info.LiveStatus == "is_live" || info.LiveStatus == "is_upcoming":
		return nil, errors.New("暂不支持直播")
	}
	page := strings.TrimSpace(info.WebpageURL)
	if !strings.HasPrefix(page, "http://") && !strings.HasPrefix(page, "https://") {
		page = raw
	}
	// yt-dlp may resolve a short or mirror link to a YouTube / B 站 video: use the platform entry.
	if ref, err := ParseVideoURL(page); err == nil {
		art, err := m.addVideo(ctx, ref, videoMeta{Title: info.Title, Author: firstNonEmpty(info.Uploader, info.Channel), Thumbnail: info.Thumbnail, DurationS: int(info.Duration)})
		if err != nil {
			return nil, err
		}
		if _, err := m.savePastedSubtitles(ref.Platform+":"+ref.VideoID, in.pastedSubtitles); err != nil {
			return nil, err
		}
		return art, nil
	}
	id := webMediaID(info)
	if id == "" {
		return nil, errors.New("yt-dlp 没有返回媒体 ID")
	}
	title := firstNonEmpty(strings.TrimSpace(in.Title), info.Title, page)
	image := info.Thumbnail
	if !strings.HasPrefix(image, "https://") && !strings.HasPrefix(image, "http://") {
		image = ""
	}
	art, err := m.st.UpsertStudyMedia(store.StudyMedia{Platform: "web", MediaID: id, URL: page, Title: title,
		Author: firstNonEmpty(info.Uploader, info.Channel, info.Creator), Image: image, DurationS: int(info.Duration), MediaKind: "video"})
	if err != nil {
		return nil, err
	}
	if _, err := m.savePastedSubtitles("web:"+id, in.pastedSubtitles); err != nil {
		return nil, err
	}
	return art, nil
}

var vimeoPage = regexp.MustCompile(`^/(?:channels/[\w-]+/)?(\d+)/?$`)

// playerURL is the embeddable player page of a link whose site page yt-dlp cannot read
// anonymously. The only one so far: vimeo.com/<id> wants a login, player.vimeo.com does not.
// Same media ID either way, so the study entry is the same.
func playerURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	if h := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www."); h == "vimeo.com" {
		if mm := vimeoPage.FindStringSubmatch(u.Path); mm != nil {
			return "https://player.vimeo.com/video/" + mm[1]
		}
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
