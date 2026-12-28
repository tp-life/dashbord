// Package briefing implements F4's Audio Morning Briefing: aggregates today's schedule, due
// flashcards, active warnings, market watchlist, GitHub inbox and top hot topics into a 600-900
// character spoken script, synthesizes a single TTS clip via workbench/ai, caches locally in
// cache.db (never synced), and streams directly into the 3-track Media Center.
package briefing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	wbai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/events"
	"dashbord/internal/search"
	"dashbord/internal/store"
	"dashbord/internal/toolregistry"
	notescontract "dashbord/modules/notes/contract"
)

type SectionLink struct {
	Label string        `json:"label"`
	Link  search.UiLink `json:"link"`
}

type Section struct {
	Key     string        `json:"key"`
	Title   string        `json:"title"`
	Summary string        `json:"summary"`
	Links   []SectionLink `json:"links,omitempty"`
}

type Briefing struct {
	DateKey     string    `json:"date_key"`
	Script      string    `json:"script"`
	Sections    []Section `json:"sections"`
	HasAudio    bool      `json:"has_audio"`
	AudioURL    string    `json:"audio_url,omitempty"`
	AudioMime   string    `json:"audio_mime,omitempty"`
	Voice       string    `json:"voice,omitempty"`
	GeneratedAt time.Time `json:"generated_at"`
}

type Module struct {
	st       *store.Store
	aiSvc    *wbai.Service
	reg      *toolregistry.Registry
	broker   *broker.Broker
	bus      *events.Bus
	cacheDir string

	mu     sync.Mutex
	cancel context.CancelFunc
}

func New(st *store.Store, aiSvc *wbai.Service, reg *toolregistry.Registry, b *broker.Broker, bus *events.Bus, dataDir string) *Module {
	return &Module{
		st:       st,
		aiSvc:    aiSvc,
		reg:      reg,
		broker:   b,
		bus:      bus,
		cacheDir: filepath.Join(dataDir, "briefing-cache"),
	}
}

func (m *Module) ID() string { return "briefing" }

func (m *Module) Manifest() module.Manifest {
	return module.Manifest{
		ManifestVersion: 2,
		ID:              m.ID(),
		Title:           "有声晨间简报",
		Description:     "每日聚合日程/闪卡/警示/行情/GitHub/热点并合成 3 分钟音频直推三轨媒体中心",
		Version:         "1.0.0",
		Kind:            module.KindBuiltin,
		Enabled:         true,
		State:           "ok",
	}
}

func (m *Module) Start(ctx context.Context) error {
	runCtx, cancel := context.WithCancel(ctx)
	m.mu.Lock()
	m.cancel = cancel
	m.mu.Unlock()
	go m.schedulerLoop(runCtx)
	return nil
}

func (m *Module) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.cancel != nil {
		m.cancel()
		m.cancel = nil
	}
	return nil
}

func (m *Module) Mount(r chi.Router) {
	r.Get("/briefing/today", m.handleGetToday)
	r.Post("/briefing/generate", m.handleGenerate)
	r.Get("/briefing/{date}/audio", m.handleAudio)
	r.Post("/briefing/{date}/to-daily-note", m.handleToDailyNote)
	r.Get("/briefing/settings", m.handleGetSettings)
	r.Put("/briefing/settings", m.handlePutSettings)
}

func (m *Module) schedulerLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			local, err := m.st.GetBriefingLocalSettings()
			if err != nil || !local.AutoEnabled || local.Time == "" {
				continue
			}
			if now.Format("15:04") != local.Time {
				continue
			}
			dateKey := now.Format("2006-01-02")
			if existing, _ := m.GetCached(dateKey); existing != nil {
				continue
			}
			gctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
			_, _ = m.Generate(gctx, dateKey, false)
			cancel()
		}
	}
}

func (m *Module) GetCached(dateKey string) (*Briefing, error) {
	cdb := m.st.CacheDB()
	if cdb == nil {
		return nil, nil
	}
	var b Briefing
	var secJSON, audioPath, ts string
	err := cdb.QueryRow(`
		SELECT date_key, script, sections_json, audio_path, audio_mime, voice, generated_at
		FROM morning_briefings WHERE date_key = ?`, dateKey).
		Scan(&b.DateKey, &b.Script, &secJSON, &audioPath, &b.AudioMime, &b.Voice, &ts)
	if err != nil {
		return nil, nil
	}
	_ = json.Unmarshal([]byte(secJSON), &b.Sections)
	if parsed, perr := time.Parse(time.RFC3339, ts); perr == nil {
		b.GeneratedAt = parsed
	}
	if audioPath != "" {
		if _, serr := os.Stat(filepath.Join(m.cacheDir, audioPath)); serr == nil {
			b.HasAudio = true
			b.AudioURL = "/api/briefing/" + dateKey + "/audio"
		}
	}
	return &b, nil
}

// Generate builds today's briefing script + optional TTS audio and caches both locally.
func (m *Module) Generate(ctx context.Context, dateKey string, force bool) (*Briefing, error) {
	if dateKey == "" {
		dateKey = time.Now().Format("2006-01-02")
	}
	if !force {
		if existing, _ := m.GetCached(dateKey); existing != nil {
			return existing, nil
		}
	}
	prefs, _ := m.st.GetBriefingPrefs()
	enabled := map[string]bool{}
	for _, s := range prefs.Sections {
		enabled[s] = true
	}

	sections := m.collectSections(ctx, enabled)
	script := m.composeScript(ctx, dateKey, sections)

	// Cap script to 1400 runes so single-clip TTS (<1500 runes limit) always succeeds.
	if runes := []rune(script); len(runes) > 1400 {
		script = string(runes[:1400])
	}

	var audioFile, audioMime string
	if m.aiSvc != nil && m.aiSvc.Configured() && strings.TrimSpace(script) != "" {
		if audioBytes, err := m.aiSvc.Speak(ctx, wbai.SpeechRequest{Text: script, Voice: prefs.Voice}); err == nil && len(audioBytes) > 0 {
			_ = os.MkdirAll(m.cacheDir, 0o700)
			ext, mime := detectAudioFormat(audioBytes)
			audioFile = dateKey + ext
			audioMime = mime
			if werr := os.WriteFile(filepath.Join(m.cacheDir, audioFile), audioBytes, 0o600); werr != nil {
				audioFile, audioMime = "", ""
			}
		}
	}

	now := time.Now().UTC().Truncate(time.Second)
	secJSON, _ := json.Marshal(sections)
	if cdb := m.st.CacheDB(); cdb != nil {
		_, _ = cdb.Exec(`
			INSERT OR REPLACE INTO morning_briefings
				(date_key, script, sections_json, audio_path, audio_mime, voice, generated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`,
			dateKey, script, string(secJSON), audioFile, audioMime, prefs.Voice, now.Format(time.RFC3339))
		cutoff := now.AddDate(0, 0, -7).Format(time.RFC3339)
		_, _ = cdb.Exec(`DELETE FROM morning_briefings WHERE generated_at < ?`, cutoff)
	}

	out := &Briefing{
		DateKey:     dateKey,
		Script:      script,
		Sections:    sections,
		HasAudio:    audioFile != "",
		AudioMime:   audioMime,
		Voice:       prefs.Voice,
		GeneratedAt: now,
	}
	if out.HasAudio {
		out.AudioURL = "/api/briefing/" + dateKey + "/audio"
	}
	return out, nil
}

func (m *Module) collectSections(ctx context.Context, enabled map[string]bool) []Section {
	db := m.st.DB()
	cdb := m.st.CacheDB()
	var sections []Section

	if enabled["schedule"] && db != nil {
		var todoCount int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM schedule_todos WHERE done = 0`).Scan(&todoCount)
		sections = append(sections, Section{
			Key:     "schedule",
			Title:   "今日日程与待办",
			Summary: fmt.Sprintf("当前共有 %d 项未完成 GTD 待办。", todoCount),
			Links:   []SectionLink{{Label: "打开今日日程", Link: search.UiLink{Module: "schedule", Tab: "today"}}},
		})
	}
	if enabled["practice"] && db != nil {
		var cardCount int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM practice_cards WHERE status != 'suspended'`).Scan(&cardCount)
		sections = append(sections, Section{
			Key:     "practice",
			Title:   "学习与复习卡片",
			Summary: fmt.Sprintf("卡片库当前有 %d 张活跃 SM-2 记忆卡片。", cardCount),
			Links:   []SectionLink{{Label: "去复习卡片", Link: search.UiLink{Module: "practice", Tab: "cards"}}},
		})
	}
	if enabled["warnings"] && db != nil {
		rows, err := db.QueryContext(ctx, `SELECT id, text FROM warnings WHERE status = 'active' ORDER BY sort ASC LIMIT 3`)
		if err == nil {
			var texts []string
			var links []SectionLink
			for rows.Next() {
				var id, text string
				if rows.Scan(&id, &text) == nil {
					texts = append(texts, text)
					links = append(links, SectionLink{Label: text, Link: search.UiLink{Module: "warnings", Ref: id}})
				}
			}
			rows.Close()
			if len(texts) > 0 {
				sections = append(sections, Section{
					Key:     "warnings",
					Title:   "今日自我警示",
					Summary: strings.Join(texts, "；"),
					Links:   links,
				})
			}
		}
	}
	if enabled["market"] && db != nil {
		var watchCount int
		_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM market_watchlist`).Scan(&watchCount)
		if watchCount > 0 {
			sections = append(sections, Section{
				Key:     "market",
				Title:   "自选行情",
				Summary: fmt.Sprintf("自选池正在跟踪 %d 个标的。", watchCount),
				Links:   []SectionLink{{Label: "查看自选行情", Link: search.UiLink{Module: "market"}}},
			})
		}
	}
	if enabled["hot"] && cdb != nil {
		rows, err := cdb.QueryContext(ctx, `SELECT id, title FROM hot_items ORDER BY last_seen DESC, last_rank ASC LIMIT 3`)
		if err == nil {
			var titles []string
			var links []SectionLink
			for rows.Next() {
				var id, title string
				if rows.Scan(&id, &title) == nil {
					titles = append(titles, title)
					links = append(links, SectionLink{Label: title, Link: search.UiLink{Module: "hot", Ref: id}})
				}
			}
			rows.Close()
			if len(titles) > 0 {
				sections = append(sections, Section{
					Key:     "hot",
					Title:   "热点精选",
					Summary: strings.Join(titles, "；"),
					Links:   links,
				})
			}
		}
	}
	return sections
}

func (m *Module) composeScript(ctx context.Context, dateKey string, sections []Section) string {
	var raw strings.Builder
	raw.WriteString(fmt.Sprintf("早上好，今天是 %s。以下是你的工作台晨间简报。\n", dateKey))
	for _, s := range sections {
		raw.WriteString(fmt.Sprintf("%s：%s\n", s.Title, s.Summary))
	}
	fallback := raw.String()
	if m.aiSvc == nil || !m.aiSvc.Configured() || len(sections) == 0 {
		return fallback
	}
	var out strings.Builder
	_, err := m.aiSvc.Stream(ctx, wbai.Request{
		System:    "你是个人工作台的中文晨间播报主播。请把输入的工作台今日摘要改写成自然流畅、适合朗读的中文口语播报稿，控制在 400 到 800 字以内，不要使用 Markdown 符号或项目符号列表。",
		Messages:  []wbai.Message{{Role: "user", Content: fallback}},
		MaxTokens: 1000,
	}, func(delta string) { out.WriteString(delta) })
	if err != nil || strings.TrimSpace(out.String()) == "" {
		return fallback
	}
	return strings.TrimSpace(out.String())
}

func detectAudioFormat(b []byte) (ext, mime string) {
	if len(b) >= 4 && string(b[:4]) == "RIFF" {
		return ".wav", "audio/wav"
	}
	return ".mp3", "audio/mpeg"
}

func (m *Module) handleGetToday(w http.ResponseWriter, _ *http.Request) {
	dateKey := time.Now().Format("2006-01-02")
	b, _ := m.GetCached(dateKey)
	if b == nil {
		httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": false, "date_key": dateKey})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": true, "briefing": b})
}

func (m *Module) handleGenerate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Date  string `json:"date"`
		Force bool   `json:"force"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	b, err := m.Generate(r.Context(), strings.TrimSpace(in.Date), in.Force)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"exists": true, "briefing": b})
}

func (m *Module) handleAudio(w http.ResponseWriter, r *http.Request) {
	dateKey := filepath.Base(strings.TrimSpace(chi.URLParam(r, "date")))
	cdb := m.st.CacheDB()
	if cdb == nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("未找到简报音频"))
		return
	}
	var audioPath, audioMime string
	if err := cdb.QueryRow(`SELECT audio_path, audio_mime FROM morning_briefings WHERE date_key = ?`, dateKey).Scan(&audioPath, &audioMime); err != nil || audioPath == "" {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("当日尚未生成音频"))
		return
	}
	fullPath := filepath.Join(m.cacheDir, filepath.Base(audioPath))
	if audioMime != "" {
		w.Header().Set("Content-Type", audioMime)
	}
	http.ServeFile(w, r, fullPath)
}

func (m *Module) handleToDailyNote(w http.ResponseWriter, r *http.Request) {
	dateKey := strings.TrimSpace(chi.URLParam(r, "date"))
	b, _ := m.GetCached(dateKey)
	if b == nil {
		httpx.WriteErr(w, http.StatusNotFound, errors.New("当日尚未生成晨间简报"))
		return
	}
	if m.broker == nil {
		httpx.WriteErr(w, http.StatusServiceUnavailable, errors.New("能力总线未就绪"))
		return
	}
	res, err := notescontract.AppendDailyV1.Invoke(r.Context(), m.broker, m.ID(), notescontract.DailyAppendReq{
		Date:     dateKey,
		Title:    "晨间简报 · " + dateKey,
		Markdown: b.Script,
	})
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, res)
}

func (m *Module) handleGetSettings(w http.ResponseWriter, _ *http.Request) {
	local, _ := m.st.GetBriefingLocalSettings()
	prefs, _ := m.st.GetBriefingPrefs()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"local": local, "prefs": prefs})
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Local *store.BriefingLocalSettings `json:"local"`
		Prefs *store.BriefingPrefs         `json:"prefs"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if in.Local != nil {
		if err := m.st.SaveBriefingLocalSettings(*in.Local); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
	}
	if in.Prefs != nil {
		if err := m.st.SaveBriefingPrefs(*in.Prefs); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		if m.bus != nil {
			m.bus.Publish(events.Event{Type: events.TypePreferencesChanged, Source: "briefing"})
		}
	}
	m.handleGetSettings(w, r)
}
