package schedule

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	ai "github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/events"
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
	LockSalt   []byte    `json:"lock_salt,omitempty"`
	LockIter   int       `json:"lock_iter,omitempty"`
	LockData   []byte    `json:"lock_data,omitempty"`
	LockAAD    string    `json:"lock_aad,omitempty"`
	AIExcluded bool      `json:"ai_excluded"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func (m *Module) fetchBrokerNotes(ctx context.Context, withContent bool) []brokerNoteEntry {
	var listResp struct {
		Notes []brokerNoteEntry `json:"notes"`
	}
	if ok, err := m.callBroker(ctx, "notes.list.v1", map[string]any{"include_content": withContent, "limit": 200}, &listResp); ok && err == nil {
		return listResp.Notes
	}
	if ok, err := m.callBroker(ctx, "notes.search.v1", map[string]any{}, &listResp); ok && err == nil {
		if withContent && m.hasBrokerCapability("notes.get_markdown.v1") {
			for i := range listResp.Notes {
				if listResp.Notes[i].Locked || listResp.Notes[i].AIExcluded || listResp.Notes[i].Content != "" {
					continue
				}
				var mdResp struct {
					Markdown string `json:"markdown"`
					Content  string `json:"content"`
				}
				if ok2, err2 := m.callBroker(ctx, "notes.get_markdown.v1", map[string]any{"id": listResp.Notes[i].ID}, &mdResp); ok2 && err2 == nil {
					if mdResp.Markdown != "" {
						listResp.Notes[i].Content = mdResp.Markdown
					} else {
						listResp.Notes[i].Content = mdResp.Content
					}
				}
			}
		}
		return listResp.Notes
	}
	return nil
}

func (m *Module) listExcludedNoteIDs() (map[string]bool, error) {
	if m.ExcludedNotesFn != nil {
		return m.ExcludedNotesFn()
	}
	return map[string]bool{}, nil
}

func (m *Module) GetMemoryStatus() (MemoryStatus, error) {
	cfg, _ := m.st.GetPlannerSettings()
	prof, _ := m.st.GetAIUserProfile()
	loc, _ := m.st.GetPlannerLocal()
	excluded, _ := m.listExcludedNoteIDs()
	digests, _ := m.st.ListAllNoteDigestsMap()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	rows := m.fetchBrokerNotes(ctx, false)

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
		if r.AIExcluded || excluded[r.ID] {
			st.ExcludedNotes++
			continue
		}
		isLocked := r.Locked || r.LockIter > 0
		if isLocked {
			st.LockedNotes++
		}
		d, hasDigest := digests[r.ID]
		upToDate := false
		if hasDigest {
			if !isLocked && r.Content != "" {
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
		if excluded[d.NoteID] {
			continue
		}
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

// DigestNotes incrementally digests changed/new notes (including encrypted notes when a common
// unlock password is saved and NoteDecryptor is wired), strictly skipping excluded and unchanged notes.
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
	excluded, err := m.listExcludedNoteIDs()
	if err != nil {
		return res, err
	}
	existingDigests, err := m.st.ListAllNoteDigestsMap()
	if err != nil {
		return res, err
	}
	allNotes := m.fetchBrokerNotes(ctx, true)
	if len(allNotes) == 0 {
		// Still rebuild profile if flagged dirty after a note exclusion change.
		if prof, perr := m.st.GetAIUserProfile(); perr == nil && prof.NeedsRebuild {
			if _, rerr := m.RebuildUserProfile(ctx); rerr == nil {
				res.ProfileUpdated = true
			}
		}
		return res, nil
	}

	sort.Slice(allNotes, func(i, j int) bool {
		return allNotes[i].UpdatedAt.After(allNotes[j].UpdatedAt)
	})

	cutoff := m.now().UTC().AddDate(0, 0, -cfg.NoteDigestRecentDays)
	var batch []noteDigestCandidate
	var shortStubs []noteDigestCandidate
	totalChars := 0

	for _, r := range allNotes {
		if r.AIExcluded || excluded[r.ID] {
			res.SkippedExcluded++
			continue
		}
		if mode == DigestModeRecent && r.UpdatedAt.UTC().Before(cutoff) {
			continue
		}

		hasLockPayload := r.LockIter > 0 && len(r.LockSalt) > 0 && len(r.LockData) > 0
		isLocked := r.Locked || hasLockPayload
		prev, hasPrev := existingDigests[r.ID]

		// Fast path for locked notes: if timestamp hasn't moved since last digest, skip PBKDF2 completely!
		if isLocked && hasPrev && !r.UpdatedAt.UTC().Truncate(time.Second).After(prev.NoteUpdatedAt.UTC().Truncate(time.Second)) {
			res.SkippedUnchange++
			continue
		}

		plaintext := r.Content
		if isLocked {
			if !hasLockPayload || cfg.NoteUnlockPassword == "" || m.NoteDecryptor == nil {
				res.LockedSkipped++
				continue
			}
			lock := &NoteLockPayload{
				Salt:   r.LockSalt,
				Iter:   r.LockIter,
				Sealed: r.LockData,
				AADID:  r.LockAAD,
			}
			dec, derr := m.NoteDecryptor(r.ID, lock, cfg.NoteUnlockPassword)
			if derr != nil {
				res.LockedSkipped++
				continue
			}
			plaintext = dec
			res.LockedDecrypted++
		}

		hash := ComputeNoteContentHash(r.Title, plaintext)
		if hasPrev && prev.ContentHash == hash {
			res.SkippedUnchange++
			continue
		}

		trimmed := strings.TrimSpace(plaintext)
		if len([]rune(trimmed)) < 20 {
			shortStubs = append(shortStubs, noteDigestCandidate{
				NoteID:      r.ID,
				Title:       r.Title,
				Plaintext:   trimmed,
				ContentHash: hash,
				Locked:      isLocked,
				UpdatedAt:   r.UpdatedAt.UTC(),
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
			Locked:      isLocked,
			UpdatedAt:   r.UpdatedAt.UTC(),
		})
	}

	now := m.now().UTC()
	for _, st := range shortStubs {
		_ = m.st.UpsertNoteDigest(NoteDigest{
			NoteID:        st.NoteID,
			ContentHash:   st.ContentHash,
			Summary:       "",
			SourceLocked:  st.Locked,
			NoteUpdatedAt: st.UpdatedAt,
			DigestedAt:    now,
		})
	}

	var savedDigests []NoteDigest
	if len(batch) > 0 {
		if m.aiConfigured() {
			parsed, modelName, err := m.digestBatchWithAI(ctx, batch)
			if err != nil {
				m.recordDigestLocalError(err.Error(), res.LockedSkipped)
				return res, err
			}
			res.Model = modelName
			for _, cand := range batch {
				item, ok := parsed[cand.NoteID]
				if !ok {
					item = aiNoteDigestItem{Summary: noteExcerpt(cand.Plaintext)}
				}
				d := NoteDigest{
					NoteID:        cand.NoteID,
					ContentHash:   cand.ContentHash,
					Summary:       truncateStr(item.Summary, 240),
					Themes:        item.Themes,
					GoalHints:     item.GoalHints,
					DailySignals:  item.DailySignals,
					SourceLocked:  cand.Locked,
					NoteUpdatedAt: cand.UpdatedAt,
					DigestedAt:    now,
				}
				if err := m.st.UpsertNoteDigest(d); err == nil {
					savedDigests = append(savedDigests, d)
					res.Digested++
				}
			}
		} else {
			res.Model = "rule-fallback"
			for _, cand := range batch {
				d := NoteDigest{
					NoteID:        cand.NoteID,
					ContentHash:   cand.ContentHash,
					Summary:       noteExcerpt(cand.Plaintext),
					SourceLocked:  cand.Locked,
					NoteUpdatedAt: cand.UpdatedAt,
					DigestedAt:    now,
				}
				if err := m.st.UpsertNoteDigest(d); err == nil {
					savedDigests = append(savedDigests, d)
					res.Digested++
				}
			}
		}
	}

	prof, _ := m.st.GetAIUserProfile()
	if prof.NeedsRebuild {
		if _, err := m.RebuildUserProfile(ctx); err == nil {
			res.ProfileUpdated = true
		}
	} else if len(savedDigests) > 0 {
		if err := m.mergeDigestsIntoProfile(ctx, savedDigests); err == nil {
			res.ProfileUpdated = true
		}
	}

	m.recordDigestLocalSuccess(res.LockedSkipped)
	if m.Events != nil && (res.Digested > 0 || res.ProfileUpdated) {
		m.Events.Publish(events.Event{Type: EventTypeNotesChanged, Source: m.ID(), Summary: "更新笔记增量记忆"})
		if res.ProfileUpdated {
			m.Events.Publish(events.Event{Type: EventTypePreferencesChanged, Source: m.ID(), Summary: "更新 AI 个人日常画像"})
		}
	}
	return res, nil
}

func (m *Module) recordDigestLocalSuccess(lockedSkipped int) {
	loc, _ := m.st.GetPlannerLocal()
	loc.LastDigestRunAt = m.now().UTC()
	loc.LastDigestError = ""
	loc.LockedSkippedCount = lockedSkipped
	_ = m.st.SavePlannerLocal(loc)
}

func (m *Module) recordDigestLocalError(errMsg string, lockedSkipped int) {
	loc, _ := m.st.GetPlannerLocal()
	loc.LastDigestRunAt = m.now().UTC()
	loc.LastDigestError = truncateStr(errMsg, 300)
	loc.LockedSkippedCount = lockedSkipped
	_ = m.st.SavePlannerLocal(loc)
}

type aiNoteDigestItem struct {
	NoteID       string   `json:"note_id"`
	Summary      string   `json:"summary"`
	Themes       []string `json:"themes"`
	GoalHints    []string `json:"goal_hints"`
	DailySignals []string `json:"daily_signals"`
}

func (m *Module) digestBatchWithAI(ctx context.Context, batch []noteDigestCandidate) (map[string]aiNoteDigestItem, string, error) {
	var b strings.Builder
	b.WriteString("请为以下笔记提炼用于个人目标与每日规划的极简结构化摘要。\n")
	b.WriteString("严格要求：\n")
	b.WriteString("1. 输出纯 JSON 数组，不要包含 Markdown 代码块或多余解释。\n")
	b.WriteString("2. 数组每项格式：{\"note_id\":\"...\",\"summary\":\"80-160字摘要\",\"themes\":[\"最多4个主题词\"],\"goal_hints\":[\"笔记中隐含的长期/短期目标线索，无则空数组\"],\"daily_signals\":[\"日常习惯/作息/精力/卡点线索，无则空数组\"]}。\n")
	b.WriteString("3. 严禁摘抄具体密码、账号、密钥、身份证/银行卡号等敏感机密值，只提炼行为方向和状态。\n\n")
	for _, c := range batch {
		fmt.Fprintf(&b, "=== NOTE note_id=%s title=%q updated=%s ===\n%s\n\n",
			c.NoteID, c.Title, c.UpdatedAt.Format("2006-01-02"), c.Plaintext)
	}

	res, err := m.completeLLM(ctx, ai.Request{
		System:    "你是严谨的个人知识与日常状态提炼助手，始终返回合法 JSON。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 16000,
	})
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(res.Text) == "" {
		return nil, res.Model, errors.New("模型未返回笔记摘要内容（可能输出被截断或被思考过程耗尽），请稍后重试或调小每批笔记数")
	}
	items, err := parseNoteDigestItems(res.Text)
	if err != nil {
		return nil, res.Model, fmt.Errorf("解析笔记摘要 JSON 失败: %w", err)
	}
	out := make(map[string]aiNoteDigestItem, len(items))
	for _, it := range items {
		if it.NoteID != "" {
			out[it.NoteID] = it
		}
	}
	return out, res.Model, nil
}

func (m *Module) mergeDigestsIntoProfile(ctx context.Context, added []NoteDigest) error {
	prof, _ := m.st.GetAIUserProfile()
	digestsAll, _ := m.st.ListNoteDigests(0)
	if !m.aiConfigured() {
		var lines []string
		if prof.Content != "" {
			lines = append(lines, prof.Content)
		}
		for _, d := range added {
			if d.Summary != "" {
				lines = append(lines, "- "+d.Summary)
			}
		}
		prof.Content = truncateStr(strings.Join(lines, "\n"), 1800)
		prof.DigestedCount = len(digestsAll)
		prof.NeedsRebuild = false
		prof.UpdatedAt = m.now().UTC()
		return m.st.SaveAIUserProfile(prof)
	}

	var b strings.Builder
	b.WriteString("请把「新增笔记摘要」增量合入用户的「个人日常与状态画像」，输出更新后的精炼 Markdown 画像。\n")
	b.WriteString("要求：\n")
	b.WriteString("1. 总字数严格控制在 1500 中文字以内，使用四个二级标题：## 长期方向与背景、## 近期重心与项目、## 日常习惯与作息规律、## 近期卡点与待跟进线索。\n")
	b.WriteString("2. 若旧画像中含有用户手动写的 `## 固定偏好` 段落，必须原样保留！\n")
	b.WriteString("3. 不包含任何密码/密钥/敏感数字，只保留有助于每日任务规划的高价值信息。\n\n")
	if prof.Content != "" {
		b.WriteString("### 现有个人画像\n")
		b.WriteString(prof.Content)
		b.WriteString("\n\n")
	}
	b.WriteString("### 本批新增/更新笔记摘要\n")
	for _, d := range added {
		if d.Summary == "" {
			continue
		}
		fmt.Fprintf(&b, "- (%s) %s", d.NoteUpdatedAt.Format("2006-01-02"), d.Summary)
		if len(d.GoalHints) > 0 {
			fmt.Fprintf(&b, " | 目标线索: %s", strings.Join(d.GoalHints, "; "))
		}
		if len(d.DailySignals) > 0 {
			fmt.Fprintf(&b, " | 日常线索: %s", strings.Join(d.DailySignals, "; "))
		}
		b.WriteString("\n")
	}

	aiRes, err := m.completeLLM(ctx, ai.Request{
		System:    "你是用户的私人效率规划记忆管家，负责维护紧凑、准确、低噪声的个人画像。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
		MaxTokens: 8000,
	})
	if err != nil {
		return err
	}
	prof.Content = truncateStr(strings.TrimSpace(aiRes.Text), 2000)
	prof.DigestedCount = len(digestsAll)
	prof.NeedsRebuild = false
	prof.UpdatedAt = m.now().UTC()
	return m.st.SaveAIUserProfile(prof)
}

func (m *Module) RebuildUserProfile(ctx context.Context) (AIUserProfile, error) {
	excluded, _ := m.listExcludedNoteIDs()
	digests, err := m.st.ListNoteDigests(40)
	if err != nil {
		return AIUserProfile{}, err
	}
	var active []NoteDigest
	for _, d := range digests {
		if !excluded[d.NoteID] && d.Summary != "" {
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
		if err := m.st.SaveAIUserProfile(prof); err != nil {
			return prof, err
		}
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
	b.WriteString("请仅基于下方当前保留的笔记摘要，重新综合一份干净的「个人日常与状态画像」（不要假设未出现的信息）。\n")
	b.WriteString("要求：总字数 ≤ 1500 字，包含四个二级标题：## 长期方向与背景、## 近期重心与项目、## 日常习惯与作息规律、## 近期卡点与待跟进线索。\n")
	if fixedSection != "" {
		b.WriteString("请保留用户手动填写的固定偏好段落：\n")
		b.WriteString(fixedSection)
		b.WriteString("\n\n")
	}
	b.WriteString("### 保留的笔记摘要\n")
	for _, d := range active {
		fmt.Fprintf(&b, "- (%s) %s", d.NoteUpdatedAt.Format("2006-01-02"), d.Summary)
		if len(d.GoalHints) > 0 {
			fmt.Fprintf(&b, " | 目标: %s", strings.Join(d.GoalHints, "; "))
		}
		if len(d.DailySignals) > 0 {
			fmt.Fprintf(&b, " | 日常: %s", strings.Join(d.DailySignals, "; "))
		}
		b.WriteString("\n")
	}

	aiRes, err := m.completeLLM(ctx, ai.Request{
		System:    "你是用户的私人效率规划记忆管家，负责生成紧凑、准确的个人画像。",
		Messages:  []ai.Message{{Role: "user", Content: b.String()}},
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
	if err := m.st.SaveAIUserProfile(prof); err != nil {
		return prof, err
	}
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

// parseNoteDigestItems decodes the digest array, salvaging complete elements if truncated mid-array.
func parseNoteDigestItems(text string) ([]aiNoteDigestItem, error) {
	raw := extractJSON(text)
	var items []aiNoteDigestItem
	if err := json.Unmarshal([]byte(raw), &items); err == nil {
		return items, nil
	}
	var one aiNoteDigestItem
	if err := json.Unmarshal([]byte(raw), &one); err == nil && one.NoteID != "" {
		return []aiNoteDigestItem{one}, nil
	}
	s := strings.TrimSpace(text)
	start := strings.Index(s, "[")
	if start < 0 {
		return nil, fmt.Errorf("输出中没有 JSON 数组: %s", truncateStr(s, 120))
	}
	dec := json.NewDecoder(strings.NewReader(s[start:]))
	if _, err := dec.Token(); err != nil {
		return nil, err
	}
	var lastErr error
	for dec.More() {
		var it aiNoteDigestItem
		if err := dec.Decode(&it); err != nil {
			lastErr = err
			break
		}
		items = append(items, it)
	}
	if len(items) == 0 {
		if lastErr == nil {
			lastErr = errors.New("空数组")
		}
		return nil, lastErr
	}
	return items, nil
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
