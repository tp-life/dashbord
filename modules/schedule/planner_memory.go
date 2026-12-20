package schedule

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
)

const (
	DigestModeRecent   = "recent"
	DigestModeBackfill = "backfill"
)

type DigestRunResult struct {
	Mode            string `json:"mode"`
	Digested        int    `json:"digested"`
	SkippedUnchange int    `json:"skipped_unchanged"`
	SkippedExcluded int    `json:"skipped_excluded"`
	LockedDecrypted int    `json:"locked_decrypted"`
	LockedSkipped   int    `json:"locked_skipped"`
	Remaining       int    `json:"remaining"`
	ProfileUpdated  bool   `json:"profile_updated"`
	Model           string `json:"model,omitempty"`
}

type MemoryStatus struct {
	Profile           AIUserProfile      `json:"profile"`
	TotalActiveNotes  int                `json:"total_active_notes"`
	DigestedNotes     int                `json:"digested_notes"`
	ExcludedNotes     int                `json:"excluded_notes"`
	PendingRecent     int                `json:"pending_recent"`
	PendingOlder      int                `json:"pending_older"`
	LockedNotes       int                `json:"locked_notes"`
	LockedSkippedLast int                `json:"locked_skipped_last"`
	LastDigestRunAt   time.Time          `json:"last_digest_run_at,omitempty"`
	LastDigestError   string             `json:"last_digest_error,omitempty"`
	RecentDigests     []MemoryDigestView `json:"recent_digests"`
}

type MemoryDigestView struct {
	NoteID        string    `json:"note_id"`
	Title         string    `json:"title"`
	Summary       string    `json:"summary"`
	Themes        []string  `json:"themes"`
	GoalHints     []string  `json:"goal_hints"`
	DailySignals  []string  `json:"daily_signals"`
	SourceLocked  bool      `json:"source_locked"`
	NoteUpdatedAt time.Time `json:"note_updated_at"`
	DigestedAt    time.Time `json:"digested_at"`
}

// ComputeNoteContentHash hashes the normalized note title + plaintext.
func ComputeNoteContentHash(title, plaintext string) string {
	norm := strings.ReplaceAll(strings.TrimSpace(plaintext), "\r\n", "\n")
	h := sha256.Sum256([]byte(strings.TrimSpace(title) + "\n\n" + norm))
	return hex.EncodeToString(h[:])
}

func truncateNoteForDigest(plaintext string, maxRunes int) string {
	norm := strings.TrimSpace(strings.ReplaceAll(plaintext, "\r\n", "\n"))
	r := []rune(norm)
	if len(r) <= maxRunes {
		return norm
	}
	head := maxRunes * 7 / 10
	tail := maxRunes - head
	return string(r[:head]) + "\n...\n" + string(r[len(r)-tail:])
}

type brokerNoteEntry struct {
	ID         string    `json:"id"`
	Title      string    `json:"title"`
	Content    string    `json:"content"`
	Locked     bool      `json:"locked"`
	AIExcluded bool      `json:"ai_excluded"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (m *Module) fetchBrokerNotes(ctx context.Context) []brokerNoteEntry {
	var resp struct {
		Notes []brokerNoteEntry `json:"notes"`
	}
	if ok, err := m.callBroker(ctx, "notes.list.v1", map[string]any{"include_content": true, "limit": 200}, &resp); ok && err == nil {
		return resp.Notes
	}
	return nil
}

func (m *Module) GetMemoryStatus() (MemoryStatus, error) {
	cfg, _ := m.st.GetPlannerSettings()
	prof, _ := m.st.GetAIUserProfile()
	loc, _ := m.st.GetPlannerLocal()
	digests, _ := m.st.ListAllNoteDigestsMap()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rows := m.fetchBrokerNotes(ctx)

	cutoff := m.now().UTC().AddDate(0, 0, -cfg.NoteDigestRecentDays)
	st := MemoryStatus{
		Profile:           prof,
		LockedSkippedLast: loc.LockedSkippedCount,
		LastDigestRunAt:   loc.LastDigestRunAt,
		LastDigestError:   loc.LastDigestError,
		RecentDigests:     []MemoryDigestView{},
	}

	titleByID := map[string]string{}
	for _, r := range rows {
		st.TotalActiveNotes++
		titleByID[r.ID] = r.Title
		if r.AIExcluded {
			st.ExcludedNotes++
			continue
		}
		if r.Locked {
			st.LockedNotes++
		}
		d, hasDigest := digests[r.ID]
		upToDate := false
		if hasDigest {
			if !r.Locked {
				upToDate = d.ContentHash == ComputeNoteContentHash(r.Title, r.Content)
			} else {
				upToDate = !r.UpdatedAt.UTC().Truncate(time.Second).After(d.NoteUpdatedAt.UTC().Truncate(time.Second))
			}
		}
		if upToDate {
			st.DigestedNotes++
		} else if !r.UpdatedAt.UTC().Before(cutoff) {
			st.PendingRecent++
		} else {
			st.PendingOlder++
		}
	}

	recentList, _ := m.st.ListNoteDigests(20)
	for _, d := range recentList {
		title := titleByID[d.NoteID]
		if title == "" {
			title = d.NoteID
		}
		st.RecentDigests = append(st.RecentDigests, MemoryDigestView{
			NoteID:        d.NoteID,
			Title:         title,
			Summary:       d.Summary,
			Themes:        d.Themes,
			GoalHints:     d.GoalHints,
			DailySignals:  d.DailySignals,
			SourceLocked:  d.SourceLocked,
			NoteUpdatedAt: d.NoteUpdatedAt,
			DigestedAt:    d.DigestedAt,
		})
	}
	return st, nil
}

func (m *Module) DigestNotes(ctx context.Context, mode string) (DigestRunResult, error) {
	m.plannerOpMu.Lock()
	defer m.plannerOpMu.Unlock()
	return m.digestNotesLocked(ctx, mode)
}

type noteDigestCandidate struct {
	NoteID      string
	Title       string
	Plaintext   string
	ContentHash string
	Locked      bool
	UpdatedAt   time.Time
}

func (m *Module) digestNotesLocked(ctx context.Context, mode string) (DigestRunResult, error) {
	if mode != DigestModeBackfill {
		mode = DigestModeRecent
	}
	res := DigestRunResult{Mode: mode}

	cfg, err := m.st.GetPlannerSettings()
	if err != nil {
		return res, err
	}
	existingDigests, err := m.st.ListAllNoteDigestsMap()
	if err != nil {
		return res, err
	}
	allNotes := m.fetchBrokerNotes(ctx)
	if len(allNotes) == 0 {
		return res, nil
	}

	sort.Slice(allNotes, func(i, j int) bool {
		return allNotes[i].UpdatedAt.After(allNotes[j].UpdatedAt)
	})

	cutoff := m.now().UTC().AddDate(0, 0, -cfg.NoteDigestRecentDays)
	var batch []noteDigestCandidate
	totalChars := 0

	for _, r := range allNotes {
		if r.AIExcluded {
			res.SkippedExcluded++
			continue
		}
		if mode == DigestModeRecent && r.UpdatedAt.UTC().Before(cutoff) {
			continue
		}
		if r.Locked {
			res.LockedSkipped++
			continue
		}
		prev, hasPrev := existingDigests[r.ID]
		hash := ComputeNoteContentHash(r.Title, r.Content)
		if hasPrev && prev.ContentHash == hash {
			res.SkippedUnchange++
			continue
		}
		trimmed := strings.TrimSpace(r.Content)
		if len([]rune(trimmed)) < 20 {
			_ = m.st.UpsertNoteDigest(NoteDigest{
				NoteID:        r.ID,
				ContentHash:   hash,
				Summary:       "",
				NoteUpdatedAt: r.UpdatedAt.UTC(),
				DigestedAt:    m.now().UTC(),
			})
			continue
		}
		clipped := truncateNoteForDigest(trimmed, 4000)
		runeLen := len([]rune(clipped))
		if len(batch) >= cfg.NoteDigestBatchSize || (len(batch) > 0 && totalChars+runeLen > cfg.NoteDigestMaxChars) {
			res.Remaining++
			continue
		}
		totalChars += runeLen
		batch = append(batch, noteDigestCandidate{
			NoteID:      r.ID,
			Title:       r.Title,
			Plaintext:   clipped,
			ContentHash: hash,
			UpdatedAt:   r.UpdatedAt.UTC(),
		})
	}

	now := m.now().UTC()
	var savedDigests []NoteDigest
	if len(batch) > 0 {
		res.Model = "rule-fallback"
		for _, cand := range batch {
			d := NoteDigest{
				NoteID:        cand.NoteID,
				ContentHash:   cand.ContentHash,
				Summary:       noteExcerpt(cand.Plaintext),
				NoteUpdatedAt: cand.UpdatedAt,
				DigestedAt:    now,
			}
			if err := m.st.UpsertNoteDigest(d); err == nil {
				savedDigests = append(savedDigests, d)
				res.Digested++
			}
		}
	}

	if len(savedDigests) > 0 {
		if _, err := m.RebuildUserProfile(ctx); err == nil {
			res.ProfileUpdated = true
		}
	}

	loc, _ := m.st.GetPlannerLocal()
	loc.LastDigestRunAt = now
	loc.LastDigestError = ""
	loc.LockedSkippedCount = res.LockedSkipped
	_ = m.st.SavePlannerLocal(loc)

	if m.Events != nil && (res.Digested > 0 || res.ProfileUpdated) {
		m.Events.Publish(events.Event{Type: EventTypeNotesChanged, Source: m.ID(), Summary: "更新笔记增量记忆"})
	}
	return res, nil
}

func (m *Module) RebuildUserProfile(ctx context.Context) (AIUserProfile, error) {
	digests, err := m.st.ListNoteDigests(40)
	if err != nil {
		return AIUserProfile{}, err
	}
	var active []NoteDigest
	for _, d := range digests {
		if d.Summary != "" {
			active = append(active, d)
		}
	}
	oldProf, _ := m.st.GetAIUserProfile()
	fixedSection := extractFixedPrefsSection(oldProf.Content)

	if len(active) == 0 {
		prof := AIUserProfile{
			Content:       fixedSection,
			NeedsRebuild:  false,
			DigestedCount: 0,
			UpdatedAt:     m.now().UTC(),
		}
		_ = m.st.SaveAIUserProfile(prof)
		return prof, nil
	}

	if !m.aiConfigured() {
		var lines []string
		if fixedSection != "" {
			lines = append(lines, fixedSection)
		}
		lines = append(lines, "## 近期笔记要点")
		for _, d := range active {
			lines = append(lines, "- "+d.Summary)
			if len(lines) >= 15 {
				break
			}
		}
		prof := AIUserProfile{
			Content:       truncateStr(strings.Join(lines, "\n"), 1800),
			NeedsRebuild:  false,
			DigestedCount: len(active),
			UpdatedAt:     m.now().UTC(),
		}
		_ = m.st.SaveAIUserProfile(prof)
		return prof, nil
	}

	var b strings.Builder
	b.WriteString("请基于下方保留的笔记摘要，综合一份干净的「个人日常与状态画像」（总字数 ≤ 1500 字）。\n")
	if fixedSection != "" {
		b.WriteString("请原样保留固定偏好段落：\n" + fixedSection + "\n\n")
	}
	for _, d := range active {
		fmt.Fprintf(&b, "- (%s) %s\n", d.NoteUpdatedAt.Format("2006-01-02"), d.Summary)
	}
	aiRes, err := m.completeLLM(ctx, LLMRequest{
		System:    "你是用户的私人效率规划记忆管家，负责生成紧凑、准确的个人画像。",
		Messages:  []LLMMessage{{Role: "user", Content: b.String()}},
		MaxTokens: 8000,
	})
	if err != nil {
		return oldProf, err
	}
	prof := AIUserProfile{
		Content:       truncateStr(strings.TrimSpace(aiRes.Text), 2000),
		NeedsRebuild:  false,
		DigestedCount: len(active),
		UpdatedAt:     m.now().UTC(),
	}
	_ = m.st.SaveAIUserProfile(prof)
	if m.Events != nil {
		m.Events.Publish(events.Event{Type: EventTypePreferencesChanged, Source: m.ID(), Summary: "重整 AI 个人日常画像"})
	}
	return prof, nil
}

func extractFixedPrefsSection(md string) string {
	idx := strings.Index(md, "## 固定偏好")
	if idx < 0 {
		return ""
	}
	rest := md[idx:]
	next := strings.Index(rest[len("## 固定偏好"):], "\n## ")
	if next >= 0 {
		return strings.TrimSpace(rest[:len("## 固定偏好")+next])
	}
	return strings.TrimSpace(rest)
}

func extractJSON(text string) string {
	s := strings.TrimSpace(text)
	if strings.HasPrefix(s, "```") {
		if nl := strings.Index(s, "\n"); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	objStart := strings.Index(s, "{")
	arrStart := strings.Index(s, "[")
	if arrStart >= 0 && (objStart < 0 || arrStart < objStart) {
		if arrEnd := strings.LastIndex(s, "]"); arrEnd > arrStart {
			return s[arrStart : arrEnd+1]
		}
	}
	if objStart >= 0 {
		if objEnd := strings.LastIndex(s, "}"); objEnd > objStart {
			return s[objStart : objEnd+1]
		}
	}
	return s
}

var ErrAINotReady = errors.New("AI 尚未配置")
