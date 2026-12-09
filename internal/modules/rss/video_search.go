package rss

import (
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// VideoSearchItem represents a YouTube or Bilibili video/channel search result.
type VideoSearchItem struct {
	Platform     string `json:"platform"`                // youtube | bilibili
	Type         string `json:"type"`                    // video | channel
	ID           string `json:"id"`                      // YT 11-char ID / Bilibili BV... / UC... / mid
	Title        string `json:"title"`                   // video title or channel name
	URL          string `json:"url"`                     // watch URL or channel page URL
	FeedURL      string `json:"feed_url,omitempty"`      // canonical subscription URL (for channels)
	Thumbnail    string `json:"thumbnail,omitempty"`     // cover or avatar
	Author       string `json:"author,omitempty"`        // uploader / channel name (for videos)
	ChannelID    string `json:"channel_id,omitempty"`    // UC... or mid (for video's channel)
	ChannelURL   string `json:"channel_url,omitempty"`   // canonical channel URL (for video's channel)
	ChannelFeed  string `json:"channel_feed,omitempty"`  // canonical feed URL (for video's channel)
	Description  string `json:"description,omitempty"`   // short snippet or bio
	DurationS    int    `json:"duration_s,omitempty"`    // duration in seconds
	DurationText string `json:"duration_text,omitempty"` // formatted duration e.g. "12:34"
	Stats        string `json:"stats,omitempty"`         // e.g. "12.5万播放" / "34.2万粉丝"
	Published    string `json:"published,omitempty"`     // e.g. "2周前" or "2026-12-01"
	Subscribed   bool   `json:"subscribed,omitempty"`    // true if channel is already subscribed
	Added        bool   `json:"added,omitempty"`         // true if video is already added in video_inbox
}

const browserUA = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/125.0.0.0 Safari/537.36"

var (
	biliRSSHubMidRe = regexp.MustCompile(`/bilibili/user/video/(\d+)`)
	biliWbiFilter   = strings.NewReplacer("!", "", "'", "", "(", "", ")", "", "*", "")
	biliMixinKeyTab = [64]int{
		46, 47, 18, 2, 53, 8, 23, 32, 15, 50, 10, 31, 58, 3, 45, 35,
		27, 43, 5, 49, 33, 9, 42, 19, 29, 28, 14, 39, 12, 38, 41, 13,
		37, 48, 7, 16, 24, 55, 40, 61, 26, 17, 0, 1, 60, 51, 30, 4,
		22, 25, 54, 21, 56, 59, 6, 63, 57, 62, 11, 36, 20, 34, 44, 52,
	}
)

func (m *Module) youtubeBase() string {
	if strings.TrimSpace(m.youtubeBaseURL) != "" {
		return strings.TrimRight(m.youtubeBaseURL, "/")
	}
	return "https://www.youtube.com"
}

func (m *Module) biliAPIBase() string {
	if strings.TrimSpace(m.biliAPIBaseURL) != "" {
		return strings.TrimRight(m.biliAPIBaseURL, "/")
	}
	return "https://api.bilibili.com"
}

func (m *Module) biliWebBase() string {
	if strings.TrimSpace(m.biliWebBaseURL) != "" {
		return strings.TrimRight(m.biliWebBaseURL, "/")
	}
	return "https://www.bilibili.com"
}

func (m *Module) rsshubBase() string {
	if strings.TrimSpace(m.rsshubBaseURL) != "" {
		return strings.TrimRight(m.rsshubBaseURL, "/")
	}
	return "https://rsshub.app"
}

func (m *Module) handleVideoSearch(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("请输入搜索关键词"))
		return
	}
	platform := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("platform")))
	if platform == "" {
		platform = "all"
	}
	if platform != "all" && platform != "youtube" && platform != "bilibili" {
		httpx.WriteErr(w, http.StatusBadRequest, errors.New("不支持的平台参数，可选 all / youtube / bilibili"))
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

	var (
		wg       sync.WaitGroup
		mu       sync.Mutex
		ytItems  []VideoSearchItem
		biItems  []VideoSearchItem
		errMap   = map[string]string{}
	)

	perLimit := limit
	if platform == "all" {
		perLimit = (limit + 1) / 2
		if perLimit < 6 {
			perLimit = 6
		}
	}

	if platform == "all" || platform == "youtube" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := m.searchYouTube(ctx, q, kind, perLimit)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				msg := err.Error()
				if _, pStr := m.proxyURL(ctx); pStr == "" {
					msg += "（如网络受限，可在扩展中心启用 proxyd 代理）"
				}
				errMap["youtube"] = msg
				return
			}
			ytItems = items
		}()
	}

	if platform == "all" || platform == "bilibili" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			items, err := m.searchBilibili(ctx, q, kind, perLimit)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				errMap["bilibili"] = err.Error()
				return
			}
			biItems = items
		}()
	}

	wg.Wait()

	var merged []VideoSearchItem
	switch platform {
	case "youtube":
		merged = ytItems
	case "bilibili":
		merged = biItems
	default:
		// Interleave YouTube & Bilibili results so both platforms appear together.
		maxLen := max(len(ytItems), len(biItems))
		merged = make([]VideoSearchItem, 0, len(ytItems)+len(biItems))
		for i := 0; i < maxLen; i++ {
			if i < len(ytItems) {
				merged = append(merged, ytItems[i])
			}
			if i < len(biItems) {
				merged = append(merged, biItems[i])
			}
		}
	}
	if len(merged) > limit {
		merged = merged[:limit]
	}
	if merged == nil {
		merged = []VideoSearchItem{}
	}

	m.annotateVideoSearchState(merged)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"items":  merged,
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
	subBiliMids := map[string]bool{}
	if feeds, err := m.st.ListRSSFeeds(); err == nil {
		for _, f := range feeds {
			subURLs[f.URL] = true
			if m := ytRSSLinkRe.FindStringSubmatch(f.URL); len(m) == 2 {
				subYTChans[m[1]] = true
			}
			if mid := extractBiliMid(f.URL); mid != "" {
				subBiliMids[mid] = true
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
		if platform == "bilibili" && chanID != "" && subBiliMids[chanID] {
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

func extractBiliMid(rawURL string) string {
	if m := biliMidRe.FindStringSubmatch(rawURL); len(m) == 2 {
		return m[1]
	}
	if m := biliRSSHubMidRe.FindStringSubmatch(rawURL); len(m) == 2 {
		return m[1]
	}
	return ""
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

// ---------------------------------------------------------------- Bilibili WBI & Search & Channel Fetch

func computeBiliMixinKey(imgURL, subURL string) string {
	stem := func(raw string) string {
		if u, err := url.Parse(raw); err == nil && u.Path != "" {
			raw = u.Path
		}
		base := path.Base(raw)
		if dot := strings.LastIndexByte(base, '.'); dot > 0 {
			return base[:dot]
		}
		return base
	}
	orig := stem(imgURL) + stem(subURL)
	if len(orig) < 64 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(32)
	for i := 0; i < 32; i++ {
		sb.WriteByte(orig[biliMixinKeyTab[i]])
	}
	return sb.String()
}

func signBiliWBI(params url.Values, mixinKey string, now time.Time) string {
	copied := make(map[string]string, len(params)+1)
	for k, vs := range params {
		if len(vs) > 0 {
			copied[k] = vs[0]
		}
	}
	copied["wts"] = strconv.FormatInt(now.Unix(), 10)

	keys := make([]string, 0, len(copied))
	for k := range copied {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var parts []string
	for _, k := range keys {
		val := biliWbiFilter.Replace(copied[k])
		enc := strings.ReplaceAll(url.QueryEscape(val), "+", "%20")
		parts = append(parts, url.QueryEscape(k)+"="+enc)
	}
	query := strings.Join(parts, "&")
	sum := md5.Sum([]byte(query + mixinKey))
	return query + "&w_rid=" + hex.EncodeToString(sum[:])
}

func (m *Module) ensureBiliSession(ctx context.Context, force bool) (string, string, error) {
	m.biliMu.Lock()
	if !force && m.biliMixin != "" && m.biliCookie != "" && time.Since(m.biliSessAt) < 15*time.Minute {
		mk, ck := m.biliMixin, m.biliCookie
		m.biliMu.Unlock()
		return mk, ck, nil
	}
	m.biliMu.Unlock()

	client := m.httpClientFor(ctx, false)

	// 1. Fetch WBI img_url / sub_url from /x/web-interface/nav
	navReq, err := http.NewRequestWithContext(ctx, http.MethodGet, m.biliAPIBase()+"/x/web-interface/nav", nil)
	if err != nil {
		return "", "", err
	}
	navReq.Header.Set("User-Agent", browserUA)
	navReq.Header.Set("Referer", "https://www.bilibili.com/")
	navResp, err := client.Do(navReq)
	if err != nil {
		return "", "", fmt.Errorf("连接 B站 接口失败: %w", simplifyNetErr(err))
	}
	var navDoc struct {
		Data struct {
			WbiImg struct {
				ImgURL string `json:"img_url"`
				SubURL string `json:"sub_url"`
			} `json:"wbi_img"`
		} `json:"data"`
	}
	err = json.NewDecoder(io.LimitReader(navResp.Body, 512<<10)).Decode(&navDoc)
	_ = navResp.Body.Close()
	if err != nil {
		return "", "", fmt.Errorf("解析 B站 WBI 密钥失败: %w", err)
	}
	mixinKey := computeBiliMixinKey(navDoc.Data.WbiImg.ImgURL, navDoc.Data.WbiImg.SubURL)
	if mixinKey == "" {
		return "", "", errors.New("获取 B站 WBI 签名密钥失败")
	}

	// 2. Fetch anonymous buvid3 / buvid4 via /x/frontend/finger/spi (fallback to www.bilibili.com Set-Cookie)
	var cookieParts []string
	if spiReq, err := http.NewRequestWithContext(ctx, http.MethodGet, m.biliAPIBase()+"/x/frontend/finger/spi", nil); err == nil {
		spiReq.Header.Set("User-Agent", browserUA)
		spiReq.Header.Set("Referer", "https://www.bilibili.com/")
		if spiResp, err := client.Do(spiReq); err == nil {
			var spiDoc struct {
				Data struct {
					B3 string `json:"b_3"`
					B4 string `json:"b_4"`
				} `json:"data"`
			}
			if json.NewDecoder(io.LimitReader(spiResp.Body, 128<<10)).Decode(&spiDoc) == nil {
				if spiDoc.Data.B3 != "" {
					cookieParts = append(cookieParts, "buvid3="+spiDoc.Data.B3)
				}
				if spiDoc.Data.B4 != "" {
					cookieParts = append(cookieParts, "buvid4="+spiDoc.Data.B4)
				}
			}
			_ = spiResp.Body.Close()
		}
	}
	if len(cookieParts) == 0 {
		if homeReq, err := http.NewRequestWithContext(ctx, http.MethodGet, m.biliWebBase()+"/", nil); err == nil {
			homeReq.Header.Set("User-Agent", browserUA)
			if homeResp, err := client.Do(homeReq); err == nil {
				for _, ck := range homeResp.Cookies() {
					if ck.Name == "buvid3" || ck.Name == "buvid4" || ck.Name == "b_nut" {
						cookieParts = append(cookieParts, ck.Name+"="+ck.Value)
					}
				}
				_, _ = io.Copy(io.Discard, io.LimitReader(homeResp.Body, 64<<10))
				_ = homeResp.Body.Close()
			}
		}
	}
	cookie := strings.Join(cookieParts, "; ")

	m.biliMu.Lock()
	m.biliMixin = mixinKey
	m.biliCookie = cookie
	m.biliSessAt = time.Now()
	m.biliMu.Unlock()
	return mixinKey, cookie, nil
}

func (m *Module) biliWBIGet(ctx context.Context, apiPath string, params url.Values, referer string) ([]byte, int, string, error) {
	doOnce := func(forceSession bool) ([]byte, int, string, error) {
		mixinKey, cookie, err := m.ensureBiliSession(ctx, forceSession)
		if err != nil {
			return nil, 0, "", err
		}
		signed := signBiliWBI(params, mixinKey, time.Now())
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.biliAPIBase()+apiPath+"?"+signed, nil)
		if err != nil {
			return nil, 0, "", err
		}
		req.Header.Set("User-Agent", browserUA)
		req.Header.Set("Accept", "application/json, text/plain, */*")
		req.Header.Set("Accept-Language", "zh-CN,zh;q=0.9,en;q=0.8")
		req.Header.Set("Origin", "https://www.bilibili.com")
		if referer != "" {
			req.Header.Set("Referer", referer)
		} else {
			req.Header.Set("Referer", "https://www.bilibili.com/")
		}
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		resp, err := m.httpClientFor(ctx, false).Do(req)
		if err != nil {
			return nil, 0, "", fmt.Errorf("B站请求失败: %w", simplifyNetErr(err))
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return nil, 0, "", simplifyNetErr(err)
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return body, resp.StatusCode, fmt.Sprintf("HTTP %d", resp.StatusCode), fmt.Errorf("B站返回 HTTP %d", resp.StatusCode)
		}
		var envelope struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if err := json.Unmarshal(body, &envelope); err != nil {
			return body, -1, "", fmt.Errorf("解析 B站响应失败: %w", err)
		}
		return body, envelope.Code, envelope.Message, nil
	}

	body, code, msg, err := doOnce(false)
	if err == nil && (code == -352 || code == -412 || code == -403) {
		body, code, msg, err = doOnce(true)
	}
	return body, code, msg, err
}

func (m *Module) searchBilibili(ctx context.Context, query, kind string, limit int) ([]VideoSearchItem, error) {
	params := url.Values{}
	if kind == "channel" {
		params.Set("search_type", "bili_user")
	} else {
		params.Set("search_type", "video")
	}
	params.Set("keyword", query)
	params.Set("page", "1")
	params.Set("page_size", strconv.Itoa(limit))

	referer := "https://search.bilibili.com/all?keyword=" + url.QueryEscape(query)
	body, code, msg, err := m.biliWBIGet(ctx, "/x/web-interface/wbi/search/type", params, referer)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		if msg == "" {
			msg = fmt.Sprintf("错误码 %d", code)
		}
		return nil, fmt.Errorf("B站搜索受限（%s）", msg)
	}

	if kind == "channel" {
		var doc struct {
			Data struct {
				Result []struct {
					MID            int64  `json:"mid"`
					Uname          string `json:"uname"`
					Usign          string `json:"usign"`
					Upic           string `json:"upic"`
					Fans           int64  `json:"fans"`
					Videos         int64  `json:"videos"`
					OfficialVerify struct {
						Desc string `json:"desc"`
					} `json:"official_verify"`
				} `json:"result"`
			} `json:"data"`
		}
		if err := json.Unmarshal(body, &doc); err != nil {
			return nil, fmt.Errorf("解析 B站 UP 主搜索结果失败: %w", err)
		}
		out := make([]VideoSearchItem, 0, len(doc.Data.Result))
		for _, u := range doc.Data.Result {
			if u.MID <= 0 {
				continue
			}
			midStr := strconv.FormatInt(u.MID, 10)
			spaceURL := "https://space.bilibili.com/" + midStr
			desc := strings.TrimSpace(u.Usign)
			if desc == "" {
				desc = strings.TrimSpace(u.OfficialVerify.Desc)
			}
			var stats []string
			if u.Fans > 0 {
				stats = append(stats, formatChineseCount(u.Fans)+"粉丝")
			}
			if u.Videos > 0 {
				stats = append(stats, fmt.Sprintf("%d视频", u.Videos))
			}
			out = append(out, VideoSearchItem{
				Platform:    "bilibili",
				Type:        "channel",
				ID:          midStr,
				Title:       stripHTMLAndUnescape(u.Uname),
				URL:         spaceURL,
				FeedURL:     spaceURL,
				Thumbnail:   normalizeMediaURL(u.Upic),
				Description: stripHTMLAndUnescape(desc),
				Stats:       strings.Join(stats, " · "),
			})
			if len(out) >= limit {
				break
			}
		}
		return out, nil
	}

	var doc struct {
		Data struct {
			Result []struct {
				BVID        string `json:"bvid"`
				Title       string `json:"title"`
				Author      string `json:"author"`
				MID         int64  `json:"mid"`
				Pic         string `json:"pic"`
				Duration    string `json:"duration"`
				Play        int64  `json:"play"`
				PubDate     int64  `json:"pubdate"`
				Description string `json:"description"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("解析 B站视频搜索结果失败: %w", err)
	}
	out := make([]VideoSearchItem, 0, len(doc.Data.Result))
	for _, v := range doc.Data.Result {
		bvid := strings.TrimSpace(v.BVID)
		if bvid == "" {
			continue
		}
		midStr := ""
		spaceURL := ""
		if v.MID > 0 {
			midStr = strconv.FormatInt(v.MID, 10)
			spaceURL = "https://space.bilibili.com/" + midStr
		}
		stats := ""
		if v.Play > 0 {
			stats = formatChineseCount(v.Play) + "播放"
		}
		pub := ""
		if v.PubDate > 0 {
			pub = time.Unix(v.PubDate, 0).Format("2006-01-02")
		}
		durText := strings.TrimSpace(v.Duration)
		out = append(out, VideoSearchItem{
			Platform:     "bilibili",
			Type:         "video",
			ID:           bvid,
			Title:        stripHTMLAndUnescape(v.Title),
			URL:          "https://www.bilibili.com/video/" + bvid,
			Thumbnail:    normalizeMediaURL(v.Pic),
			Author:       stripHTMLAndUnescape(v.Author),
			ChannelID:    midStr,
			ChannelURL:   spaceURL,
			ChannelFeed:  spaceURL,
			Description:  stripHTMLAndUnescape(v.Description),
			DurationS:    parseDurationText(durText),
			DurationText: durText,
			Stats:        stats,
			Published:    pub,
		})
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// fetchBilibiliChannel fetches a Bilibili UP's uploaded videos natively via WBI API,
// falling back to RSSHub if Bilibili risk control rejects the native request.
func (m *Module) fetchBilibiliChannel(ctx context.Context, mid string) (*parsedFeed, error) {
	pf, nativeErr := m.fetchBilibiliChannelNative(ctx, mid)
	if nativeErr == nil {
		return pf, nil
	}
	rsshubURL := m.rsshubBase() + "/bilibili/user/video/" + mid
	_, fallbackPF, fbErr := resolveFeed(ctx, m.httpClientFor(ctx, shouldUseProxyForURL(rsshubURL)), rsshubURL)
	if fbErr == nil {
		if fallbackPF.SiteURL == "" {
			fallbackPF.SiteURL = "https://space.bilibili.com/" + mid
		}
		return fallbackPF, nil
	}
	return nil, nativeErr
}

func (m *Module) fetchBilibiliChannelNative(ctx context.Context, mid string) (*parsedFeed, error) {
	params := url.Values{}
	params.Set("mid", mid)
	params.Set("ps", "30")
	params.Set("pn", "1")
	params.Set("order", "pubdate")

	referer := "https://space.bilibili.com/" + mid + "/video"
	body, code, msg, err := m.biliWBIGet(ctx, "/x/space/wbi/arc/search", params, referer)
	if err != nil {
		return nil, err
	}
	if code != 0 {
		if msg == "" {
			msg = fmt.Sprintf("错误码 %d", code)
		}
		return nil, fmt.Errorf("B站投稿接口返回错误（%s）", msg)
	}
	var doc struct {
		Data struct {
			List struct {
				VList []struct {
					BVID        string `json:"bvid"`
					Title       string `json:"title"`
					Author      string `json:"author"`
					Pic         string `json:"pic"`
					Length      string `json:"length"`
					Created     int64  `json:"created"`
					Description string `json:"description"`
				} `json:"vlist"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return nil, fmt.Errorf("解析 B站投稿列表失败: %w", err)
	}

	spaceURL := "https://space.bilibili.com/" + mid
	pf := &parsedFeed{
		SiteURL:  spaceURL,
		Articles: make([]store.RSSArticle, 0, len(doc.Data.List.VList)),
	}
	for _, v := range doc.Data.List.VList {
		bvid := strings.TrimSpace(v.BVID)
		if bvid == "" {
			continue
		}
		if pf.Title == "" && strings.TrimSpace(v.Author) != "" {
			pf.Title = strings.TrimSpace(v.Author)
		}
		videoURL := "https://www.bilibili.com/video/" + bvid
		pic := normalizeMediaURL(v.Pic)
		desc := strings.TrimSpace(v.Description)
		var content string
		if desc != "" {
			content = "<p>" + html.EscapeString(desc) + "</p>"
		}
		art := store.RSSArticle{
			GUID:      videoURL,
			URL:       videoURL,
			Title:     strings.TrimSpace(v.Title),
			Author:    strings.TrimSpace(v.Author),
			Image:     pic,
			MediaKind: "video",
			VideoID:   "bilibili:" + bvid,
			DurationS: parseDurationText(v.Length),
			Summary:   desc,
			Content:   content,
		}
		if v.Created > 0 {
			t := time.Unix(v.Created, 0).UTC()
			art.PublishedAt = &t
		}
		pf.Articles = append(pf.Articles, art)
	}
	if pf.Title == "" {
		if name := m.fetchBilibiliCardName(ctx, mid); name != "" {
			pf.Title = name
		} else {
			pf.Title = "B站 UP 主 " + mid
		}
	}
	return pf, nil
}

func (m *Module) fetchBilibiliCardName(ctx context.Context, mid string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, m.biliAPIBase()+"/x/web-interface/card?mid="+url.QueryEscape(mid), nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", browserUA)
	req.Header.Set("Referer", "https://www.bilibili.com/")
	resp, err := m.httpClientFor(ctx, false).Do(req)
	if err != nil || resp.StatusCode >= 400 {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return ""
	}
	defer resp.Body.Close()
	var doc struct {
		Data struct {
			Card struct {
				Name string `json:"name"`
			} `json:"card"`
		} `json:"data"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&doc) == nil {
		return strings.TrimSpace(doc.Data.Card.Name)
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

func stripHTMLAndUnescape(s string) string {
	clean := vttTagRe.ReplaceAllString(s, "")
	return strings.TrimSpace(html.UnescapeString(clean))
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

func formatChineseCount(n int64) string {
	switch {
	case n >= 100000000:
		return fmt.Sprintf("%.1f亿", float64(n)/100000000)
	case n >= 10000:
		return fmt.Sprintf("%.1f万", float64(n)/10000)
	default:
		return strconv.FormatInt(n, 10)
	}
}
