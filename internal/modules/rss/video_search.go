package rss

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// VideoSearchItem represents a YouTube video/channel search result.
type VideoSearchItem struct {
	Platform     string `json:"platform"`                // youtube
	Type         string `json:"type"`                    // video | channel
	ID           string `json:"id"`                      // YT 11-char ID / UC...
	Title        string `json:"title"`                   // video title or channel name
	URL          string `json:"url"`                     // watch URL or channel page URL
	FeedURL      string `json:"feed_url,omitempty"`      // canonical subscription URL (for channels)
	Thumbnail    string `json:"thumbnail,omitempty"`     // cover or avatar
	Author       string `json:"author,omitempty"`        // uploader / channel name (for videos)
	ChannelID    string `json:"channel_id,omitempty"`    // UC... (for video's channel)
	ChannelURL   string `json:"channel_url,omitempty"`   // canonical channel URL (for video's channel)
	ChannelFeed  string `json:"channel_feed,omitempty"`  // canonical feed URL (for video's channel)
	Description  string `json:"description,omitempty"`   // short snippet or bio
	DurationS    int    `json:"duration_s,omitempty"`    // duration in seconds
	DurationText string `json:"duration_text,omitempty"` // formatted duration e.g. "12:34"
	Stats        string `json:"stats,omitempty"`         // e.g. "1.2M views" / "3.5M subscribers"
	Published    string `json:"published,omitempty"`     // e.g. "2 weeks ago"
	Subscribed   bool   `json:"subscribed,omitempty"`    // true if channel is already subscribed
	Added        bool   `json:"added,omitempty"`         // true if video is already added in video_inbox
}

const browserUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36"

func (m *Module) youtubeBase() string {
	if strings.TrimSpace(m.youtubeBaseURL) != "" {
		return strings.TrimRight(m.youtubeBaseURL, "/")
	}
	return "https://www.youtube.com"
}

func (m *Module) handleVideoSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请输入搜索关键词"))
		return
	}
	platform := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	if platform == "" || platform == "all" {
		platform = "youtube"
	}
	if platform != "youtube" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的平台参数，当前仅支持 youtube"))
		return
	}
	kind := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("type")))
	if kind == "" {
		kind = "video"
	}
	if kind != "video" && kind != "channel" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的类型参数，可选 video / channel"))
		return
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 {
		limit = 12
	}
	if limit > 25 {
		limit = 25
	}

	ctx, cancel := context.WithTimeout(r.Context(), 18*time.Second)
	defer cancel()

	errMap := map[string]string{}
	items, err := m.searchYouTube(ctx, q, kind, limit)
	if err != nil {
		msg := err.Error()
		if _, pStr := m.proxyURL(ctx); pStr == "" {
			msg += "（如网络受限，可在扩展中心启用 proxyd 代理）"
		}
		errMap["youtube"] = msg
	}
	if len(items) > limit {
		items = items[:limit]
	}
	if items == nil {
		items = []VideoSearchItem{}
	}

	m.annotateVideoSearchState(items)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":  items,
		"errors": errMap,
	})
}

// annotateVideoSearchState marks results whose channel is already subscribed or whose video is already saved.
func (m *Module) annotateVideoSearchState(items []VideoSearchItem) {
	if m.st == nil || len(items) == 0 {
		return
	}
	subURLs := map[string]bool{}
	subYTChans := map[string]bool{}
	if feeds, err := m.st.ListRSSFeeds(); err == nil {
		for _, f := range feeds {
			subURLs[f.URL] = true
			if m := ytRSSLinkRe.FindStringSubmatch(f.URL); len(m) == 2 {
				subYTChans[m[1]] = true
			}
		}
	}
	addedVideos := map[string]bool{}
	if inbox, err := m.st.FindRSSFeed(store.FeedKindVideoInbox, store.VideoInboxURL); err == nil {
		if arts, err := m.st.ListRSSArticles(store.RSSFilter{FeedID: inbox.ID, Limit: 200}); err == nil {
			for _, a := range arts {
				if a.VideoID != "" {
					addedVideos[a.VideoID] = true
				}
			}
		}
	}

	isSub := func(platform, chanID, feedURL string) bool {
		if feedURL != "" && subURLs[feedURL] {
			return true
		}
		if platform == "youtube" && chanID != "" && subYTChans[chanID] {
			return true
		}
		return false
	}

	for i := range items {
		it := &items[i]
		if it.Type == "channel" {
			it.Subscribed = isSub(it.Platform, it.ID, it.FeedURL)
		} else {
			it.Subscribed = isSub(it.Platform, it.ChannelID, it.ChannelFeed)
			if addedVideos[it.Platform+":"+it.ID] {
				it.Added = true
			}
		}
	}
}

// ---------------------------------------------------------------- YouTube Search

func (m *Module) searchYouTube(ctx context.Context, query, kind string, limit int) ([]VideoSearchItem, error) {
	params := url.Values{}
	params.Set("search_query", query)
	if kind == "channel" {
		// Protobuf filter: type=channel
		params.Set("sp", "EgIQAg==")
	} else {
		// Protobuf filter: type=video
		params.Set("sp", "EgIQAQ==")
	}
	reqURL := m.youtubeBase() + "/results?" + params.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
	req.Header.Set("Cookie", "CONSENT=PENDING+987; SOCS=CAI")

	resp, err := m.httpClientFor(ctx, true).Do(req)
	if err != nil {
		return nil, fmt.Errorf("YouTube 搜索请求失败: %w", simplifyNetErr(err))
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("YouTube 返回 HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, simplifyNetErr(err)
	}
	rawJSON := extractAssignedJSON(string(body), []string{
		"var ytInitialData =",
		`window["ytInitialData"] =`,
		"ytInitialData =",
	})
	if rawJSON == "" {
		return nil, errors.New("未能解析 YouTube 搜索结果页面")
	}
	return parseYouTubeSearchData([]byte(rawJSON), kind, limit)
}

func parseYouTubeSearchData(raw []byte, kind string, limit int) ([]VideoSearchItem, error) {
	var doc struct {
		Contents struct {
			TwoColumnSearchResultsRenderer struct {
				PrimaryContents struct {
					SectionListRenderer struct {
						Contents []struct {
							ItemSectionRenderer *struct {
								Contents []json.RawMessage `json:"contents"`
							} `json:"itemSectionRenderer"`
						} `json:"contents"`
					} `json:"sectionListRenderer"`
				} `json:"primaryContents"`
			} `json:"twoColumnSearchResultsRenderer"`
		} `json:"contents"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("解析 YouTube 搜索数据失败: %w", err)
	}

	seen := map[string]bool{}
	var out []VideoSearchItem
	for _, sec := range doc.Contents.TwoColumnSearchResultsRenderer.PrimaryContents.SectionListRenderer.Contents {
		if sec.ItemSectionRenderer == nil {
			continue
		}
		for _, entry := range sec.ItemSectionRenderer.Contents {
			if len(out) >= limit {
				return out, nil
			}
			var wrapper map[string]json.RawMessage
			if json.Unmarshal(entry, &wrapper) != nil {
				continue
			}
			if kind == "channel" {
				if crRaw, ok := wrapper["channelRenderer"]; ok {
					if it, ok := parseYTChannelRenderer(crRaw); ok && !seen[it.ID] {
						seen[it.ID] = true
						out = append(out, it)
					}
				}
			} else {
				if vrRaw, ok := wrapper["videoRenderer"]; ok {
					if it, ok := parseYTVideoRenderer(vrRaw); ok && !seen[it.ID] {
						seen[it.ID] = true
						out = append(out, it)
					}
				}
			}
		}
	}
	return out, nil
}

type ytTextField struct {
	SimpleText string `json:"simpleText"`
	Runs       []struct {
		Text               string `json:"text"`
		NavigationEndpoint *struct {
			BrowseEndpoint *struct {
				BrowseID         string `json:"browseId"`
				CanonicalBaseURL string `json:"canonicalBaseUrl"`
			} `json:"browseEndpoint"`
		} `json:"navigationEndpoint"`
	} `json:"runs"`
}

func (t *ytTextField) String() string {
	if t == nil {
		return ""
	}
	if s := strings.TrimSpace(t.SimpleText); s != "" {
		return s
	}
	var sb strings.Builder
	for _, r := range t.Runs {
		sb.WriteString(r.Text)
	}
	return strings.TrimSpace(sb.String())
}

type ytThumbList struct {
	Thumbnails []struct {
		URL    string `json:"url"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	} `json:"thumbnails"`
}

func (l *ytThumbList) Best() string {
	if l == nil || len(l.Thumbnails) == 0 {
		return ""
	}
	return normalizeMediaURL(l.Thumbnails[len(l.Thumbnails)-1].URL)
}

func parseYTChannelRenderer(raw json.RawMessage) (VideoSearchItem, bool) {
	var r struct {
		ChannelID           string       `json:"channelId"`
		Title               *ytTextField `json:"title"`
		Thumbnail           *ytThumbList `json:"thumbnail"`
		SubscriberCountText *ytTextField `json:"subscriberCountText"`
		VideoCountText      *ytTextField `json:"videoCountText"`
		DescriptionSnippet  *ytTextField `json:"descriptionSnippet"`
		NavigationEndpoint  *struct {
			BrowseEndpoint *struct {
				BrowseID         string `json:"browseId"`
				CanonicalBaseURL string `json:"canonicalBaseUrl"`
			} `json:"browseEndpoint"`
		} `json:"navigationEndpoint"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return VideoSearchItem{}, false
	}
	cid := strings.TrimSpace(r.ChannelID)
	if cid == "" && r.NavigationEndpoint != nil && r.NavigationEndpoint.BrowseEndpoint != nil {
		cid = strings.TrimSpace(r.NavigationEndpoint.BrowseEndpoint.BrowseID)
	}
	if !strings.HasPrefix(cid, "UC") {
		return VideoSearchItem{}, false
	}
	title := r.Title.String()
	if title == "" {
		title = cid
	}
	chanURL := "https://www.youtube.com/channel/" + cid
	if r.NavigationEndpoint != nil && r.NavigationEndpoint.BrowseEndpoint != nil {
		if base := strings.TrimSpace(r.NavigationEndpoint.BrowseEndpoint.CanonicalBaseURL); base != "" {
			if strings.HasPrefix(base, "/") {
				chanURL = "https://www.youtube.com" + base
			} else if strings.HasPrefix(base, "http") {
				chanURL = base
			}
		}
	}
	var statParts []string
	if s := r.SubscriberCountText.String(); s != "" {
		statParts = append(statParts, s)
	}
	if s := r.VideoCountText.String(); s != "" && (len(statParts) == 0 || statParts[0] != s) {
		statParts = append(statParts, s)
	}
	return VideoSearchItem{
		Platform:    "youtube",
		Type:        "channel",
		ID:          cid,
		Title:       title,
		URL:         chanURL,
		FeedURL:     "https://www.youtube.com/feeds/videos.xml?channel_id=" + cid,
		Thumbnail:   r.Thumbnail.Best(),
		Description: r.DescriptionSnippet.String(),
		Stats:       strings.Join(statParts, " · "),
	}, true
}

func parseYTVideoRenderer(raw json.RawMessage) (VideoSearchItem, bool) {
	var r struct {
		VideoID            string       `json:"videoId"`
		Title              *ytTextField `json:"title"`
		Thumbnail          *ytThumbList `json:"thumbnail"`
		LengthText         *ytTextField `json:"lengthText"`
		ViewCountText      *ytTextField `json:"viewCountText"`
		ShortViewCountText *ytTextField `json:"shortViewCountText"`
		PublishedTimeText  *ytTextField `json:"publishedTimeText"`
		OwnerText          *ytTextField `json:"ownerText"`
		LongBylineText     *ytTextField `json:"longBylineText"`
		DetailedSnippets   []struct {
			SnippetText *ytTextField `json:"snippetText"`
		} `json:"detailedMetadataSnippets"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return VideoSearchItem{}, false
	}
	vid := strings.TrimSpace(r.VideoID)
	if !ytIDRe.MatchString(vid) {
		return VideoSearchItem{}, false
	}
	title := r.Title.String()
	if title == "" {
		return VideoSearchItem{}, false
	}
	thumb := r.Thumbnail.Best()
	if thumb == "" {
		thumb = fmt.Sprintf("https://i.ytimg.com/vi/%s/hqdefault.jpg", vid)
	}
	durText := r.LengthText.String()
	durS := parseDurationText(durText)
	stats := r.ShortViewCountText.String()
	if stats == "" {
		stats = r.ViewCountText.String()
	}

	owner := r.OwnerText
	if owner == nil || owner.String() == "" {
		owner = r.LongBylineText
	}
	author := owner.String()
	var chanID, chanURL, chanFeed string
	if owner != nil {
		for _, run := range owner.Runs {
			if run.NavigationEndpoint != nil && run.NavigationEndpoint.BrowseEndpoint != nil {
				be := run.NavigationEndpoint.BrowseEndpoint
				if strings.HasPrefix(be.BrowseID, "UC") {
					chanID = be.BrowseID
					chanFeed = "https://www.youtube.com/feeds/videos.xml?channel_id=" + chanID
					chanURL = "https://www.youtube.com/channel/" + chanID
				}
				if base := strings.TrimSpace(be.CanonicalBaseURL); base != "" && strings.HasPrefix(base, "/") {
					chanURL = "https://www.youtube.com" + base
				}
				if chanID != "" {
					break
				}
			}
		}
	}
	if chanFeed == "" && chanURL != "" {
		chanFeed = chanURL
	}

	desc := ""
	if len(r.DetailedSnippets) > 0 {
		desc = r.DetailedSnippets[0].SnippetText.String()
	}
	return VideoSearchItem{
		Platform:     "youtube",
		Type:         "video",
		ID:           vid,
		Title:        title,
		URL:          "https://www.youtube.com/watch?v=" + vid,
		Thumbnail:    thumb,
		Author:       author,
		ChannelID:    chanID,
		ChannelURL:   chanURL,
		ChannelFeed:  chanFeed,
		Description:  desc,
		DurationS:    durS,
		DurationText: durText,
		Stats:        stats,
		Published:    r.PublishedTimeText.String(),
	}, true
}

// extractAssignedJSON locates a JS assignment marker and extracts the balanced JSON object literal.
func extractAssignedJSON(src string, markers []string) string {
	for _, marker := range markers {
		idx := strings.Index(src, marker)
		if idx < 0 {
			continue
		}
		rest := src[idx+len(marker):]
		start := strings.IndexByte(rest, '{')
		if start < 0 {
			continue
		}
		depth := 0
		inStr := false
		escaped := false
		for i := start; i < len(rest); i++ {
			ch := rest[i]
			if inStr {
				if escaped {
					escaped = false
					continue
				}
				if ch == '\\' {
					escaped = true
				} else if ch == '"' {
					inStr = false
				}
				continue
			}
			switch ch {
			case '"':
				inStr = true
			case '{':
				depth++
			case '}':
				depth--
				if depth == 0 {
					return rest[start : i+1]
				}
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------- formatting helpers

func normalizeMediaURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "//") {
		return "https:" + s
	}
	if strings.HasPrefix(s, "http://") {
		return "https://" + strings.TrimPrefix(s, "http://")
	}
	return s
}

func parseDurationText(s string) int {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	parts := strings.Split(s, ":")
	total := 0
	for _, p := range parts {
		n, err := strconv.Atoi(strings.TrimSpace(p))
		if err != nil || n < 0 {
			return 0
		}
		total = total*60 + n
	}
	return total
}

