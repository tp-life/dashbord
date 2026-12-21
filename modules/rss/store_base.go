package rss

import (
	"bytes"
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/tp-life/dashbord/pkg/workbench/httpx"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
)

// SyncModRSS is the canonical sync module ID for rss.
const SyncModRSS = "rss"

// TypeRSSChanged is the live event type emitted when RSS feeds/articles/annotations change.
const TypeRSSChanged = "rss.changed"

// ErrNotFound is returned when a requested RSS entity does not exist.
var ErrNotFound = errors.New("not found")

// ErrAINotConfigured is returned when no AI provider is configured.
var ErrAINotConfigured = errors.New("AI 尚未配置")

// ErrASRNotConfigured is returned when no speech-to-text provider is configured.
var ErrASRNotConfigured = errors.New("语音转文字尚未配置")

// MaxASRBytes caps downloaded media audio size sent to ASR (25 MB).
const MaxASRBytes = 25 << 20

// BookAnnotationPatch is the shared highlight/note patch payload.
type BookAnnotationPatch struct {
	Color *string `json:"color"`
	Style *string `json:"style"`
	Note  *string `json:"note"`
}

// ErrTokenScope is returned by TokenVerifier when a token is valid but lacks the requested scope.
var ErrTokenScope = errors.New("token lacks required scope")

const (
	bookExactMax   = 4000
	bookContextMax = 48
	bookNoteMax    = 20000
)

var (
	BookColors = []string{"yellow", "green", "blue", "purple", "red"}
	BookStyles = []string{"highlight", "underline", "squiggly"}
)

type rowScanner interface {
	Scan(dest ...any) error
}

// LLMMessage is one chat turn passed to LLMStreamer.
type LLMMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// LLMRequest is the prompt payload passed to LLMStreamer.
type LLMRequest struct {
	System    string
	Messages  []LLMMessage
	MaxTokens int
}

// LLMResult is the completed response returned by LLMStreamer.
type LLMResult struct {
	Text  string
	Model string
}

// ASRSegment is one timed subtitle segment returned by speech-to-text transcription.
type ASRSegment struct {
	Start float64 `json:"start"`
	End   float64 `json:"end"`
	Text  string  `json:"text"`
}

// LLMStreamer decouples rss from flagship internal/ai (chat, digest, video summary, ASR).
type LLMStreamer interface {
	Configured() bool
	Stream(ctx context.Context, req LLMRequest, onDelta func(string)) (LLMResult, error)
	ASRConfigured() bool
	TranscribeFile(ctx context.Context, path, lang string) ([]ASRSegment, string, error)
}

// CreatedNote is the minimal note representation returned by NoteSink.
type CreatedNote struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Content string `json:"content,omitempty"`
}

// CollectItemRef is the minimal collect item metadata needed by media_study.go.
type CollectItemRef struct {
	ID          string
	Kind        string
	Title       string
	URL         string
	SourceLabel string
	FileSHA256  string
	FileName    string
	FileMIME    string
	Meta        map[string]any
}

// CollectItemSource decouples rss media study from collect's database tables.
type CollectItemSource interface {
	GetCollectItem(id string) (*CollectItemRef, error)
}

// TokenVerifier verifies inbound push webhook API tokens (decouples from flagship api_tokens).
type TokenVerifier interface {
	VerifyAPIToken(rawToken, scope string) error
}

// ReadingChatTurn represents one turn in a per-device article reading conversation.
type ReadingChatTurn struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	Quote   string `json:"quote,omitempty"`
}

// RSSChatSubject returns the reading_chats subject key for an RSS article.
func RSSChatSubject(articleID string) string { return "rss:" + articleID }

type sseWriter struct {
	w http.ResponseWriter
	f http.Flusher
}

func startSSE(w http.ResponseWriter) *sseWriter {
	f, ok := w.(http.Flusher)
	if !ok {
		httpx.WriteErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return nil
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	f.Flush()
	return &sseWriter{w: w, f: f}
}

func (s *sseWriter) Send(payload any) {
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(s.w, "data: %s\n\n", b)
	s.f.Flush()
}

func (s *sseWriter) Delta(text string) {
	s.Send(map[string]string{"delta": text})
}

func (s *sseWriter) Finish(res LLMResult, err error) {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return
		}
		s.Send(map[string]string{"error": err.Error()})
		return
	}
	s.Send(map[string]any{"done": true, "model": res.Model})
}

// Store owns rss's SQLite persistence over *wbstore.Store.
type Store struct {
	wb *wbstore.Store

	// Legacy table name overrides for flagship compatibility (empty => standalone "rss_*" names).
	ChatsTable             string
	VideoSubtitlesTable    string
	VideoAISummariesTable  string
	VideoTranslationsTable string

	// CollectedSources optionally returns the set of "rss:*" sources protected from pruning.
	CollectedSources func() map[string]bool
}

// NewStore creates an rss Store bound to wb.
func NewStore(wb *wbstore.Store) *Store {
	return &Store{wb: wb}
}

// Workbench returns the underlying kernel store.
func (s *Store) Workbench() *wbstore.Store { return s.wb }

func (s *Store) db() *sql.DB { return s.wb.DB() }

func (s *Store) cacheDB() *sql.DB { return s.wb.CacheDB() }

func (s *Store) chatsTable() string {
	if s.ChatsTable != "" {
		return s.ChatsTable
	}
	return "rss_chats"
}

func (s *Store) videoSubtitlesTable() string {
	if s.VideoSubtitlesTable != "" {
		return s.VideoSubtitlesTable
	}
	return "rss_video_subtitles"
}

func (s *Store) videoAISummariesTable() string {
	if s.VideoAISummariesTable != "" {
		return s.VideoAISummariesTable
	}
	return "rss_video_ai_summaries"
}

func (s *Store) videoTranslationsTable() string {
	if s.VideoTranslationsTable != "" {
		return s.VideoTranslationsTable
	}
	return "rss_video_subtitle_translations"
}

func (s *Store) recordSyncChange(entityType, entityID string, deleted bool) {
	_ = s.wb.RecordSyncChange(SyncModRSS, entityType, entityID, deleted)
}

func (s *Store) getSettingJSON(key string, dst any) (bool, error) {
	raw, ok, err := s.wb.GetSetting(key)
	if err != nil || !ok || raw == "" {
		return false, err
	}
	if err := json.Unmarshal([]byte(raw), dst); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Store) saveSettingJSON(key string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.wb.PutSetting(key, string(b), false)
}

// CollectRSSSource returns the canonical cross-module source key for an RSS article in collect.
func CollectRSSSource(feedKind, feedURL, guid string) string {
	return "rss:" + RSSArticleSyncID(feedKind, feedURL, guid)
}

func (s *Store) incrementalVacuumCache(pages int) {
	cdb := s.cacheDB()
	if cdb == nil {
		return
	}
	pragma := `PRAGMA incremental_vacuum`
	if pages > 0 {
		pragma = fmt.Sprintf(`PRAGMA incremental_vacuum(%d)`, pages)
	}
	if rows, err := cdb.Query(pragma); err == nil {
		for rows.Next() {
		}
		_ = rows.Close()
	}
	_, _ = cdb.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
}

// RSSFeedSyncID returns the deterministic UUIDv5 sync entity ID for an RSS feed.
func RSSFeedSyncID(kind, feedURL string) string {
	return wbstore.SyncDeterministicUUID5("rss-feed", kind, feedURL)
}

// RSSArticleSyncID returns the deterministic UUIDv5 sync entity ID for an RSS article.
func RSSArticleSyncID(kind, feedURL, guid string) string {
	return wbstore.SyncDeterministicUUID5("rss-article", kind, feedURL, guid)
}

// GetReadingChat returns the saved AI companion conversation for subject (local-only).
func (s *Store) GetReadingChat(subject string) ([]ReadingChatTurn, error) {
	var raw string
	err := s.db().QueryRow(`SELECT turns FROM `+s.chatsTable()+` WHERE subject=?`, subject).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return []ReadingChatTurn{}, nil
	}
	if err != nil {
		return nil, err
	}
	var turns []ReadingChatTurn
	if err := json.Unmarshal([]byte(raw), &turns); err != nil {
		return []ReadingChatTurn{}, nil
	}
	if turns == nil {
		turns = []ReadingChatTurn{}
	}
	return turns, nil
}

// SaveReadingChat persists the AI companion conversation for subject (local-only, never synced).
func (s *Store) SaveReadingChat(subject string, turns []ReadingChatTurn) error {
	if len(turns) == 0 {
		return s.DeleteReadingChat(subject)
	}
	raw, err := json.Marshal(turns)
	if err != nil {
		return err
	}
	_, err = s.db().Exec(`INSERT INTO `+s.chatsTable()+` (subject, turns, updated_at) VALUES (?, ?, CURRENT_TIMESTAMP)
		ON CONFLICT(subject) DO UPDATE SET turns=excluded.turns, updated_at=excluded.updated_at`, subject, string(raw))
	return err
}

// DeleteReadingChat removes the saved AI companion conversation for subject.
func (s *Store) DeleteReadingChat(subject string) error {
	_, err := s.db().Exec(`DELETE FROM `+s.chatsTable()+` WHERE subject=?`, subject)
	return err
}

func gzipCompress(s string) ([]byte, error) {
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write([]byte(s)); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func gzipDecompress(b []byte) (string, error) {
	if len(b) == 0 {
		return "", nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		return "", err
	}
	defer zr.Close()
	out, err := io.ReadAll(zr)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func lastRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[len(r)-n:])
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func pick(v string, allowed []string) string {
	for _, a := range allowed {
		if v == a {
			return v
		}
	}
	return allowed[0]
}

func roundPct(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		v = 1
	}
	return math.Round(v*10000) / 10000
}

func likeArg(q string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return "%" + r.Replace(q) + "%"
}
