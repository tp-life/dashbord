package rss

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func newTestRSSModule(t *testing.T) (*Module, *store.Store) {
	t.Helper()
	st := openStore(t)
	return New(st), st
}

func TestExtractAssignedJSON(t *testing.T) {
	htmlDoc := `<script>var ytInitialData = {"title":"hello }; world","nested":{"ok":true}};</script>`
	got := extractAssignedJSON(htmlDoc, []string{"var ytInitialData ="})
	if got != `{"title":"hello }; world","nested":{"ok":true}}` {
		t.Fatalf("extractAssignedJSON = %q", got)
	}
}

func TestVideoSearch_YouTube_VideosAndChannels(t *testing.T) {
	mod, st := newTestRSSModule(t)

	ytSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sp := r.URL.Query().Get("sp")
		if sp == "EgIQAg==" {
			// Channel search response
			payload := `{
				"contents": {
					"twoColumnSearchResultsRenderer": {
						"primaryContents": {
							"sectionListRenderer": {
								"contents": [{
									"itemSectionRenderer": {
										"contents": [{
											"channelRenderer": {
												"channelId": "UCsBjURrPoezykLs9EqgamOA",
												"title": {"simpleText": "Fireship"},
												"thumbnail": {"thumbnails": [{"url": "//yt3.googleusercontent.com/fireship.jpg"}]},
												"subscriberCountText": {"simpleText": "@Fireship"},
												"videoCountText": {"simpleText": "3.5M subscribers"},
												"descriptionSnippet": {"runs": [{"text": "High-intensity code tutorials"}]},
												"navigationEndpoint": {"browseEndpoint": {"browseId": "UCsBjURrPoezykLs9EqgamOA", "canonicalBaseUrl": "/@Fireship"}}
											}
										}]
									}
								}]
							}
						}
					}
				}
			}`
			_, _ = w.Write([]byte(`<html><script>var ytInitialData = ` + payload + `;</script></html>`))
			return
		}
		// Video search response
		payload := `{
			"contents": {
				"twoColumnSearchResultsRenderer": {
					"primaryContents": {
						"sectionListRenderer": {
							"contents": [{
								"itemSectionRenderer": {
									"contents": [{
										"videoRenderer": {
											"videoId": "dQw4w9WgXcQ",
											"title": {"runs": [{"text": "Go in 100 Seconds"}]},
											"thumbnail": {"thumbnails": [{"url": "https://i.ytimg.com/vi/dQw4w9WgXcQ/hqdefault.jpg"}]},
											"lengthText": {"simpleText": "02:35"},
											"shortViewCountText": {"simpleText": "1.2M views"},
											"publishedTimeText": {"simpleText": "1 year ago"},
											"ownerText": {"runs": [{"text": "Fireship", "navigationEndpoint": {"browseEndpoint": {"browseId": "UCsBjURrPoezykLs9EqgamOA", "canonicalBaseUrl": "/@Fireship"}}}]}
										}
									}]
								}
							}]
						}
					}
				}
			}
		}`
		_, _ = w.Write([]byte(`<html><script>var ytInitialData = ` + payload + `;</script></html>`))
	}))
	defer ytSrv.Close()

	mod.youtubeBaseURL = ytSrv.URL

	// Pre-subscribe Fireship YT channel & pre-add YT video to verify state annotations.
	_, err := st.CreateRSSFeed(store.RSSFeed{
		Kind:  store.FeedKindYouTube,
		URL:   "https://www.youtube.com/feeds/videos.xml?channel_id=UCsBjURrPoezykLs9EqgamOA",
		Title: "Fireship",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertPastedVideo("youtube", "dQw4w9WgXcQ", "https://www.youtube.com/watch?v=dQw4w9WgXcQ", "Go in 100 Seconds", "Fireship", "", 155); err != nil {
		t.Fatal(err)
	}

	router := chi.NewRouter()
	mod.Mount(router)

	// 1. Video search (platform=youtube)
	req := httptest.NewRequest(http.MethodGet, "/rss/video/search?q=go&platform=youtube&type=video", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("video search status = %d body=%s", rec.Code, rec.Body.String())
	}
	var vRes struct {
		Items  []VideoSearchItem `json:"items"`
		Errors map[string]string `json:"errors"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &vRes); err != nil {
		t.Fatal(err)
	}
	if len(vRes.Items) != 1 || len(vRes.Errors) != 0 {
		t.Fatalf("expected 1 item & 0 errors, got items=%+v errors=%+v", vRes.Items, vRes.Errors)
	}
	ytVid := vRes.Items[0]
	if ytVid.Platform != "youtube" || ytVid.ID != "dQw4w9WgXcQ" || ytVid.DurationS != 155 || !ytVid.Subscribed || !ytVid.Added {
		t.Fatalf("unexpected yt video item: %+v", ytVid)
	}

	// 2. Channel search (platform=all falls back to YouTube)
	req2 := httptest.NewRequest(http.MethodGet, "/rss/video/search?q=go&platform=all&type=channel", nil)
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("channel search status = %d", rec2.Code)
	}
	var cRes struct {
		Items []VideoSearchItem `json:"items"`
	}
	if err := json.Unmarshal(rec2.Body.Bytes(), &cRes); err != nil {
		t.Fatal(err)
	}
	if len(cRes.Items) != 1 {
		t.Fatalf("expected 1 channel item, got %+v", cRes.Items)
	}
	if cRes.Items[0].Platform != "youtube" || !cRes.Items[0].Subscribed || cRes.Items[0].FeedURL != "https://www.youtube.com/feeds/videos.xml?channel_id=UCsBjURrPoezykLs9EqgamOA" {
		t.Fatalf("unexpected yt channel: %+v", cRes.Items[0])
	}

	// 3. Bilibili platform & channel subscription are rejected
	req3 := httptest.NewRequest(http.MethodGet, "/rss/video/search?q=go&platform=bilibili&type=video", nil)
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for removed bilibili platform, got %d", rec3.Code)
	}
	if _, err := mod.Subscribe(context.Background(), subscribeReq{
		Kind: store.FeedKindBilibili,
		URL:  "https://space.bilibili.com/123456",
	}); err == nil {
		t.Fatal("expected error when subscribing bilibili channel")
	}
}

func TestRSSProxyResolverRouting(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		_, _ = w.Write([]byte(`<html><script>var ytInitialData = {"contents":{"twoColumnSearchResultsRenderer":{"primaryContents":{"sectionListRenderer":{"contents":[]}}}}};</script></html>`))
	}))
	defer proxySrv.Close()

	mod, _ := newTestRSSModule(t)
	mod.ProxyResolver = func(context.Context) (string, error) {
		return strings.TrimPrefix(proxySrv.URL, "http://"), nil
	}
	// Use plain http target URL so net/http sends request directly to HTTP proxy without CONNECT tunneling.
	mod.youtubeBaseURL = "http://youtube.test.invalid"

	if _, err := mod.searchYouTube(context.Background(), "golang", "video", 5); err != nil {
		t.Fatalf("searchYouTube via proxy failed: %v", err)
	}
	if proxyHits.Load() != 1 {
		t.Fatalf("expected 1 proxy hit for YouTube search, got %d", proxyHits.Load())
	}
}
