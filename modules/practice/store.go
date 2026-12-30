// 学习仓储按模块独占数据，所有本地写入使用带同步意图的事务。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
)

const (
	practiceSettingsKey      = "practice"
	practiceLocalSettingsKey = "practice_local" // machine-local Go path, strictly excluded from sync!
	DefaultPracticeDeckID    = "default"
)

// PracticeProblem caches problem catalog metadata (regenerable, NOT synced).
type PracticeProblem struct {
	Slug       string   `json:"slug"`
	FrontendID string   `json:"frontend_id"`
	Title      string   `json:"title"`
	TitleCN    string   `json:"title_cn"`
	Difficulty string   `json:"difficulty"` // Easy | Medium | Hard
	Tags       []string `json:"tags"`
	PaidOnly   bool     `json:"paid_only"`
	Meta       string   `json:"meta"`
}

// PracticeAttempt 以稳定作答标识保存原始训练记录，后续点评和归因不能改变当时的事实。
type PracticeAttempt struct {
	Assessment *domain.Assessment `json:"assessment,omitempty"`
	ID         string             `json:"id"`
	Slug       string             `json:"slug"`
	Mode       string             `json:"mode"` // daily | list | review | interview | free
	StartedAt  time.Time          `json:"started_at"`
	FinishedAt time.Time          `json:"finished_at"`
	Grade      string             `json:"grade"` // again | hard | good | easy
	HintsUsed  int                `json:"hints_used"`
	UsedAnswer bool               `json:"used_answer"`
	Passed     bool               `json:"passed"`
	Code       string             `json:"code"`
	DurationS  int                `json:"duration_s"`
	Notes      string             `json:"notes"`
	AIReview   string             `json:"ai_review"`
	Deleted    bool               `json:"deleted"`
}

// PracticeDraft stores the latest in-progress Go code for a problem (synced, keyed by slug).
type PracticeDraft struct {
	Slug      string `json:"slug"`
	Code      string `json:"code"`
	UpdatedAt int64  `json:"updated_at"`
}

// PracticeAnswer stores an AI reference solution for a problem (synced, keyed by slug).
type PracticeAnswer struct {
	Slug       string `json:"slug"`
	ApproachMD string `json:"approach_md"`
	Code       string `json:"code"`
	Verified   bool   `json:"verified"`
	VerifyNote string `json:"verify_note,omitempty"`
	Model      string `json:"model"`
	CreatedAt  int64  `json:"created_at"`
}

// PracticeProblemFlags controls per-problem review flags (synced, keyed by slug).
type PracticeProblemFlags struct {
	Slug         string `json:"slug"`
	Suspended    bool   `json:"suspended"`
	Mastered     bool   `json:"mastered"`
	UnorderedCmp bool   `json:"unordered_cmp"`
	UpdatedAt    int64  `json:"updated_at"`
}

// PracticeList is a curated or user-created problem list (only kind="custom" is synced).
type PracticeList struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Kind      string   `json:"kind"` // builtin | custom
	Slugs     []string `json:"slugs"`
	UpdatedAt int64    `json:"updated_at"`
}

// PracticeInterview is a mock interview session (synced).
type PracticeInterview struct {
	ID         string             `json:"id"`
	Kind       string             `json:"kind"`   // algo | design
	Topic      string             `json:"topic"`  // problem slug or design title
	Status     string             `json:"status"` // active | finished
	Stage      string             `json:"stage"`
	StartedAt  time.Time          `json:"started_at"`
	FinishedAt *time.Time         `json:"finished_at,omitempty"`
	Report     string             `json:"report"`
	ScoresJSON string             `json:"scores_json"`
	WeakTags   []string           `json:"weak_tags,omitempty"`
	UpdatedAt  int64              `json:"updated_at"`
	Messages   []InterviewMessage `json:"messages,omitempty"`
}

// InterviewMessage is one turn in a mock interview (synced as child entity).
type InterviewMessage struct {
	ID          string    `json:"id"`
	InterviewID string    `json:"interview_id"`
	Role        string    `json:"role"` // user | assistant | system
	Content     string    `json:"content"`
	CreatedAt   time.Time `json:"created_at"`
}

// PracticeDeck groups knowledge cards by topic (synced).
type PracticeDeck struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Suspended bool   `json:"suspended"`
	Sort      int    `json:"sort"`
	UpdatedAt int64  `json:"updated_at"`
}

// PracticeCard is one knowledge flashcard (qa | cloze | concept; synced).
type PracticeCard struct {
	ID         string           `json:"id"`
	DeckID     string           `json:"deck_id"`
	Kind       string           `json:"kind"` // qa | cloze | concept
	Front      string           `json:"front"`
	Back       string           `json:"back"`
	Tags       []string         `json:"tags"`
	SourceKind string           `json:"source_kind"` // manual | note | rss | hot | video | codelab | interview | collect
	SourceID   string           `json:"source_id,omitempty"`
	SourceURL  string           `json:"source_url,omitempty"`
	Status     string           `json:"status"` // pending | active | suspended | mastered
	FieldTS    map[string]int64 `json:"field_ts,omitempty"`
	CreatedAt  int64            `json:"created_at"`
	UpdatedAt  int64            `json:"updated_at"`
}

// PracticeCardReview 以原始操作号同步。首次评分和更正链独立保存，业务读取时只使用重放得到的一次有效评分。
type PracticeCardReview struct {
	Original   string               `json:"original,omitempty"`
	Changes    domain.RatingChanges `json:"changes,omitempty"`
	Heads      []string             `json:"heads,omitempty"`
	ID         string               `json:"id"`
	CardID     string               `json:"card_id"`
	Cloze      int                  `json:"cloze"` // 0 for qa/concept, 1..N for cloze deletions
	Grade      string               `json:"grade"` // again | hard | good | easy
	ReviewedAt time.Time            `json:"reviewed_at"`
}

// PracticeSettings 保存随学习模块同步和备份的便携偏好。窗口与面板尺寸绑定具体设备，不进入该结构。
type PracticeSettings struct {
	// 旧客户端没有这两个字段。标准密度及显示打卡均用零值，维持旧设置的规范摘要。
	Density         string `json:"density,omitempty"`
	WeeklyDays      int    `json:"weekly_days,omitempty"`
	RestDays        int    `json:"rest_days,omitempty"`
	HideStreak      bool   `json:"hide_streak,omitempty"`
	DailyCount      int    `json:"daily_count"`     // 1-3
	DifficultyPref  string `json:"difficulty_pref"` // balanced | easy | medium | hard
	IncludeReview   bool   `json:"include_review"`
	ShowInCalendar  bool   `json:"show_in_calendar"`  // default false
	DailyNewCards   int    `json:"daily_new_cards"`   // default 10
	DailyMaxReviews int    `json:"daily_max_reviews"` // default 50
	RunTimeoutSec   int    `json:"run_timeout_sec"`   // default 2
	// RecommendSource is the list the daily picks work through; empty picks by weakest tags. It may
	// name a list this device does not have (yet), which then counts as empty.
	RecommendSource string `json:"recommend_source,omitempty"`
}

// PracticeLocalSettings stores machine-local paths (explicitly excluded from sync).
type PracticeLocalSettings struct {
	GoBinaryPath string `json:"go_binary_path"`
	// 授权限当前设备，不能由其他设备通过同步代为开启。
	InterviewBackup bool `json:"interview_backup"`
	InterviewSync   bool `json:"interview_sync"`
}

// PracticeContentCache stores cached problem statement & starter code in cache.db.
type PracticeContentCache struct {
	Slug         string `json:"slug"`
	HTML         string `json:"html"`
	SamplesJSON  string `json:"samples_json"`
	MetaJSON     string `json:"meta_json"`
	CodeTemplate string `json:"code_template"`
	FetchedAt    int64  `json:"fetched_at"`
}

func DefaultPracticeSettings() PracticeSettings {
	return PracticeSettings{
		DailyCount:      2,
		DifficultyPref:  "balanced",
		IncludeReview:   true,
		ShowInCalendar:  false,
		DailyNewCards:   10,
		DailyMaxReviews: 50,
		RunTimeoutSec:   2,
	}
}

// ---------------------------------------------------------------- Problems catalog (local cache in dashbord.db, NOT synced)

func (s *Store) UpsertPracticeProblems(list []PracticeProblem) error {
	if len(list) == 0 {
		return nil
	}
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, p := range list {
		tagsRaw, _ := json.Marshal(p.Tags)
		if p.Tags == nil {
			tagsRaw = []byte("[]")
		}
		paid := 0
		if p.PaidOnly {
			paid = 1
		}
		_, err := tx.Exec(`
			INSERT INTO practice_problems (slug, frontend_id, title, title_cn, difficulty, tags, paid_only, meta)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT(slug) DO UPDATE SET
				frontend_id=CASE WHEN excluded.frontend_id != '' THEN excluded.frontend_id ELSE practice_problems.frontend_id END,
				title=CASE WHEN excluded.title != '' THEN excluded.title ELSE practice_problems.title END,
				title_cn=CASE WHEN excluded.title_cn != '' THEN excluded.title_cn ELSE practice_problems.title_cn END,
				difficulty=excluded.difficulty,
				tags=CASE WHEN excluded.tags != '[]' THEN excluded.tags ELSE practice_problems.tags END,
				paid_only=excluded.paid_only,
				meta=CASE WHEN excluded.meta != '' THEN excluded.meta ELSE practice_problems.meta END
		`, p.Slug, p.FrontendID, p.Title, p.TitleCN, p.Difficulty, string(tagsRaw), paid, p.Meta)
		if err != nil {
			return err
		}
	}
	return tx.Commit()
}

// ListPracticeProblems 无参数。返回题库条目列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeProblems() ([]PracticeProblem, error) {
	rows, err := s.db().Query(`SELECT slug, frontend_id, title, title_cn, difficulty, tags, paid_only, meta FROM practice_problems ORDER BY CAST(frontend_id AS INTEGER)=0, CAST(frontend_id AS INTEGER), CAST(REPLACE(frontend_id, 'LCR ', '') AS INTEGER), slug`) // numbered problems first, then LCR ones
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeProblem{}
	for rows.Next() {
		var p PracticeProblem
		var tagsStr string
		var paid int
		if err := rows.Scan(&p.Slug, &p.FrontendID, &p.Title, &p.TitleCN, &p.Difficulty, &tagsStr, &paid, &p.Meta); err != nil {
			return nil, err
		}
		_ = json.Unmarshal([]byte(tagsStr), &p.Tags)
		if p.Tags == nil {
			p.Tags = []string{}
		}
		p.PaidOnly = paid != 0
		out = append(out, p)
	}
	return out, rows.Err()
}

// GetPracticeProblem 按 slug string 读取题库条目，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeProblem(slug string) (*PracticeProblem, error) {
	var p PracticeProblem
	var tagsStr string
	var paid int
	err := s.db().QueryRow(`SELECT slug, frontend_id, title, title_cn, difficulty, tags, paid_only, meta FROM practice_problems WHERE slug=?`, slug).
		Scan(&p.Slug, &p.FrontendID, &p.Title, &p.TitleCN, &p.Difficulty, &tagsStr, &paid, &p.Meta)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(tagsStr), &p.Tags)
	if p.Tags == nil {
		p.Tags = []string{}
	}
	p.PaidOnly = paid != 0
	return &p, nil
}

// ---------------------------------------------------------------- Attempts (synced)

var errReuse = errors.New("同一操作号已用于其他内容，请刷新后检查原记录")

// CreatePracticeAttempt 接收 a PracticeAttempt（待保存的业务数据），追加作答记录。返回保存后的记录或校验、存储或事务错误。
func (s *Store) CreatePracticeAttempt(a PracticeAttempt) (*PracticeAttempt, error) {
	return localWrite(s, func(s *Store) (*PracticeAttempt, error) {
		if a.Slug == "" {
			return nil, errors.New("slug 不能为空")
		}
		// 操作号在本次写事务内兼任幂等键。丢失回执时返回原始验证和时间，不因运行凭据过期重新判分。
		if a.Mode == "" {
			a.Mode = "free"
		}
		if a.ID == "" {
			a.ID = uuid.NewString()
		} else if prev, err := s.GetPracticeAttempt(a.ID); err == nil {
			if prev.Slug != a.Slug || prev.Mode != a.Mode || prev.Code != a.Code || prev.Notes != a.Notes || prev.HintsUsed != a.HintsUsed || prev.UsedAnswer != a.UsedAnswer || prev.Grade != a.Grade || prev.Assessment != nil && a.Assessment != nil && prev.Assessment.Raw != a.Assessment.Raw {
				return nil, errReuse
			}
			return prev, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		now := time.Now().UTC()
		if a.FinishedAt.IsZero() {
			a.FinishedAt = now
		}
		if a.StartedAt.IsZero() {
			a.StartedAt = a.FinishedAt.Add(-time.Duration(a.DurationS) * time.Second)
		}
		if err := s.SyncUpsertPracticeAttempt(a); err != nil {
			return nil, err
		}
		s.recordSyncChange("attempt", a.ID, false)
		return &a, nil
	})
}

// SetPracticeAttemptReview stores the AI review written after the attempt itself was saved.
// SetPracticeAttemptReview 接收 id（string，作答标识）和 review（string，点评正文），补充已保存作答的点评。返回校验、存储或事务错误。
func (s *Store) SetPracticeAttemptReview(id, review string) error {
	return s.write(func(s *Store) error {
		if _, err := s.db().Exec(`UPDATE practice_attempts SET ai_review=? WHERE id=?`, review, id); err != nil {
			return err
		}
		s.recordSyncChange("attempt", id, false)
		return nil
	})
}

// DeletePracticeAttempt 接收 id（string，记录标识），撤销作答。返回校验、存储或事务错误。
func (s *Store) DeletePracticeAttempt(id string) error {
	return s.write(func(s *Store) error {
		if err := s.SyncDeletePracticeAttempt(id); err != nil {
			return err
		}
		s.recordSyncChange("attempt", id, true)
		return nil
	})
}

// SyncUpsertPracticeAttempt 接收 a PracticeAttempt，按稳定标识写入作答记录。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeAttempt(a PracticeAttempt) error {
	raw := ""
	if a.Assessment != nil {
		if err := a.Assessment.Validate(); err != nil {
			return err
		}
		encoded, err := json.Marshal(a.Assessment)
		if err != nil {
			return err
		}
		raw = string(encoded)
	}
	ua, pa, del := 0, 0, 0
	if a.UsedAnswer {
		ua = 1
	}
	if a.Passed {
		pa = 1
	}
	if a.Deleted {
		del = 1
	}
	_, err := s.db().Exec(`
		INSERT INTO practice_attempts (id, slug, mode, started_at, finished_at, grade, hints_used, used_answer, passed, code, duration_s, notes, ai_review, deleted, assessment)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			grade=excluded.grade, hints_used=excluded.hints_used, used_answer=excluded.used_answer,
			passed=excluded.passed, code=excluded.code, duration_s=excluded.duration_s,
			notes=excluded.notes, ai_review=excluded.ai_review, deleted=excluded.deleted, assessment=excluded.assessment
	`, a.ID, a.Slug, a.Mode, a.StartedAt.UTC(), a.FinishedAt.UTC(), a.Grade, a.HintsUsed, ua, pa, a.Code, a.DurationS, a.Notes, a.AIReview, del, raw)
	return err
}

// SyncDeletePracticeAttempt 接收 id string，删除对应作答记录。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeAttempt(id string) error {
	_, err := s.db().Exec(`DELETE FROM practice_attempts WHERE id=?`, id)
	return err
}

// ListPracticeAttempts 接收题目标识 slug（string），为空时列出全部题目记录。返回作答记录列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeAttempts(slug string) ([]PracticeAttempt, error) {
	q := `SELECT id, slug, mode, started_at, finished_at, grade, hints_used, used_answer, passed, code, duration_s, notes, ai_review, deleted, assessment FROM practice_attempts WHERE deleted=0`
	var args []any
	if slug != "" {
		q += ` AND slug=?`
		args = append(args, slug)
	}
	q += ` ORDER BY finished_at ASC, id ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeAttempt{}
	for rows.Next() {
		var a PracticeAttempt
		var ua, pa, del int
		var raw string
		if err := rows.Scan(&a.ID, &a.Slug, &a.Mode, &a.StartedAt, &a.FinishedAt, &a.Grade, &a.HintsUsed, &ua, &pa, &a.Code, &a.DurationS, &a.Notes, &a.AIReview, &del, &raw); err != nil {
			return nil, err
		}
		if raw != "" {
			if err := json.Unmarshal([]byte(raw), &a.Assessment); err != nil {
				return nil, err
			}
		}
		a.UsedAnswer, a.Passed, a.Deleted = ua != 0, pa != 0, del != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// GetPracticeAttempt 按 id string 读取作答记录，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeAttempt(id string) (*PracticeAttempt, error) {
	var a PracticeAttempt
	var ua, pa, del int
	var raw string
	err := s.db().QueryRow(`SELECT id, slug, mode, started_at, finished_at, grade, hints_used, used_answer, passed, code, duration_s, notes, ai_review, deleted, assessment FROM practice_attempts WHERE id=?`, id).
		Scan(&a.ID, &a.Slug, &a.Mode, &a.StartedAt, &a.FinishedAt, &a.Grade, &a.HintsUsed, &ua, &pa, &a.Code, &a.DurationS, &a.Notes, &a.AIReview, &del, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &a.Assessment); err != nil {
			return nil, err
		}
	}
	a.UsedAnswer, a.Passed, a.Deleted = ua != 0, pa != 0, del != 0
	return &a, nil
}

// ---------------------------------------------------------------- Drafts, Answers, Flags (synced, keyed by slug)

// SavePracticeDraft 接收 slug（string，题目标识）和 code（string，完整代码），按题目标识保存代码草稿。返回校验、存储或事务错误。
func (s *Store) SavePracticeDraft(slug, code string) error {
	// 旧调用方没有页面版本号，保留覆盖语义。仍通过同一工作单元去重，拒绝或回滚的写入不更新合并缓存。
	_, err := s.saveVersion(context.Background(), slug, code, "")
	return err
}

// SyncUpsertPracticeDraft 接收 d PracticeDraft，按稳定标识写入代码草稿。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeDraft(d PracticeDraft) error {
	if d.UpdatedAt == 0 {
		d.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`INSERT INTO practice_drafts (slug, code, updated_at) VALUES (?, ?, ?) ON CONFLICT(slug) DO UPDATE SET code=excluded.code, updated_at=excluded.updated_at`, d.Slug, d.Code, d.UpdatedAt)
	return err
}

// SyncDeletePracticeDraft 接收 slug string，删除对应代码草稿。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeDraft(slug string) error {
	_, err := s.db().Exec(`DELETE FROM practice_drafts WHERE slug=?`, slug)
	return err
}

// GetPracticeDraft 按 slug string 读取代码草稿，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeDraft(slug string) (*PracticeDraft, error) {
	var d PracticeDraft
	err := s.db().QueryRow(`SELECT slug, code, updated_at FROM practice_drafts WHERE slug=?`, slug).Scan(&d.Slug, &d.Code, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

// ListPracticeDrafts 无参数。返回代码草稿列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeDrafts() ([]PracticeDraft, error) {
	rows, err := s.db().Query(`SELECT slug, code, updated_at FROM practice_drafts ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeDraft{}
	for rows.Next() {
		var d PracticeDraft
		if err := rows.Scan(&d.Slug, &d.Code, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// SavePracticeAnswer 接收 a PracticeAnswer（待保存的业务数据），保存参考答案。返回校验、存储或事务错误。
func (s *Store) SavePracticeAnswer(a PracticeAnswer) error {
	return s.write(func(s *Store) error {
		if a.CreatedAt == 0 {
			a.CreatedAt = time.Now().UTC().Unix()
		}
		if err := s.SyncUpsertPracticeAnswer(a); err != nil {
			return err
		}
		s.recordSyncChange("answer", a.Slug, false)
		return nil
	})
}

// SyncUpsertPracticeAnswer 接收 a PracticeAnswer，按稳定标识写入参考答案。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeAnswer(a PracticeAnswer) error {
	v := 0
	if a.Verified {
		v = 1
	}
	if a.CreatedAt == 0 {
		a.CreatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO practice_answers (slug, approach_md, code, verified, verify_note, model, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET approach_md=excluded.approach_md, code=excluded.code, verified=excluded.verified, verify_note=excluded.verify_note, model=excluded.model, created_at=excluded.created_at
	`, a.Slug, a.ApproachMD, a.Code, v, a.VerifyNote, a.Model, a.CreatedAt)
	return err
}

// SyncDeletePracticeAnswer 接收 slug string，删除对应参考答案。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeAnswer(slug string) error {
	_, err := s.db().Exec(`DELETE FROM practice_answers WHERE slug=?`, slug)
	return err
}

// GetPracticeAnswer 按 slug string 读取参考答案，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeAnswer(slug string) (*PracticeAnswer, error) {
	var a PracticeAnswer
	var v int
	err := s.db().QueryRow(`SELECT slug, approach_md, code, verified, verify_note, model, created_at FROM practice_answers WHERE slug=?`, slug).
		Scan(&a.Slug, &a.ApproachMD, &a.Code, &v, &a.VerifyNote, &a.Model, &a.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	a.Verified = v != 0
	return &a, err
}

// ListPracticeAnswers 无参数。返回参考答案列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeAnswers() ([]PracticeAnswer, error) {
	rows, err := s.db().Query(`SELECT slug, approach_md, code, verified, verify_note, model, created_at FROM practice_answers ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeAnswer{}
	for rows.Next() {
		var a PracticeAnswer
		var v int
		if err := rows.Scan(&a.Slug, &a.ApproachMD, &a.Code, &v, &a.VerifyNote, &a.Model, &a.CreatedAt); err != nil {
			return nil, err
		}
		a.Verified = v != 0
		out = append(out, a)
	}
	return out, rows.Err()
}

// SavePracticeProblemFlags 接收 f PracticeProblemFlags（待保存的业务数据），更新题目标记。返回校验、存储或事务错误。
func (s *Store) SavePracticeProblemFlags(f PracticeProblemFlags) error {
	return s.write(func(s *Store) error {
		f.UpdatedAt = time.Now().UTC().Unix()
		if err := s.SyncUpsertPracticeProblemFlags(f); err != nil {
			return err
		}
		s.recordSyncChange("flag", f.Slug, false)
		return nil
	})
}

// SyncUpsertPracticeProblemFlags 接收 f PracticeProblemFlags，按稳定标识写入题目状态。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeProblemFlags(f PracticeProblemFlags) error {
	su, ma, uc := 0, 0, 0
	if f.Suspended {
		su = 1
	}
	if f.Mastered {
		ma = 1
	}
	if f.UnorderedCmp {
		uc = 1
	}
	if f.UpdatedAt == 0 {
		f.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO practice_problem_flags (slug, suspended, mastered, unordered_cmp, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET suspended=excluded.suspended, mastered=excluded.mastered, unordered_cmp=excluded.unordered_cmp, updated_at=excluded.updated_at
	`, f.Slug, su, ma, uc, f.UpdatedAt)
	return err
}

// SyncDeletePracticeProblemFlags 接收 slug string，删除对应题目状态。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeProblemFlags(slug string) error {
	_, err := s.db().Exec(`DELETE FROM practice_problem_flags WHERE slug=?`, slug)
	return err
}

// GetPracticeProblemFlags 按 slug string 读取题目状态，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeProblemFlags(slug string) (*PracticeProblemFlags, error) {
	var f PracticeProblemFlags
	var su, ma, uc int
	err := s.db().QueryRow(`SELECT slug, suspended, mastered, unordered_cmp, updated_at FROM practice_problem_flags WHERE slug=?`, slug).
		Scan(&f.Slug, &su, &ma, &uc, &f.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	f.Suspended, f.Mastered, f.UnorderedCmp = su != 0, ma != 0, uc != 0
	return &f, err
}

// ListPracticeProblemFlags 无参数。返回题目状态列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeProblemFlags() ([]PracticeProblemFlags, error) {
	rows, err := s.db().Query(`SELECT slug, suspended, mastered, unordered_cmp, updated_at FROM practice_problem_flags ORDER BY slug ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeProblemFlags{}
	for rows.Next() {
		var f PracticeProblemFlags
		var su, ma, uc int
		if err := rows.Scan(&f.Slug, &su, &ma, &uc, &f.UpdatedAt); err != nil {
			return nil, err
		}
		f.Suspended, f.Mastered, f.UnorderedCmp = su != 0, ma != 0, uc != 0
		out = append(out, f)
	}
	return out, rows.Err()
}

// ---------------------------------------------------------------- Custom Lists (synced only when kind == "custom")

// SavePracticeList 接收 l PracticeList（待保存的业务数据），保存题单，仅登记自建题单。返回保存后的记录或校验、存储或事务错误。
func (s *Store) SavePracticeList(l PracticeList) (*PracticeList, error) {
	return localWrite(s, func(s *Store) (*PracticeList, error) {
		l.Name = strings.TrimSpace(l.Name)
		if l.Name == "" {
			return nil, errors.New("题单名称不能为空")
		}
		if l.ID == "" {
			l.ID = uuid.NewString()
		}
		if l.Kind == "" {
			l.Kind = "custom"
		}
		l.UpdatedAt = time.Now().UTC().Unix()
		if err := s.SyncUpsertPracticeList(l); err != nil {
			return nil, err
		}
		if l.Kind == "custom" {
			s.recordSyncChange("list", l.ID, false)
		}
		return &l, nil
	})
}

// DeletePracticeList 接收 id（string，记录标识），删除自建题单。返回校验、存储或事务错误。
func (s *Store) DeletePracticeList(id string) error {
	return s.write(func(s *Store) error {
		if err := s.SyncDeletePracticeList(id); err != nil {
			return err
		}
		s.recordSyncChange("list", id, true)
		return nil
	})
}

// SyncUpsertPracticeList 接收 l PracticeList，按稳定标识写入题单。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeList(l PracticeList) error {
	if l.Slugs == nil {
		l.Slugs = []string{}
	}
	raw, _ := json.Marshal(l.Slugs)
	if l.UpdatedAt == 0 {
		l.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO practice_lists (id, name, kind, slugs, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind, slugs=excluded.slugs, updated_at=excluded.updated_at
	`, l.ID, l.Name, l.Kind, string(raw), l.UpdatedAt)
	return err
}

// SyncDeletePracticeList 接收 id string，删除对应题单。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeList(id string) error {
	_, err := s.db().Exec(`DELETE FROM practice_lists WHERE id=?`, id)
	return err
}

// ListPracticeLists 接收筛选标记 customOnly（bool），同步时只读自建题单。返回题单列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeLists(customOnly bool) ([]PracticeList, error) {
	q := `SELECT id, name, kind, slugs, updated_at FROM practice_lists`
	if customOnly {
		q += ` WHERE kind='custom'`
	}
	q += ` ORDER BY updated_at DESC, id ASC`
	rows, err := s.db().Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeList{}
	for rows.Next() {
		var l PracticeList
		var raw string
		if err := rows.Scan(&l.ID, &l.Name, &l.Kind, &raw, &l.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(raw), &l.Slugs); err != nil {
			return nil, err
		}
		if l.Slugs == nil {
			l.Slugs = []string{}
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// GetPracticeList 接收题单标识 id，返回题单及按序题号。单条查询无需锁，缺失、读取及解码错误分别上报。
// GetPracticeList 按 id string 读取题单，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeList(id string) (*PracticeList, error) {
	var l PracticeList
	var raw string
	err := s.db().QueryRow(`SELECT id, name, kind, slugs, updated_at FROM practice_lists WHERE id=?`, id).Scan(&l.ID, &l.Name, &l.Kind, &raw, &l.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(raw), &l.Slugs); err != nil {
		return nil, err
	}
	if l.Slugs == nil {
		l.Slugs = []string{}
	}
	return &l, err
}

// ---------------------------------------------------------------- Interviews & Messages (synced)

// SavePracticeInterview 接收 iv PracticeInterview（待保存的业务数据），保存面试进度。返回保存后的记录或校验、存储或事务错误。
func (s *Store) SavePracticeInterview(iv PracticeInterview) (*PracticeInterview, error) {
	return localWrite(s, func(s *Store) (*PracticeInterview, error) {
		if iv.ID == "" {
			iv.ID = uuid.NewString()
		}
		if iv.StartedAt.IsZero() {
			iv.StartedAt = time.Now().UTC()
		}
		if iv.Status == "" {
			iv.Status = "active"
		}
		iv.UpdatedAt = time.Now().UTC().Unix()
		if err := s.SyncUpsertPracticeInterview(iv); err != nil {
			return nil, err
		}
		s.recordSyncChange("interview", iv.ID, false)
		return &iv, nil
	})
}

// DeletePracticeInterview 接收 id（string，记录标识），删除面试及其消息。返回校验、存储或事务错误。
func (s *Store) DeletePracticeInterview(id string) error {
	return s.write(func(s *Store) error {
		msgs, err := s.ListInterviewMessages(id)
		if err != nil {
			return err
		}
		if err := s.SyncDeletePracticeInterview(id); err != nil {
			return err
		}
		s.recordSyncChange("interview", id, true)
		for _, m := range msgs {
			s.recordSyncChange("interview_msg", m.ID, true)
		}
		return nil
	})
}

// SyncUpsertPracticeInterview 接收 iv PracticeInterview，按稳定标识写入面试。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeInterview(iv PracticeInterview) error {
	if iv.WeakTags == nil {
		iv.WeakTags = []string{}
	}
	wtRaw, _ := json.Marshal(iv.WeakTags)
	if iv.ScoresJSON == "" {
		iv.ScoresJSON = "{}"
	}
	if iv.UpdatedAt == 0 {
		iv.UpdatedAt = time.Now().UTC().Unix()
	}
	var finArg any
	if iv.FinishedAt != nil && !iv.FinishedAt.IsZero() {
		finArg = iv.FinishedAt.UTC()
	}
	_, err := s.db().Exec(`
		INSERT INTO practice_interviews (id, kind, topic, status, stage, started_at, finished_at, report, scores_json, weak_tags, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			kind=excluded.kind, topic=excluded.topic, status=excluded.status, stage=excluded.stage,
			finished_at=excluded.finished_at, report=excluded.report, scores_json=excluded.scores_json,
			weak_tags=excluded.weak_tags, updated_at=excluded.updated_at
	`, iv.ID, iv.Kind, iv.Topic, iv.Status, iv.Stage, iv.StartedAt.UTC(), finArg, iv.Report, iv.ScoresJSON, string(wtRaw), iv.UpdatedAt)
	return err
}

// SyncDeletePracticeInterview 接收 id string，删除对应面试。同时移除所属消息，由调用方的事务保障原子性。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeInterview(id string) error {
	if _, err := s.db().Exec(`DELETE FROM practice_interview_messages WHERE interview_id=?`, id); err != nil {
		return err
	}
	_, err := s.db().Exec(`DELETE FROM practice_interviews WHERE id=?`, id)
	return err
}

// ListPracticeInterviews 无参数。返回面试列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeInterviews() ([]PracticeInterview, error) {
	rows, err := s.db().Query(`SELECT id, kind, topic, status, stage, started_at, finished_at, report, scores_json, weak_tags, updated_at FROM practice_interviews ORDER BY started_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeInterview{}
	for rows.Next() {
		var iv PracticeInterview
		var fin sql.NullTime
		var wt string
		if err := rows.Scan(&iv.ID, &iv.Kind, &iv.Topic, &iv.Status, &iv.Stage, &iv.StartedAt, &fin, &iv.Report, &iv.ScoresJSON, &wt, &iv.UpdatedAt); err != nil {
			return nil, err
		}
		if fin.Valid {
			t := fin.Time.UTC()
			iv.FinishedAt = &t
		}
		if err := json.Unmarshal([]byte(wt), &iv.WeakTags); err != nil {
			return nil, err
		}
		out = append(out, iv)
	}
	return out, rows.Err()
}

// GetPracticeInterview 接收面试标识 id，返回面试和消息或完整的读取错误。快照内两次读取复用同一事务。
// GetPracticeInterview 按 id string 读取面试，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeInterview(id string) (*PracticeInterview, error) {
	var iv PracticeInterview
	var fin sql.NullTime
	var wt string
	err := s.db().QueryRow(`SELECT id, kind, topic, status, stage, started_at, finished_at, report, scores_json, weak_tags, updated_at FROM practice_interviews WHERE id=?`, id).
		Scan(&iv.ID, &iv.Kind, &iv.Topic, &iv.Status, &iv.Stage, &iv.StartedAt, &fin, &iv.Report, &iv.ScoresJSON, &wt, &iv.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if fin.Valid {
		t := fin.Time.UTC()
		iv.FinishedAt = &t
	}
	if err := json.Unmarshal([]byte(wt), &iv.WeakTags); err != nil {
		return nil, err
	}
	iv.Messages, err = s.ListInterviewMessages(id)
	if err != nil {
		return nil, err
	}
	return &iv, nil
}

// AddInterviewMessage 接收 m InterviewMessage（待保存的业务数据），追加单条面试消息。返回保存后的记录或校验、存储或事务错误。
func (s *Store) AddInterviewMessage(m InterviewMessage) (*InterviewMessage, error) {
	return localWrite(s, func(s *Store) (*InterviewMessage, error) {
		if m.ID == "" {
			m.ID = uuid.NewString()
		}
		if m.CreatedAt.IsZero() {
			m.CreatedAt = time.Now().UTC()
		}
		if err := s.SyncUpsertInterviewMessage(m); err != nil {
			return nil, err
		}
		s.recordSyncChange("interview_msg", m.ID, false)
		return &m, nil
	})
}

// SyncUpsertInterviewMessage 接收 m InterviewMessage，按稳定标识写入面试消息。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertInterviewMessage(m InterviewMessage) error {
	_, err := s.db().Exec(`
		INSERT INTO practice_interview_messages (id, interview_id, role, content, created_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET content=excluded.content
	`, m.ID, m.InterviewID, m.Role, m.Content, m.CreatedAt.UTC())
	return err
}

// SyncDeleteInterviewMessage 接收 id string，删除对应面试消息。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeleteInterviewMessage(id string) error {
	_, err := s.db().Exec(`DELETE FROM practice_interview_messages WHERE id=?`, id)
	return err
}

// ListInterviewMessages 接收面试标识 interviewID（string），空值读取所有面试消息。返回面试消息列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListInterviewMessages(interviewID string) ([]InterviewMessage, error) {
	q := `SELECT id, interview_id, role, content, created_at FROM practice_interview_messages`
	var args []any
	if interviewID != "" {
		q += ` WHERE interview_id=?`
		args = append(args, interviewID)
	}
	q += ` ORDER BY created_at ASC, id ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InterviewMessage{}
	for rows.Next() {
		var m InterviewMessage
		if err := rows.Scan(&m.ID, &m.InterviewID, &m.Role, &m.Content, &m.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// GetInterviewMessage 按 id string 读取面试消息，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetInterviewMessage(id string) (*InterviewMessage, error) {
	var m InterviewMessage
	err := s.db().QueryRow(`SELECT id, interview_id, role, content, created_at FROM practice_interview_messages WHERE id=?`, id).
		Scan(&m.ID, &m.InterviewID, &m.Role, &m.Content, &m.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &m, err
}

// ---------------------------------------------------------------- Decks, Cards, Card Reviews (synced)

// SavePracticeDeck 接收 d PracticeDeck（待保存的业务数据），保存牌组。返回保存后的记录或校验、存储或事务错误。
func (s *Store) SavePracticeDeck(d PracticeDeck) (*PracticeDeck, error) {
	return localWrite(s, func(s *Store) (*PracticeDeck, error) {
		d.Name = strings.TrimSpace(d.Name)
		if d.Name == "" {
			return nil, errors.New("牌组名称不能为空")
		}
		if d.ID == "" {
			d.ID = uuid.NewString()
		}
		d.UpdatedAt = time.Now().UTC().Unix()
		if err := s.SyncUpsertPracticeDeck(d); err != nil {
			return nil, err
		}
		s.recordSyncChange("deck", d.ID, false)
		return &d, nil
	})
}

// DeletePracticeDeck 接收 id（string，记录标识），移除非默认牌组并迁回卡片。返回校验、存储或事务错误。
func (s *Store) DeletePracticeDeck(id string) error {
	return s.write(func(s *Store) error {
		if id == DefaultPracticeDeckID {
			return errors.New("不能删除默认牌组")
		}
		cards, err := s.listStoredCards(id, "", true)
		if err != nil {
			return err
		}
		if err := s.SyncDeletePracticeDeck(id); err != nil {
			return err
		}
		s.recordSyncChange("deck", id, true)
		for _, c := range cards {
			s.recordSyncChange("card", c.ID, false)
		}
		return nil
	})
}

// SyncUpsertPracticeDeck 接收 d PracticeDeck，按稳定标识写入牌组。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeDeck(d PracticeDeck) error {
	su := 0
	if d.Suspended {
		su = 1
	}
	if d.UpdatedAt == 0 {
		d.UpdatedAt = time.Now().UTC().Unix()
	}
	_, err := s.db().Exec(`
		INSERT INTO practice_decks (id, name, suspended, sort, updated_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, suspended=excluded.suspended, sort=excluded.sort, updated_at=excluded.updated_at
	`, d.ID, d.Name, su, d.Sort, d.UpdatedAt)
	return err
}

// SyncDeletePracticeDeck 接收 id string，删除对应牌组。先将卡片迁回默认牌组，由调用方的事务保障原子性。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeDeck(id string) error {
	if _, err := s.db().Exec(`UPDATE practice_cards SET deck_id='default', updated_at=? WHERE deck_id=?`, time.Now().UTC().Unix(), id); err != nil {
		return err
	}
	_, err := s.db().Exec(`DELETE FROM practice_decks WHERE id=?`, id)
	return err
}

// ListPracticeDecks 无参数。返回牌组列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeDecks() ([]PracticeDeck, error) {
	rows, err := s.db().Query(`SELECT id, name, suspended, sort, updated_at FROM practice_decks ORDER BY sort ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeDeck{}
	for rows.Next() {
		var d PracticeDeck
		var su int
		if err := rows.Scan(&d.ID, &d.Name, &su, &d.Sort, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.Suspended = su != 0
		out = append(out, d)
	}
	return out, rows.Err()
}

// GetPracticeDeck 按 id string 读取牌组，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeDeck(id string) (*PracticeDeck, error) {
	var d PracticeDeck
	var su int
	err := s.db().QueryRow(`SELECT id, name, suspended, sort, updated_at FROM practice_decks WHERE id=?`, id).
		Scan(&d.ID, &d.Name, &su, &d.Sort, &d.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	d.Suspended = su != 0
	return &d, err
}

// SavePracticeCard 接收 c PracticeCard（待保存的业务数据），保存卡片并维护逐字段版本。返回保存后的记录或校验、存储或事务错误。
func (s *Store) SavePracticeCard(c PracticeCard) (*PracticeCard, error) {
	// 事务回调只透传卡片，返回保存结果或错误。独立编辑与从资料制卡共享字段时钟和同步登记逻辑。
	return localWrite(s, func(unit *Store) (*PracticeCard, error) { return unit.saveCardInTransaction(c) })
}

// saveCardInTransaction 接收待保存卡片，返回已保存的副本或校验、读写错误。调用者持有事务，不能在单连接宿主内再开启写事务。
func (s *Store) saveCardInTransaction(c PracticeCard) (*PracticeCard, error) {
	if s.tx == nil {
		return nil, errors.New("卡片保存缺少事务")
	}
	c.Front = strings.TrimSpace(c.Front)
	if c.Front == "" {
		return nil, errors.New("卡片正面不能为空")
	}
	if c.ID == "" {
		c.ID = uuid.NewString()
	}
	if c.DeckID == "" {
		c.DeckID = DefaultPracticeDeckID
	}
	if c.Kind != "cloze" && c.Kind != "concept" {
		c.Kind = "qa"
	}
	if c.Status == "" {
		c.Status = "active"
	}
	if c.SourceKind == "" {
		c.SourceKind = "manual"
	}
	now := time.Now().UTC().Unix()
	nowNano := time.Now().UTC().UnixMicro()
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	// 只推进实际变动字段的时钟，避免另一台设备对无关字段的修改被覆盖。
	fts := map[string]int64{}
	prev, err := s.GetPracticeCard(c.ID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, err
	}
	if prev != nil {
		// 在同一写事务中核对旧身份，所有本地编辑入口都不能绕过编号保护。
		// 远端合入和备份恢复沿用各自的原始标识，不按本机当前卡面重新分配评分。
		if err := domain.CheckClozeIdentity(prev.Kind, prev.Front, c.Kind, c.Front); err != nil {
			return nil, err
		}
		// 编辑器可能只提交正反面。不能把缺失的来源当作解除面试授权限制的指令。
		if prev.SourceKind == "interview" {
			c.SourceKind, c.SourceID, c.SourceURL = prev.SourceKind, prev.SourceID, prev.SourceURL
		}
		for k, v := range prev.FieldTS {
			fts[k] = v
		}
		if prev.DeckID != c.DeckID {
			fts["deck_id"] = maxInt64(fts["deck_id"]+1, nowNano)
		}
		if prev.Kind != c.Kind {
			fts["kind"] = maxInt64(fts["kind"]+1, nowNano)
		}
		if prev.Front != c.Front {
			fts["front"] = maxInt64(fts["front"]+1, nowNano)
		}
		if prev.Back != c.Back {
			fts["back"] = maxInt64(fts["back"]+1, nowNano)
		}
		if prev.Status != c.Status {
			fts["status"] = maxInt64(fts["status"]+1, nowNano)
		}
		prevTags, _ := json.Marshal(prev.Tags)
		newTags, _ := json.Marshal(c.Tags)
		if string(prevTags) != string(newTags) {
			fts["tags"] = maxInt64(fts["tags"]+1, nowNano)
		}
	} else {
		for _, k := range []string{"deck_id", "kind", "front", "back", "status", "tags"} {
			fts[k] = nowNano
		}
	}
	c.FieldTS = fts
	if err := s.SyncUpsertPracticeCard(c); err != nil {
		return nil, err
	}
	s.recordSyncChange("card", c.ID, false)
	return &c, nil
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

// errCardPrivacy 表示同号卡片的授权分类冲突，错误信息不携带任何一端的卡面或标题。
var errCardPrivacy = errors.New("同一张卡片不能跨面试授权范围合并，请核对记录来源")

// DeletePracticeCard 接收 id（string，记录标识），移除卡片及其评分。返回校验、存储或事务错误。
func (s *Store) DeletePracticeCard(id string) error {
	return s.write(func(s *Store) error {
		revs, err := s.ListPracticeCardReviews(id)
		if err != nil {
			return err
		}
		// 与原卡一起登记子项墓碑，评分撤销则不触碰疑问。
		doubts, err := s.doubtRows("", id)
		if err != nil {
			return err
		}
		for _, d := range doubts {
			s.recordSyncChange(doubtKind, d.ID, true)
		}
		steps, err := s.relearnRows("", "", id)
		if err != nil {
			return err
		}
		for _, step := range steps {
			s.recordSyncChange("relearn", step.ID, true)
		}
		voids, err := s.voidRecords("", id, true)
		if err != nil {
			return err
		}
		for _, v := range voids {
			s.recordSyncChange("review_void", v.EntityID, true)
		}
		if err := s.SyncDeletePracticeCard(id); err != nil {
			return err
		}
		s.recordSyncChange("card", id, true)
		for _, r := range revs {
			s.recordSyncChange("card_review", r.ID, true)
		}
		return nil
	})
}

// 多设备独立导入相同卡时沿用较早创建时间，避免另一端较早的真实评分被判定为发生在创建之前。
// SyncUpsertPracticeCard 接收 c PracticeCard，按稳定标识写入知识卡片。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeCard(c PracticeCard) error {
	if c.Tags == nil {
		c.Tags = []string{}
	}
	tagsRaw, _ := json.Marshal(c.Tags)
	if c.FieldTS == nil {
		c.FieldTS = map[string]int64{}
	}
	ftsRaw, _ := json.Marshal(c.FieldTS)
	now := time.Now().UTC().Unix()
	if c.CreatedAt == 0 {
		c.CreatedAt = now
	}
	if c.UpdatedAt == 0 {
		c.UpdatedAt = now
	}
	if c.DeckID == "" {
		c.DeckID = DefaultPracticeDeckID
	}
	// 远端直接覆盖和冲突裁决也会走此入口。把归属比较放进同一条写语句，避免读后被另一连接换版。
	// 同一标识若跨越面试边界，继续写入会让私人卡面或历史评分流入普通备份，因此整项拒绝。
	result, err := s.db().Exec(`
		INSERT INTO practice_cards (id, deck_id, kind, front, back, tags, source_kind, source_id, source_url, status, field_ts, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET
			deck_id=excluded.deck_id, kind=excluded.kind, front=excluded.front, back=excluded.back,
			tags=excluded.tags, source_kind=excluded.source_kind, source_id=excluded.source_id,
			source_url=excluded.source_url, status=excluded.status, field_ts=excluded.field_ts,
   created_at=CASE WHEN practice_cards.source_kind='card_pack' AND excluded.source_kind='card_pack' THEN min(practice_cards.created_at,excluded.created_at) ELSE practice_cards.created_at END,
   updated_at=excluded.updated_at
		WHERE (practice_cards.source_kind='interview') = (excluded.source_kind='interview')
	`, c.ID, c.DeckID, c.Kind, c.Front, c.Back, string(tagsRaw), c.SourceKind, c.SourceID, c.SourceURL, c.Status, string(ftsRaw), c.CreatedAt, c.UpdatedAt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n == 0 {
		return errCardPrivacy
	}
	return err
}

// SyncDeletePracticeCard 接收 id string，删除对应知识卡片。同时移除所属评分，由调用方的事务保障原子性。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeCard(id string) error {
	if _, err := s.db().Exec("DELETE FROM practice_review_doubts WHERE card_id=?", id); err != nil {
		return err
	}
	if _, err := s.db().Exec("DELETE FROM practice_relearn WHERE card_id=?", id); err != nil {
		return err
	}
	if _, err := s.db().Exec("DELETE FROM practice_review_voids WHERE card_id=?", id); err != nil {
		return err
	}
	if _, err := s.db().Exec(`DELETE FROM practice_card_reviews WHERE card_id=?`, id); err != nil {
		return err
	}
	_, err := s.db().Exec(`DELETE FROM practice_cards WHERE id=?`, id)
	return err
}

// ListPracticeCards 接收牌组和状态（string），空值不限制该条件。返回知识卡片列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeCards(deckID, status string) ([]PracticeCard, error) {
	return s.listStoredCards(deckID, status, false)
}

// listStoredCards 接收牌组、状态和是否包含已收回卡，返回当前快照内的卡片或读取错误。
// 普通目录与排期隐藏已撤销的卡，备份、同步与牌组删除需要完整集合，避免遗漏跨端保留的作答。
func (s *Store) listStoredCards(deckID, status string, all bool) ([]PracticeCard, error) {
	q := `SELECT id, deck_id, kind, front, back, tags, source_kind, source_id, source_url, status, field_ts, created_at, updated_at FROM practice_cards WHERE 1=1`
	if !all && status != "withdrawn" {
		q += " AND status!='withdrawn'"
	}
	var args []any
	if deckID != "" {
		q += ` AND deck_id=?`
		args = append(args, deckID)
	}
	if status != "" {
		q += ` AND status=?`
		args = append(args, status)
	}
	q += ` ORDER BY updated_at DESC, id ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeCard{}
	for rows.Next() {
		var c PracticeCard
		var tagsStr, ftsStr string
		if err := rows.Scan(&c.ID, &c.DeckID, &c.Kind, &c.Front, &c.Back, &tagsStr, &c.SourceKind, &c.SourceID, &c.SourceURL, &c.Status, &ftsStr, &c.CreatedAt, &c.UpdatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(tagsStr), &c.Tags); err != nil {
			return nil, err
		}
		if c.Tags == nil {
			c.Tags = []string{}
		}
		if err := json.Unmarshal([]byte(ftsStr), &c.FieldTS); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// GetPracticeCard 按 id string 读取知识卡片，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeCard(id string) (*PracticeCard, error) {
	var c PracticeCard
	var tagsStr, ftsStr string
	err := s.db().QueryRow(`SELECT id, deck_id, kind, front, back, tags, source_kind, source_id, source_url, status, field_ts, created_at, updated_at FROM practice_cards WHERE id=?`, id).
		Scan(&c.ID, &c.DeckID, &c.Kind, &c.Front, &c.Back, &tagsStr, &c.SourceKind, &c.SourceID, &c.SourceURL, &c.Status, &ftsStr, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(tagsStr), &c.Tags); err != nil {
		return nil, err
	}
	if c.Tags == nil {
		c.Tags = []string{}
	}
	if err := json.Unmarshal([]byte(ftsStr), &c.FieldTS); err != nil {
		return nil, err
	}
	return &c, nil
}

// AddPracticeCardReview 接收 r PracticeCardReview（待保存的业务数据），追加独立的复习事件。返回保存后的记录或校验、存储或事务错误。
func (s *Store) AddPracticeCardReview(r PracticeCardReview) (*PracticeCardReview, error) {
	return s.commitCardReview(r, "", time.Time{}, false)
}

// commitCardReview 接收评分 r、可选内容摘要 version、服务端时刻 now 和重练开关 relearn，返回已提交的评分或冲突、存储错误。
// 以同一个事务读取回执、撤销和内容版本，离线重试不能复活已撤销的成绩。
func (s *Store) commitCardReview(r PracticeCardReview, version string, now time.Time, relearn bool) (*PracticeCardReview, error) {
	return localWrite(s, func(s *Store) (*PracticeCardReview, error) {
		if r.CardID == "" {
			return nil, errors.New("card_id 不能为空")
		}
		// 使用事务读取相同操作号，避免网络重试产生第二次排期或覆盖另一挖空的成绩。
		if r.ID == "" {
			r.ID = uuid.NewString()
		} else if prev, err := s.GetPracticeCardReview(r.ID); err == nil {
			if prev.CardID != r.CardID || prev.Cloze != r.Cloze || prev.firstGrade() != r.Grade || version != "" && prev.ReviewedAt.Unix() != r.ReviewedAt.Unix() {
				return nil, errReuse
			}
			return prev, nil
		} else if !errors.Is(err, ErrNotFound) {
			return nil, err
		}
		if card, err := s.voidOwner(r.ID); err != nil {
			return nil, err
		} else if card != "" {
			return nil, errReviewVoided
		}
		if version != "" {
			if err := s.checkCardVersion(r, version, now); err != nil {
				return nil, err
			}
		}
		if r.ReviewedAt.IsZero() {
			r.ReviewedAt = time.Now().UTC()
		}
		if err := s.SyncUpsertPracticeCardReview(r); err != nil {
			return nil, err
		}
		s.recordSyncChange("card_review", r.ID, false)
		// 仅新客户端主动请求临时重练时保存起点。旧库导入和历史评分重放不创建新的重练任务。
		if relearn && r.Grade == "again" {
			if version == "" {
				card, err := s.GetPracticeCard(r.CardID)
				if err != nil {
					return nil, err
				}
				version = cardBaseline(*card)
				if err = s.checkCardVersion(r, version, now); err != nil {
					return nil, err
				}
			}
			root := domain.RelearnEvent{ID: r.ID, Review: r.ID, Card: r.CardID, Cloze: r.Cloze, Version: version, Action: "start", Order: r.ReviewedAt.Unix() * 1000}
			if _, err := s.putRelearn(root, true); err != nil {
				return nil, err
			}
		}
		return &r, nil
	})
}

// SyncUpsertPracticeCardReview 接收 r PracticeCardReview，按稳定标识写入复习评分。单条写入复用当前事务，返回存储错误，不重复登记远端变更。
func (s *Store) SyncUpsertPracticeCardReview(r PracticeCardReview) error {
	changes, err := r.Changes.Merge(nil)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(changes)
	if err != nil {
		return err
	}
	// 保留首次自评。更新可重建的生效等级，确保目标、证据和排期的读取在同一提交后同时变化。
	effective, _ := changes.Effective(r.firstGrade())
	_, err = s.db().Exec(`
        INSERT INTO practice_card_reviews (id, card_id, cloze, grade, reviewed_at,changes_json,original_grade) VALUES (?, ?, ?, ?, ?,?,?)
        ON CONFLICT(id) DO UPDATE SET changes_json=excluded.changes_json,grade=excluded.grade,original_grade=excluded.original_grade
    `, r.ID, r.CardID, r.Cloze, effective, r.ReviewedAt.UTC(), string(raw), r.firstGrade())
	return err
}

// SyncDeletePracticeCardReview 接收 id string，删除对应复习评分。单条语句无需额外加锁。返回存储错误，不产生新出站记录。
func (s *Store) SyncDeletePracticeCardReview(id string) error {
	_, err := s.db().Exec(`DELETE FROM practice_card_reviews WHERE id=?`, id)
	return err
}

// DeletePracticeCardReview 接收 id（string，记录标识），撤销一次复习评分。返回校验、存储或事务错误。
func (s *Store) DeletePracticeCardReview(id string) error {
	return s.write(func(s *Store) error {
		r, err := s.GetPracticeCardReview(id)
		if errors.Is(err, ErrNotFound) {
			card, e := s.voidOwner(id)
			if e != nil {
				return e
			}
			if card != "" {
				return nil
			}
		}
		if err != nil {
			return err
		}
		// 先登记所有已知子项的删除。并发产生的新步骤由原评分的撤销标记统一阻断。
		steps, err := s.relearnRows("", id, r.CardID)
		if err != nil {
			return err
		}
		for _, e := range steps {
			s.recordSyncChange("relearn", e.ID, true)
		}
		if err = s.putVoid(id, r.CardID, true); err != nil {
			return err
		}
		s.recordSyncChange("review_void", id, false)
		s.recordSyncChange("card_review", id, true)
		return nil
	})
}

// ListPracticeCardReviews 接收卡片标识 cardID（string），空值不过滤卡片。返回复习评分列表或查询错误，游标读取失败不能把部分结果当作完整快照。
func (s *Store) ListPracticeCardReviews(cardID string) ([]PracticeCardReview, error) {
	q := `SELECT id, card_id, cloze, COALESCE(original_grade,grade), reviewed_at, changes_json FROM practice_card_reviews`
	var args []any
	if cardID != "" {
		q += ` WHERE card_id=?`
		args = append(args, cardID)
	}
	q += ` ORDER BY reviewed_at ASC, id ASC`
	rows, err := s.db().Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PracticeCardReview{}
	for rows.Next() {
		var r PracticeCardReview
		if err := r.loadChanges(rows); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetPracticeCardReview 按 id string 读取复习评分，返回记录、ErrNotFound 或查询错误。单行读取无需额外加锁。
func (s *Store) GetPracticeCardReview(id string) (*PracticeCardReview, error) {
	var r PracticeCardReview
	err := r.loadChanges(s.db().QueryRow(`SELECT id, card_id, cloze, COALESCE(original_grade,grade), reviewed_at, changes_json FROM practice_card_reviews WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &r, err
}

// ---------------------------------------------------------------- Settings (synced & local)

// GetPracticeSettings 无参数，优先读取模块偏好并兼容旧设置。返回规范化偏好或读取、解密错误。
func (s *Store) GetPracticeSettings() (PracticeSettings, error) {
	cfg := DefaultPracticeSettings()
	ok, err := s.readPreferences(&cfg)
	if err != nil || !ok {
		return DefaultPracticeSettings(), err
	}
	// 缺失字段或未知版本值回退标准视图，保证旧设备仍能操作已有计划。
	// 旧设备的零值表示沿用每周三天；周日对应最低位，越界值不能把整周意外设为休息。
	if cfg.WeeklyDays < 0 || cfg.WeeklyDays > 7 {
		cfg.WeeklyDays = 0
	}
	if cfg.RestDays < 0 || cfg.RestDays > 127 {
		cfg.RestDays = 0
	}
	if cfg.Density != "compact" && cfg.Density != "pro" {
		cfg.Density = ""
	}
	if cfg.DailyCount < 1 || cfg.DailyCount > 5 {
		cfg.DailyCount = 2
	}
	if cfg.DailyNewCards <= 0 {
		cfg.DailyNewCards = 10
	}
	if cfg.DailyMaxReviews <= 0 {
		cfg.DailyMaxReviews = 50
	}
	if cfg.RunTimeoutSec <= 0 || cfg.RunTimeoutSec > 30 {
		cfg.RunTimeoutSec = 2
	}
	return cfg, nil
}

// SavePracticeSettings 接收 cfg PracticeSettings（待保存的业务数据），保存可携带的学习偏好。返回校验、存储或事务错误。
func (s *Store) SavePracticeSettings(cfg PracticeSettings) error {
	return s.write(func(s *Store) error {
		if err := s.SyncSavePracticeSettings(cfg); err != nil {
			return err
		}
		s.recordSyncChange("settings", "practice", false)
		return nil
	})
}

// SyncSavePracticeSettings 接收偏好 cfg（PracticeSettings），规范化旧值后写入当前事务，返回加密或存储错误，不登记回传。
func (s *Store) SyncSavePracticeSettings(cfg PracticeSettings) error {
	// 缺失字段或未知版本值回退标准视图，保证旧设备仍能操作已有计划。
	// 旧设备的零值表示沿用每周三天；周日对应最低位，越界值不能把整周意外设为休息。
	if cfg.WeeklyDays < 0 || cfg.WeeklyDays > 7 {
		cfg.WeeklyDays = 0
	}
	if cfg.RestDays < 0 || cfg.RestDays > 127 {
		cfg.RestDays = 0
	}
	if cfg.Density != "compact" && cfg.Density != "pro" {
		cfg.Density = ""
	}
	if cfg.DailyCount < 1 || cfg.DailyCount > 5 {
		cfg.DailyCount = 2
	}
	if cfg.DifficultyPref == "" {
		cfg.DifficultyPref = "balanced"
	}
	if cfg.DailyNewCards <= 0 {
		cfg.DailyNewCards = 10
	}
	if cfg.DailyMaxReviews <= 0 {
		cfg.DailyMaxReviews = 50
	}
	if cfg.RunTimeoutSec <= 0 || cfg.RunTimeoutSec > 30 {
		cfg.RunTimeoutSec = 2
	}
	return s.storePreferences(cfg)
}

// GetPracticeLocalSettings 无参数，读取本机路径与授权，返回配置或读取错误。未配置时采用关闭敏感权限的零值。
func (s *Store) GetPracticeLocalSettings() (PracticeLocalSettings, error) {
	var cfg PracticeLocalSettings
	_, err := s.getSettingJSON(practiceLocalSettingsKey, &cfg)
	return cfg, err
}

// SavePracticeLocalSettings 接收本机配置 cfg（PracticeLocalSettings），单项写入内核设置，返回编码或存储错误，不登记同步。
func (s *Store) SavePracticeLocalSettings(cfg PracticeLocalSettings) error {
	// 远端不能替设备指定可执行程序或授予自己的面试读取权限，本机设置不登记到出站队列。
	cfg.GoBinaryPath = strings.TrimSpace(cfg.GoBinaryPath)
	return s.saveSettingJSON(practiceLocalSettingsKey, cfg)
}

// ---------------------------------------------------------------- cache.db helpers (NOT synced)

func (s *Store) GetPracticeContentCache(slug string) (*PracticeContentCache, error) {
	if s.cacheDB() == nil {
		return nil, ErrNotFound
	}
	var c PracticeContentCache
	err := s.cacheDB().QueryRow(`SELECT slug, html, samples_json, meta_json, code_template, fetched_at FROM practice_content WHERE slug=?`, slug).
		Scan(&c.Slug, &c.HTML, &c.SamplesJSON, &c.MetaJSON, &c.CodeTemplate, &c.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &c, err
}

func (s *Store) SavePracticeContentCache(c PracticeContentCache) error {
	if s.cacheDB() == nil {
		return nil
	}
	if c.FetchedAt == 0 {
		c.FetchedAt = time.Now().UTC().Unix()
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO practice_content (slug, html, samples_json, meta_json, code_template, fetched_at) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET html=excluded.html, samples_json=excluded.samples_json, meta_json=excluded.meta_json, code_template=excluded.code_template, fetched_at=excluded.fetched_at
	`, c.Slug, c.HTML, c.SamplesJSON, c.MetaJSON, c.CodeTemplate, c.FetchedAt)
	return err
}

// PracticeDailyCache is LeetCode's problem of the day for one (Beijing) date. Regenerable: cache.db.
type PracticeDailyCache struct {
	Date      string
	Slug      string
	PaidOnly  bool
	FetchedAt int64
}

func (s *Store) GetPracticeDailyCache(date string) (*PracticeDailyCache, error) {
	if s.cacheDB() == nil {
		return nil, ErrNotFound
	}
	d := PracticeDailyCache{Date: date}
	err := s.cacheDB().QueryRow(`SELECT slug, paid_only, fetched_at FROM practice_daily WHERE date=?`, date).Scan(&d.Slug, &d.PaidOnly, &d.FetchedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return &d, err
}

func (s *Store) SavePracticeDailyCache(d PracticeDailyCache) error {
	if s.cacheDB() == nil {
		return nil
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO practice_daily (date, slug, paid_only, fetched_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(date) DO UPDATE SET slug=excluded.slug, paid_only=excluded.paid_only, fetched_at=excluded.fetched_at
	`, d.Date, d.Slug, d.PaidOnly, d.FetchedAt)
	return err
}

func (s *Store) GetPracticeSolutionsCache(slug string) (string, int64, error) {
	if s.cacheDB() == nil {
		return "", 0, ErrNotFound
	}
	var raw string
	var at int64
	err := s.cacheDB().QueryRow(`SELECT items_json, fetched_at FROM practice_solutions WHERE slug=?`, slug).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return "", 0, ErrNotFound
	}
	return raw, at, err
}

func (s *Store) SavePracticeSolutionsCache(slug, itemsJSON string) error {
	if s.cacheDB() == nil {
		return nil
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO practice_solutions (slug, items_json, fetched_at) VALUES (?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET items_json=excluded.items_json, fetched_at=excluded.fetched_at
	`, slug, itemsJSON, time.Now().UTC().Unix())
	return err
}

func (s *Store) SavePracticeRunCache(slug, resultJSON string) error {
	if s.cacheDB() == nil {
		return nil
	}
	_, err := s.cacheDB().Exec(`
		INSERT INTO practice_runs (slug, result_json, ran_at) VALUES (?, ?, ?)
		ON CONFLICT(slug) DO UPDATE SET result_json=excluded.result_json, ran_at=excluded.ran_at
	`, slug, resultJSON, time.Now().UTC().Unix())
	return err
}
