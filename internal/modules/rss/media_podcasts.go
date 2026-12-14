package rss

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"
)

// 转写学习 picker (docs/plans/clipper.md §3.8): recent episodes of subscribed podcasts and of the
// built-in podcast catalogue. Nothing here is stored: a catalogue feed is fetched on demand and
// only the episode the user picks becomes a study entry (POST /rss/media/study).

const maxPickerEpisodes = 15

type podcastSource struct {
	FeedID   string `json:"feed_id,omitempty"`
	Name     string `json:"name"`
	URL      string `json:"url"`
	Language string `json:"language,omitempty"`
	Episodes int    `json:"episodes,omitempty"`
}

// handleMediaPodcasts: GET /rss/media/podcasts?q= — subscribed podcasts and catalogue podcasts.
func (m *Module) handleMediaPodcasts(w http.ResponseWriter, r *http.Request) {
	q := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	match := func(s ...string) bool {
		if q == "" {
			return true
		}
		for _, v := range s {
			if strings.Contains(strings.ToLower(v), q) {
				return true
			}
		}
		return false
	}
	counts, err := m.st.PodcastFeedIDs()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	feeds, err := m.st.ListRSSFeeds()
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	subscribed := []podcastSource{}
	subURL := map[string]bool{}
	for _, f := range feeds {
		subURL[f.URL] = true
		if n := counts[f.ID]; n > 0 && match(f.Title, f.URL) {
			subscribed = append(subscribed, podcastSource{FeedID: f.ID, Name: f.Title, URL: f.URL, Episodes: n})
		}
	}
	catalogOnce.Do(loadCatalog)
	cat := []podcastSource{}
	for _, c := range catalog {
		if c.Kind == "podcast" && !subURL[c.URL] && match(c.Name, c.URL) {
			cat = append(cat, podcastSource{Name: c.Name, URL: c.URL, Language: c.Language})
		}
	}
	sort.SliceStable(cat, func(i, j int) bool { return cat[i].Language == "zh" && cat[j].Language != "zh" })
	if len(cat) > 60 {
		cat = cat[:60]
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"subscribed": subscribed, "catalog": cat})
}

type pickerEpisode struct {
	ArticleID   string     `json:"article_id,omitempty"`
	Title       string     `json:"title"`
	URL         string     `json:"url,omitempty"`
	Audio       string     `json:"audio"`
	Image       string     `json:"image,omitempty"`
	DurationS   int        `json:"duration_s,omitempty"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	// StudyID is the existing study entry for this episode, if any.
	StudyID string `json:"study_id,omitempty"`
}

// handleMediaEpisodes: GET /rss/media/episodes?feed_id= | ?url= — the latest episodes with audio.
func (m *Module) handleMediaEpisodes(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	var (
		title string
		eps   []pickerEpisode
		err   error
	)
	if id := q.Get("feed_id"); id != "" {
		title, eps, err = m.subscribedEpisodes(id)
	} else if u := strings.TrimSpace(q.Get("url")); u != "" {
		title, eps, err = m.catalogEpisodes(r.Context(), u)
	} else {
		err = errors.New("需要 feed_id 或 url")
	}
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeStoreErr(w, err)
			return
		}
		httpx.WriteErr(w, http.StatusBadGateway, err)
		return
	}
	ids := make([]string, len(eps))
	for i, e := range eps {
		ids[i] = audioMediaID(e.Audio)
	}
	if done, err := m.st.StudiedMediaIDs("audio", ids); err == nil {
		for i := range eps {
			eps[i].StudyID = done[ids[i]]
		}
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"title": title, "episodes": eps})
}

func (m *Module) subscribedEpisodes(feedID string) (string, []pickerEpisode, error) {
	f, err := m.st.GetRSSFeed(feedID)
	if err != nil {
		return "", nil, err
	}
	arts, err := m.st.ListRSSArticles(store.RSSFilter{FeedID: feedID, Limit: 100})
	if err != nil {
		return "", nil, err
	}
	out := []pickerEpisode{}
	for _, a := range arts {
		if a.Audio == "" {
			continue
		}
		out = append(out, pickerEpisode{ArticleID: a.ID, Title: a.Title, URL: a.URL, Audio: a.Audio, Image: a.Image, DurationS: a.DurationS, PublishedAt: a.PublishedAt})
		if len(out) == maxPickerEpisodes {
			break
		}
	}
	return f.Title, out, nil
}

// catalogEpisodes fetches a podcast feed that is not subscribed; a subscribed one is read locally.
func (m *Module) catalogEpisodes(ctx context.Context, feedURL string) (string, []pickerEpisode, error) {
	if feeds, err := m.st.ListRSSFeeds(); err == nil {
		for _, f := range feeds {
			if f.URL == feedURL {
				return m.subscribedEpisodes(f.ID)
			}
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	_, pf, err := resolveFeed(ctx, m.ClientFor(ctx, feedURL), feedURL)
	if err != nil {
		return "", nil, err
	}
	out := []pickerEpisode{}
	for _, a := range pf.Articles {
		if a.Audio == "" {
			continue
		}
		out = append(out, pickerEpisode{Title: a.Title, URL: a.URL, Audio: a.Audio, Image: a.Image, DurationS: a.DurationS, PublishedAt: a.PublishedAt})
		if len(out) == maxPickerEpisodes {
			break
		}
	}
	if len(out) == 0 {
		return pf.Title, nil, errors.New("这个订阅里没有带音频的单集")
	}
	return pf.Title, out, nil
}
