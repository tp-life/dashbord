package rss

import (
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

func (s *Store) GetRSSLocalSettings() (RSSLocalSettings, error) {
	var cfg RSSLocalSettings
	_, err := s.getSettingJSON(rssLocalSettingsKey, &cfg)
	return cfg, err
}

func (s *Store) SaveRSSLocalSettings(cfg RSSLocalSettings) error {
	// Strictly machine-local (yt-dlp binary path); NEVER calls RecordSyncChange.
	cfg.YtDlpPath = strings.TrimSpace(cfg.YtDlpPath)
	return s.saveSettingJSON(rssLocalSettingsKey, cfg)
}

// VideoGUID returns the deterministic GUID for a pasted video so two offline devices pasting
// the same video converge to a single entry without duplicates.
func VideoGUID(platform, videoID string) string {
	return wbstore.SyncDeterministicUUID5("video", strings.ToLower(strings.TrimSpace(platform)), strings.TrimSpace(videoID))
}

// EnsureVideoInboxFeed creates (if absent) and returns the built-in "单个视频" feed.
func (s *Store) EnsureVideoInboxFeed() (*RSSFeed, error) {
	if f, err := s.FindRSSFeed(FeedKindVideoInbox, VideoInboxURL); err == nil {
		return f, nil
	}
	f, err := s.CreateRSSFeed(RSSFeed{
		Kind:     FeedKindVideoInbox,
		URL:      VideoInboxURL,
		Title:    "单个视频",
		Folder:   "视频",
		FullText: FullTextNever,
	})
	if err != nil {
		if existing, e2 := s.FindRSSFeed(FeedKindVideoInbox, VideoInboxURL); e2 == nil {
			return existing, nil
		}
		return nil, err
	}
	return f, nil
}

// UpsertPastedVideo adds or updates a single pasted video inside the built-in video_inbox feed
// and records its sync change using the deterministic natural key.
func (s *Store) UpsertPastedVideo(platform, videoID, url, title, author, thumb string, durationS int) (*RSSArticle, error) {
	return s.UpsertStudyMedia(StudyMedia{Platform: platform, MediaID: videoID, URL: url, Title: title, Author: author, Image: thumb, DurationS: durationS})
}

// StudyMedia is something to study in the video workbench: a
// YouTube / Bilibili video (MediaKind video), a podcast episode or direct audio link
// (platform audio, MediaKind audio, Audio = its URL) or a 收藏 audio / video file (platform
// collect, MediaID = the item ID, Audio = /api/collect/blobs/<sha>).
type StudyMedia struct {
	Platform  string
	MediaID   string
	URL       string
	Title     string
	Author    string
	Image     string
	DurationS int
	MediaKind string // video (default) | audio
	Audio     string // playable media URL for audio / collect entries
}

// UpsertStudyMedia adds or updates an entry in the built-in video_inbox feed. The GUID is
// deterministic (VideoGUID), so two devices adding the same media offline converge on one entry.
func (s *Store) UpsertStudyMedia(sm StudyMedia) (*RSSArticle, error) {
	platform, videoID, url, title, author, thumb, durationS := sm.Platform, sm.MediaID, sm.URL, sm.Title, sm.Author, sm.Image, sm.DurationS
	kind := sm.MediaKind
	if kind != "audio" {
		kind = "video"
	}
	feed, err := s.EnsureVideoInboxFeed()
	if err != nil {
		return nil, err
	}
	guid := VideoGUID(platform, videoID)
	vidKey := strings.ToLower(platform) + ":" + videoID
	now := time.Now().UTC().Truncate(time.Second)

	var existingID string
	err = s.db().QueryRow(`SELECT id FROM rss_articles WHERE feed_id=? AND guid=?`, feed.ID, guid).Scan(&existingID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		aid := uuid.NewString()
		_, err = s.db().Exec(`
			INSERT INTO rss_articles (id, feed_id, guid, url, title, author, sort_at, image, audio, media_kind, video_id, duration_s, summary, content, created_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?)
		`, aid, feed.ID, guid, url, clipRunes(title, maxArticleRunes), author, now, thumb, sm.Audio, kind, vidKey, durationS, now)
		if err != nil {
			return nil, err
		}
		existingID = aid
	case err != nil:
		return nil, err
	default:
		_, err = s.db().Exec(`
			UPDATE rss_articles SET url=?, title=CASE WHEN ?!='' THEN ? ELSE title END, author=CASE WHEN ?!='' THEN ? ELSE author END,
				image=CASE WHEN ?!='' THEN ? ELSE image END, duration_s=CASE WHEN ?>0 THEN ? ELSE duration_s END,
				audio=CASE WHEN ?!='' THEN ? ELSE audio END
			WHERE id=?
		`, url, title, clipRunes(title, maxArticleRunes), author, author, thumb, thumb, durationS, durationS, sm.Audio, sm.Audio, existingID)
		if err != nil {
			return nil, err
		}
	}
	s.recordSyncChange("article_state", RSSArticleSyncID(FeedKindVideoInbox, VideoInboxURL, guid), false)
	return s.GetRSSArticle(existingID)
}

// ---------------------------------------------------------------- video cache.db helpers (NOT synced)

type VideoSubtitleCache struct {
	VideoKey   string
	Lang       string
	SegmentsGz []byte
	Status     string // ok | none | error
	FetchedAt  int64
}

func (s *Store) GetVideoSubtitleCache(videoKey string) (*VideoSubtitleCache, error) {
	if s.cacheDB() == nil {
		return nil, ErrNotFound
	}
	var c VideoSubtitleCache
	err := s.cacheDB().QueryRow(`SELECT video_key, lang, segments_gz, status, fetched_at FROM `+s.videoSubtitlesTable()+` WHERE video_key=?`, videoKey).
		Scan(&c.VideoKey, &c.Lang, &c.SegmentsGz, &c.Status, &c.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

func (s *Store) SaveVideoSubtitleCache(c VideoSubtitleCache) error {
	if s.cacheDB() == nil {
		return nil
	}
	if c.FetchedAt == 0 {
		c.FetchedAt = time.Now().UTC().Unix()
	}
	if c.SegmentsGz == nil {
		c.SegmentsGz = []byte{}
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO `+s.videoSubtitlesTable()+` (video_key, lang, segments_gz, status, fetched_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(video_key) DO UPDATE SET lang=excluded.lang, segments_gz=excluded.segments_gz, status=excluded.status, fetched_at=excluded.fetched_at
	`, c.VideoKey, c.Lang, c.SegmentsGz, c.Status, c.FetchedAt)
	return err
}

func (s *Store) GetVideoSummaryCache(cacheKey string) (string, string, int64, error) {
	if s.cacheDB() == nil {
		return "", "", 0, ErrNotFound
	}
	var raw, model string
	var at int64
	err := s.cacheDB().QueryRow(`SELECT summary_json, model, created_at FROM `+s.videoAISummariesTable()+` WHERE cache_key=?`, cacheKey).Scan(&raw, &model, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", 0, ErrNotFound
	}
	return raw, model, at, err
}

func (s *Store) SaveVideoSummaryCache(cacheKey, summaryJSON, model string) error {
	if s.cacheDB() == nil {
		return nil
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO `+s.videoAISummariesTable()+` (cache_key, summary_json, model, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(cache_key) DO UPDATE SET summary_json=excluded.summary_json, model=excluded.model, created_at=excluded.created_at
	`, cacheKey, summaryJSON, model, time.Now().UTC().Unix())
	return err
}

// VideoSubtitleTranslation is a cached AI translation of a video's subtitles, aligned to the
// source segments by index. Sync (AGENTS.md 1.1-3): excluded — cache.db, regenerable; SourceHash
// ties it to the subtitles it was made from.
type VideoSubtitleTranslation struct {
	VideoKey   string
	TargetLang string
	SourceHash string
	Texts      map[int]string // segment index → translated text
	Done       bool
	Model      string
	UpdatedAt  int64
}

func (s *Store) GetVideoSubtitleTranslation(videoKey, lang string) (*VideoSubtitleTranslation, error) {
	if s.cacheDB() == nil {
		return nil, ErrNotFound
	}
	t := VideoSubtitleTranslation{VideoKey: videoKey, TargetLang: lang}
	var gz []byte
	var done int
	err := s.cacheDB().QueryRow(`SELECT source_hash, segments_gz, done, model, updated_at FROM `+s.videoTranslationsTable()+` WHERE video_key=? AND target_lang=?`, videoKey, lang).
		Scan(&t.SourceHash, &gz, &done, &t.Model, &t.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	raw, err := gzipDecompress(gz)
	if err != nil {
		return nil, err
	}
	t.Texts = map[int]string{}
	if err := json.Unmarshal([]byte(raw), &t.Texts); err != nil {
		return nil, err
	}
	t.Done = done == 1
	return &t, nil
}

func (s *Store) SaveVideoSubtitleTranslation(t VideoSubtitleTranslation) error {
	if s.cacheDB() == nil {
		return errors.New("cache database unavailable")
	}
	raw, err := json.Marshal(t.Texts)
	if err != nil {
		return err
	}
	gz, err := gzipCompress(string(raw))
	if err != nil {
		return err
	}
	done := 0
	if t.Done {
		done = 1
	}
	_, err = s.cacheDB().Exec(`INSERT INTO `+s.videoTranslationsTable()+` (video_key, target_lang, source_hash, segments_gz, done, model, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(video_key, target_lang) DO UPDATE SET source_hash=excluded.source_hash, segments_gz=excluded.segments_gz, done=excluded.done, model=excluded.model, updated_at=excluded.updated_at`,
		t.VideoKey, t.TargetLang, t.SourceHash, gz, done, t.Model, time.Now().UTC().Unix())
	return err
}

// PodcastFeedIDs lists subscribed feeds that carry audio episodes (the 转写学习 picker), with
// the number of such episodes kept locally.
func (s *Store) PodcastFeedIDs() (map[string]int, error) {
	rows, err := s.db().Query(`SELECT a.feed_id, COUNT(*) FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id
		WHERE a.audio<>'' AND f.kind<>? GROUP BY a.feed_id`, FeedKindVideoInbox)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var id string
		var n int
		if err := rows.Scan(&id, &n); err != nil {
			return nil, err
		}
		out[id] = n
	}
	return out, rows.Err()
}

// StudiedMediaIDs reports which of the given video_inbox media keys (platform, media ID) already
// have a study entry, by their deterministic GUID.
func (s *Store) StudiedMediaIDs(platform string, ids []string) (map[string]string, error) {
	out := map[string]string{}
	for _, id := range ids {
		var aid string
		err := s.db().QueryRow(`SELECT a.id FROM rss_articles a JOIN rss_feeds f ON f.id=a.feed_id WHERE f.kind=? AND a.guid=?`,
			FeedKindVideoInbox, VideoGUID(platform, id)).Scan(&aid)
		if err == nil {
			out[id] = aid
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	return out, nil
}
