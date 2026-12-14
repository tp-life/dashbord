package rss

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strings"
	"time"

	"dashbord/internal/ai"
	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// Unified 转写学习 entry (docs/plans/clipper.md §3.8): videos, podcast episodes, direct audio
// links and 收藏 audio / video files all become entries of the built-in video_inbox feed and open
// in the same workbench (player + timed transcript + search + AI chapters + translation + cards).
// Transcripts come from the platform, from the page (browser extension) or from speech-to-text,
// which only runs when the user clicks 转写. Generic sites through yt-dlp (§7.3.1) are not here.

// CollectFiles gives access to 收藏 files kept on this device (collect.Module).
type CollectFiles interface {
	LocalFile(sha string) (string, bool)
}

var audioExts = map[string]bool{".mp3": true, ".m4a": true, ".aac": true, ".ogg": true, ".oga": true, ".opus": true, ".wav": true, ".flac": true, ".weba": true}

const collectBlobPrefix = "/api/collect/blobs/"

// audioMediaID is the stable ID of a direct audio link (query strings with tracking parameters
// are kept: they often carry the signature needed to download).
func audioMediaID(raw string) string {
	sum := sha1.Sum([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

// looksLikeAudio reports whether a URL points at an audio file by its extension.
func looksLikeAudio(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	return audioExts[strings.ToLower(path.Ext(u.Path))]
}

// probeAudio asks the server what a URL is when the extension does not tell.
func (m *Module) probeAudio(ctx context.Context, raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	tctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(tctx, http.MethodHead, raw, nil)
	if err != nil {
		return false
	}
	resp, err := m.ClientFor(ctx, raw).Do(req)
	if err != nil {
		return false
	}
	resp.Body.Close()
	return strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "audio/")
}

func audioTitle(raw string) string {
	if u, err := url.Parse(raw); err == nil {
		if b, err := url.PathUnescape(path.Base(u.Path)); err == nil && b != "/" && b != "." {
			return strings.TrimSuffix(b, path.Ext(b))
		}
	}
	return "音频"
}

type studyBody struct {
	URL   string `json:"url"`
	Title string `json:"title"`
	// Episode details for an audio link picked from a podcast that is not subscribed.
	Author        string `json:"author"`
	Image         string `json:"image"`
	DurationS     int    `json:"duration_s"`
	Page          string `json:"page"`
	ArticleID     string `json:"article_id"`
	CollectItemID string `json:"collect_item_id"`
	pastedSubtitles
}

// handleMediaStudy: POST /rss/media/study — returns {article} to open in the workbench. Scoped
// tokens (the extension) may only send a URL.
func (m *Module) handleMediaStudy(w http.ResponseWriter, r *http.Request) {
	var in studyBody
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20)).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请求格式错误或超过 8 MB"))
		return
	}
	if httpx.ViaToken(r) && (in.ArticleID != "" || in.CollectItemID != "") {
		httpx.WriteErr(w, http.StatusForbidden, errors.New("接入令牌只能按链接添加"))
		return
	}
	art, err := m.study(r.Context(), in)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeStoreErr(w, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	m.changed("加入转写学习: " + art.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"article": art})
}

func (m *Module) study(ctx context.Context, in studyBody) (*store.RSSArticle, error) {
	switch {
	case in.CollectItemID != "":
		return m.studyCollectItem(ctx, in.CollectItemID)
	case in.ArticleID != "":
		return m.studyArticle(in.ArticleID)
	case strings.TrimSpace(in.URL) != "":
		return m.studyURL(ctx, strings.TrimSpace(in.URL), in)
	}
	return nil, errors.New("需要链接、文章或收藏")
}

func (m *Module) studyURL(ctx context.Context, raw string, in studyBody) (*store.RSSArticle, error) {
	title, subs := strings.TrimSpace(in.Title), in.pastedSubtitles
	if ref, err := m.resolveVideoURL(ctx, raw); err == nil {
		art, err := m.addVideo(ctx, ref, videoMeta{Title: title})
		if err != nil {
			return nil, err
		}
		if _, err := m.savePastedSubtitles(ref.Platform+":"+ref.VideoID, subs); err != nil {
			return nil, err
		}
		return art, nil
	}
	if looksLikeAudio(raw) || m.probeAudio(ctx, raw) {
		if title == "" {
			title = audioTitle(raw)
		}
		page := raw
		if p := strings.TrimSpace(in.Page); strings.HasPrefix(p, "http://") || strings.HasPrefix(p, "https://") {
			page = p
		}
		image := strings.TrimSpace(in.Image)
		if !strings.HasPrefix(image, "http://") && !strings.HasPrefix(image, "https://") {
			image = ""
		}
		return m.st.UpsertStudyMedia(store.StudyMedia{Platform: "audio", MediaID: audioMediaID(raw), URL: page, Title: title,
			Author: strings.TrimSpace(in.Author), Image: image, DurationS: max(in.DurationS, 0), MediaKind: "audio", Audio: raw})
	}
	// Any other site: let yt-dlp identify the media (§7.3.1).
	art, err := m.studyWeb(ctx, raw, in)
	if err != nil {
		return nil, fmt.Errorf("无法学习这个链接：%w。YouTube、B 站、音频直链可直接学习，其他站点（TED、Vimeo、抖音、X 等）需要本机安装 yt-dlp", err)
	}
	return art, nil
}

// studyArticle turns a podcast episode into a study entry (a video article is already one).
func (m *Module) studyArticle(id string) (*store.RSSArticle, error) {
	a, err := m.st.GetRSSArticle(id)
	if err != nil {
		return nil, err
	}
	if a.MediaKind == "video" || a.MediaKind == "audio" || a.VideoID != "" {
		return a, nil
	}
	if ref, err := ParseVideoURL(a.URL); err == nil {
		return m.st.UpsertStudyMedia(store.StudyMedia{Platform: ref.Platform, MediaID: ref.VideoID, URL: ref.URL, Title: a.Title, Author: a.FeedTitle, Image: a.Image, DurationS: a.DurationS})
	}
	if a.Audio == "" {
		return nil, errors.New("这篇文章没有音频或视频")
	}
	page := a.URL
	if page == "" {
		page = a.Audio
	}
	return m.st.UpsertStudyMedia(store.StudyMedia{Platform: "audio", MediaID: audioMediaID(a.Audio), URL: page, Title: a.Title, Author: a.FeedTitle,
		Image: a.Image, DurationS: a.DurationS, MediaKind: "audio", Audio: a.Audio})
}

// studyCollectItem: a collected video link, an audio link, or an audio / video file.
func (m *Module) studyCollectItem(ctx context.Context, id string) (*store.RSSArticle, error) {
	it, err := m.st.GetCollectItem(id)
	if err != nil {
		return nil, err
	}
	title := it.Title
	author, _ := it.Meta["author"].(string)
	image, _ := it.Meta["cover"].(string)
	dur := 0
	if d, ok := it.Meta["duration_s"].(float64); ok {
		dur = int(d)
	}
	if it.URL != "" {
		if ref, err := m.resolveVideoURL(ctx, it.URL); err == nil {
			return m.addVideo(ctx, ref, videoMeta{Title: title, Author: author, Thumbnail: image, DurationS: dur})
		}
	}
	if au, _ := it.Meta["audio_url"].(string); au != "" || looksLikeAudio(it.URL) {
		if au == "" {
			au = it.URL
		}
		page := it.URL
		if page == "" {
			page = au
		}
		return m.st.UpsertStudyMedia(store.StudyMedia{Platform: "audio", MediaID: audioMediaID(au), URL: page, Title: title, Author: author, Image: image, DurationS: dur, MediaKind: "audio", Audio: au})
	}
	if it.FileSHA256 != "" && it.File != nil && (strings.HasPrefix(it.File.MIME, "audio/") || strings.HasPrefix(it.File.MIME, "video/")) {
		kind := "audio"
		if strings.HasPrefix(it.File.MIME, "video/") {
			kind = "video"
		}
		if title == "" {
			title = it.File.Name
		}
		return m.st.UpsertStudyMedia(store.StudyMedia{Platform: "collect", MediaID: it.ID, URL: "", Title: title, Author: author, Image: image, DurationS: dur,
			MediaKind: kind, Audio: collectBlobPrefix + it.FileSHA256})
	}
	return nil, errors.New("这条收藏不是视频、音频或音视频文件")
}

// ---------------------------------------------------------------- speech-to-text

// handleTranscribe: POST /rss/articles/{id}/video/transcribe — downloads the audio (yt-dlp for
// videos, the file itself for audio links, the local file for 收藏), sends it to the configured
// speech-to-text endpoint and stores the timed transcript like platform subtitles.
func (m *Module) handleTranscribe(w http.ResponseWriter, r *http.Request) {
	art, err := m.st.GetRSSArticle(chi.URLParam(r, "id"))
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	vidKey := m.videoKeyOf(art)
	if vidKey == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("这篇文章不是视频或音频"))
		return
	}
	if m.AI == nil || !m.AI.ASRConfigured() {
		httpx.WriteErr(w, http.StatusPreconditionFailed, ai.ErrASRNotConfigured)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Minute)
	defer cancel()
	tmp, err := os.MkdirTemp("", "dashbord-asr-*")
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	defer os.RemoveAll(tmp)
	file, err := m.mediaFile(ctx, art, vidKey, tmp)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	segs, lang, err := m.AI.TranscribeFile(ctx, file, r.URL.Query().Get("lang"))
	if err != nil {
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	out := make([]SubtitleSegment, 0, len(segs))
	for _, s := range segs {
		out = append(out, SubtitleSegment{Start: s.Start, End: s.End, Text: s.Text})
	}
	n, err := m.savePastedSubtitles(vidKey, pastedSubtitles{Subtitles: out, SubtitleLang: lang})
	if err != nil {
		writeStoreErr(w, err)
		return
	}
	if n == 0 {
		httpx.WriteErr(w, http.StatusBadGateway, errors.New("语音转写没有识别出文字"))
		return
	}
	segsOut, lang, status, _ := m.loadOrFetchSubtitles(ctx, art, false)
	m.changed("语音转写: " + art.Title)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"status": status, "lang": lang, "segments": segsOut})
}

// mediaFile puts the entry's audio in dir (or returns a local 收藏 file) for speech-to-text.
func (m *Module) mediaFile(ctx context.Context, art *store.RSSArticle, vidKey, dir string) (string, error) {
	platform := strings.SplitN(vidKey, ":", 2)[0]
	switch {
	case platform == "collect" || strings.HasPrefix(art.Audio, collectBlobPrefix):
		sha := strings.TrimPrefix(art.Audio, collectBlobPrefix)
		if m.CollectFiles == nil {
			return "", errors.New("收藏模块未启用")
		}
		p, ok := m.CollectFiles.LocalFile(sha)
		if !ok {
			return "", errors.New("这个文件不在本机：先在收藏里把文件下载到本机再转写")
		}
		return p, nil
	case art.Audio != "":
		return m.downloadAudio(ctx, art.Audio, dir)
	case platform == "youtube" || platform == "bilibili":
		return m.ytDlpAudio(ctx, art.URL, dir)
	case platform == "web":
		if err := m.checkPublicURL(ctx, art.URL); err != nil {
			return "", err
		}
		return m.ytDlpAudio(ctx, art.URL, dir)
	}
	return "", errors.New("找不到可以转写的音频")
}

func (m *Module) downloadAudio(ctx context.Context, raw, dir string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return "", errors.New("音频地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", biliUA)
	resp, err := m.ClientFor(ctx, raw).Do(req)
	if err != nil {
		return "", fmt.Errorf("下载音频失败: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载音频失败（HTTP %d）", resp.StatusCode)
	}
	if resp.ContentLength > ai.MaxASRBytes {
		return "", fmt.Errorf("音频有 %.1f MB，超过转写接口 25 MB 的上限", float64(resp.ContentLength)/(1<<20))
	}
	ext := strings.ToLower(path.Ext(u.Path))
	if !audioExts[ext] {
		ext = ".mp3"
	}
	p := filepath.Join(dir, "audio"+ext)
	f, err := os.Create(p)
	if err != nil {
		return "", err
	}
	n, err := io.Copy(f, io.LimitReader(resp.Body, ai.MaxASRBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", fmt.Errorf("下载音频失败: %w", err)
	}
	if n > ai.MaxASRBytes {
		return "", errors.New("音频超过转写接口 25 MB 的上限")
	}
	return p, nil
}

// ytDlpAudio downloads the smallest usable audio track of a video page (no ffmpeg needed).
func (m *Module) ytDlpAudio(ctx context.Context, pageURL, dir string) (string, error) {
	loc, _ := m.st.GetRSSLocalSettings()
	bin, err := ResolveYtDlp(loc.YtDlpPath)
	if err != nil {
		return "", err
	}
	args := []string{"--no-playlist", "-f", "ba[filesize<25M]/ba[filesize_approx<25M]/wa", "-o", filepath.Join(dir, "audio.%(ext)s")}
	if _, pStr := m.proxyURL(ctx); pStr != "" {
		args = append(args, "--proxy", pStr)
	}
	args = append(args, "--", pageURL)
	tctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	out, runErr := exec.CommandContext(tctx, bin, args...).CombinedOutput()
	matches, _ := filepath.Glob(filepath.Join(dir, "audio.*"))
	if len(matches) == 0 {
		if runErr != nil {
			return "", fmt.Errorf("yt-dlp 下载音频失败: %s", clip(strings.TrimSpace(string(out)), 300))
		}
		return "", errors.New("yt-dlp 没有下载到音频")
	}
	return matches[0], nil
}
