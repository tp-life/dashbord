// 学习模块同步适配器统一处理本地导出、远端合入和回滚。
package practice

import (
	"context"
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// PracticeAdapter 负责学习模块的便携记录。目标和修订按不可变操作号合并，旧实体沿用原键。
// 本机授权、草稿保护密钥、待登记意图、题库与运行缓存均不属于跨端数据。
type PracticeAdapter struct {
	st               *Store
	invalidateMemory func()
	recheckSources   func()
	invalidateBudget func()
}

// NewPracticeAdapter 接收已迁移的学习仓储 st，返回适配器，无数据库读写或异常。
func NewPracticeAdapter(st *Store) *PracticeAdapter {
	return &PracticeAdapter{st: st}
}

// Module 无参数，返回原有同步模块标识，不产生错误。
func (a *PracticeAdapter) Module() string { return SyncModPractice }

// practiceAttemptPayload 沿用原作答键。无评估的历史记录省略新字段，避免迁移后无效重传。
type practiceAttemptPayload struct {
	Assessment *domain.Assessment `json:"assessment,omitempty"`
	Slug       string             `json:"slug"`
	Mode       string             `json:"mode"`
	StartedAt  int64              `json:"started_at"`
	FinishedAt int64              `json:"finished_at"`
	Grade      string             `json:"grade"`
	HintsUsed  int                `json:"hints_used"`
	UsedAnswer bool               `json:"used_answer"`
	Passed     bool               `json:"passed"`
	Code       string             `json:"code"`
	DurationS  int                `json:"duration_s"`
	Notes      string             `json:"notes"`
	AIReview   string             `json:"ai_review"`
}

type practiceDraftPayload struct {
	Code string `json:"code"`
}

type practiceAnswerPayload struct {
	ApproachMD string `json:"approach_md"`
	Code       string `json:"code"`
	Verified   bool   `json:"verified"`
	VerifyNote string `json:"verify_note,omitempty"`
	Model      string `json:"model"`
	CreatedAt  int64  `json:"created_at"`
}

type practiceFlagPayload struct {
	Suspended    bool `json:"suspended"`
	Mastered     bool `json:"mastered"`
	UnorderedCmp bool `json:"unordered_cmp"`
}

type practiceListPayload struct {
	Name  string   `json:"name"`
	Slugs []string `json:"slugs"`
}

type practiceInterviewPayload struct {
	Kind       string   `json:"kind"`
	Topic      string   `json:"topic"`
	Status     string   `json:"status"`
	Stage      string   `json:"stage"`
	StartedAt  int64    `json:"started_at"`
	FinishedAt int64    `json:"finished_at,omitempty"`
	Report     string   `json:"report"`
	ScoresJSON string   `json:"scores_json"`
	WeakTags   []string `json:"weak_tags,omitempty"`
}

type practiceInterviewMsgPayload struct {
	InterviewID string `json:"interview_id"`
	Role        string `json:"role"`
	Content     string `json:"content"`
	CreatedAt   int64  `json:"created_at"`
}

type practiceDeckPayload struct {
	Name      string `json:"name"`
	Suspended bool   `json:"suspended"`
	Sort      int    `json:"sort"`
}

type practiceCardPayload struct {
	DeckID     string           `json:"deck_id"`
	Kind       string           `json:"kind"`
	Front      string           `json:"front"`
	Back       string           `json:"back"`
	Tags       []string         `json:"tags"`
	SourceKind string           `json:"source_kind"`
	SourceID   string           `json:"source_id,omitempty"`
	SourceURL  string           `json:"source_url,omitempty"`
	Status     string           `json:"status"`
	FieldTS    map[string]int64 `json:"field_ts,omitempty"`
	CreatedAt  int64            `json:"created_at"`
}

type practiceCardReviewPayload struct {
	Changes    domain.RatingChanges `json:"changes,omitempty"`
	CardID     string               `json:"card_id"`
	Cloze      int                  `json:"cloze"`
	Grade      string               `json:"grade"`
	ReviewedAt int64                `json:"reviewed_at"`
}

// toAttemptPayload 接收作答 v（PracticeAttempt），返回不含本地删除状态的同步值。统一为秒级时间，无错误。
func toAttemptPayload(v PracticeAttempt) practiceAttemptPayload {
	return practiceAttemptPayload{
		Slug: v.Slug, Mode: v.Mode, StartedAt: v.StartedAt.UTC().Unix(), FinishedAt: v.FinishedAt.UTC().Unix(),
		Assessment: v.Assessment, Grade: v.Grade, HintsUsed: v.HintsUsed, UsedAnswer: v.UsedAnswer, Passed: v.Passed,
		Code: v.Code, DurationS: v.DurationS, Notes: v.Notes, AIReview: v.AIReview,
	}
}

// toInterviewPayload 接收面试 iv（PracticeInterview），返回规范化的面试主记录。未结束时不生成结束时间，无错误。
func toInterviewPayload(iv PracticeInterview) practiceInterviewPayload {
	var fin int64
	if iv.FinishedAt != nil && !iv.FinishedAt.IsZero() {
		fin = iv.FinishedAt.UTC().Unix()
	}
	wt := iv.WeakTags
	if wt == nil {
		wt = []string{}
	}
	return practiceInterviewPayload{
		Kind: iv.Kind, Topic: iv.Topic, Status: iv.Status, Stage: iv.Stage,
		StartedAt: iv.StartedAt.UTC().Unix(), FinishedAt: fin,
		Report: iv.Report, ScoresJSON: iv.ScoresJSON, WeakTags: wt,
	}
}

// toCardPayload 接收卡片 c（PracticeCard），返回带逐字段时钟的同步值。空标签统一为空数组，无错误。
func toCardPayload(c PracticeCard) practiceCardPayload {
	tags := c.Tags
	if tags == nil {
		tags = []string{}
	}
	return practiceCardPayload{
		DeckID: c.DeckID, Kind: c.Kind, Front: c.Front, Back: c.Back, Tags: tags,
		SourceKind: c.SourceKind, SourceID: c.SourceID, SourceURL: c.SourceURL,
		Status: c.Status, FieldTS: c.FieldTS, CreatedAt: c.CreatedAt,
	}
}

// makeRec 接收实体类型、稳定标识（string）和可编码载荷，返回同步记录。编码失败时导出层拒绝空摘要。
func makeRec(entityType, entityID string, payload any) syncer.ChangeRecord {
	raw, _ := json.Marshal(payload)
	h, _ := syncer.CanonicalHash(payload)
	return syncer.ChangeRecord{EntityType: entityType, EntityID: entityID, Hash: h, Payload: raw}
}

// collect 接收当前偏好 cfg 和面试授权 sensitive（bool），返回同一事务内的可携带记录。
// 每个类别都必须成功，不能将数据库读取故障伪装成空队列或删除。
func (a *PracticeAdapter) collect(cfg PracticeSettings, sensitive bool) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	includedCards := map[string]bool{}

	{
		atts, err := a.st.ListPracticeAttempts("")
		if err != nil {
			return nil, fmt.Errorf("ListPracticeAttempts: %w", err)
		}
		for _, v := range atts {
			out = append(out, makeRec("attempt", v.ID, toAttemptPayload(v)))
		}
	}
	{
		drafts, err := a.st.ListPracticeDrafts()
		if err != nil {
			return nil, fmt.Errorf("ListPracticeDrafts: %w", err)
		}
		for _, d := range drafts {
			out = append(out, makeRec("draft", d.Slug, practiceDraftPayload{Code: d.Code}))
		}
	}
	{
		answers, err := a.st.ListPracticeAnswers()
		if err != nil {
			return nil, fmt.Errorf("ListPracticeAnswers: %w", err)
		}
		for _, ans := range answers {
			out = append(out, makeRec("answer", ans.Slug, practiceAnswerPayload{
				ApproachMD: ans.ApproachMD, Code: ans.Code, Verified: ans.Verified,
				VerifyNote: ans.VerifyNote, Model: ans.Model, CreatedAt: ans.CreatedAt,
			}))
		}
	}
	{
		flags, err := a.st.ListPracticeProblemFlags()
		if err != nil {
			return nil, fmt.Errorf("ListPracticeProblemFlags: %w", err)
		}
		for _, f := range flags {
			out = append(out, makeRec("flag", f.Slug, practiceFlagPayload{
				Suspended: f.Suspended, Mastered: f.Mastered, UnorderedCmp: f.UnorderedCmp,
			}))
		}
	}
	{
		lists, err := a.st.ListPracticeLists(true)
		if err != nil {
			return nil, fmt.Errorf("ListPracticeLists: %w", err)
		}
		for _, l := range lists {
			slugs := l.Slugs
			if slugs == nil {
				slugs = []string{}
			}
			out = append(out, makeRec("list", l.ID, practiceListPayload{Name: l.Name, Slugs: slugs}))
		}
	}
	if sensitive {
		ivs, err := a.st.ListPracticeInterviews()
		if err != nil {
			return nil, fmt.Errorf("ListPracticeInterviews: %w", err)
		}
		for _, iv := range ivs {
			out = append(out, makeRec("interview", iv.ID, toInterviewPayload(iv)))
		}
	}
	if sensitive {
		msgs, err := a.st.ListInterviewMessages("")
		if err != nil {
			return nil, fmt.Errorf("ListInterviewMessages: %w", err)
		}
		for _, m := range msgs {
			out = append(out, makeRec("interview_msg", m.ID, practiceInterviewMsgPayload{
				InterviewID: m.InterviewID, Role: m.Role, Content: m.Content, CreatedAt: m.CreatedAt.UTC().Unix(),
			}))
		}
	}
	{
		decks, err := a.st.ListPracticeDecks()
		if err != nil {
			return nil, fmt.Errorf("ListPracticeDecks: %w", err)
		}
		for _, d := range decks {
			out = append(out, makeRec("deck", d.ID, practiceDeckPayload{Name: d.Name, Suspended: d.Suspended, Sort: d.Sort}))
		}
	}
	{
		cards, err := a.st.listStoredCards("", "", true)
		if err != nil {
			return nil, fmt.Errorf("ListPracticeCards: %w", err)
		}
		for _, c := range cards {
			if !sensitive && c.SourceKind == "interview" {
				includedCards[c.ID] = false
				continue
			}
			includedCards[c.ID] = true
			out = append(out, makeRec("card", c.ID, toCardPayload(c)))
		}
	}
	{
		revs, err := a.st.ListPracticeCardReviews("")
		if err != nil {
			return nil, fmt.Errorf("ListPracticeCardReviews: %w", err)
		}
		for _, r := range revs {
			if allowed, known := includedCards[r.CardID]; !allowed {
				if !known {
					return nil, errors.New("评分缺少知识卡片")
				}
				continue
			}
			out = append(out, makeRec("card_review", r.ID, practiceCardReviewPayload{
				CardID: r.CardID, Cloze: r.Cloze, Grade: r.firstGrade(), Changes: r.Changes, ReviewedAt: r.ReviewedAt.UTC().Unix(),
			}))
		}
	}
	// 疑问只能出自普通卡片，按父卡实际归属过滤，不能靠子项自行声明权限。
	doubts, err := a.st.doubtRows("", "")
	if err != nil {
		return nil, err
	}
	for _, d := range doubts {
		if !includedCards[d.Card] {
			return nil, errors.New("疑问缺少普通原卡")
		}
		out = append(out, makeRec(doubtKind, d.ID, d))
	}
	steps, err := a.st.relearnRows("", "", "")
	if err != nil {
		return nil, err
	}
	for _, e := range steps {
		// 每个步骤独立登记，隐私开关始终跟随所属卡片，不能仅靠步骤本身的内容判断。
		if includedCards[e.Card] {
			out = append(out, makeRec("relearn", e.ID, e))
		}
	}
	voids, err := a.st.voidRecords("", "", sensitive)
	if err != nil {
		return nil, err
	}
	out = append(out, voids...)
	// 跨类别保护点只包含稳定引用。正文继续按原实体导出，不允许在同步时重放导入请求。
	shares, err := a.st.ShareReceipts("")
	if err != nil {
		return nil, err
	}
	for _, r := range shares {
		out = append(out, makeRec(shareEntity, r.ID, r))
	}
	markers, err := a.st.growthMarkers("")
	if err != nil {
		return nil, err
	}
	out = append(out, markers...)
	research, err := a.st.ResearchRows("", "")
	if err != nil {
		return nil, err
	}
	for _, e := range research {
		out = append(out, makeRec(researchEntity, e.ID, e))
	}
	// 敏感内容连同场次与作答一起隔离。备份与实时同步的许可由调用方分别确定。
	library, err := a.st.LibraryRows("")
	if err != nil {
		return nil, err
	}
	for _, e := range library {
		if sensitive || !e.Private() {
			out = append(out, makeRec(libraryEntity, e.ID, e))
		}
	}
	editions, err := a.st.SubjectRows("")
	if err != nil {
		return nil, err
	}
	for _, e := range editions {
		out = append(out, makeRec(subjectEntity, e.ID, e))
	}
	entries, err := a.st.LanguageRows("", "")
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		out = append(out, makeRec(languageEntity, e.ID, e))
	}
	labs, err := a.st.LabRows("", "")
	if err != nil {
		return nil, err
	}
	for _, v := range labs {
		out = append(out, makeRec("lab_revision", v.ID, v))
	}
	drills, err := a.st.DrillHistory()
	if err != nil {
		return nil, err
	}
	for _, e := range drills {
		out = append(out, makeRec(e.Entity(), e.ID, e))
	}
	reports, err := a.st.reportRecords("", "")
	if err != nil {
		return nil, err
	}
	out = append(out, reports...)
	// 预算仅导出不可变修订，不导出服务设备身份表及本机扣减流水。
	budgets, err := a.st.budgetHistory("")
	if err != nil {
		return nil, err
	}
	for _, r := range budgets {
		out = append(out, makeRec("tutor_budget", r.ID, r))
	}
	rules, err := a.st.adviceHistory("")
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		out = append(out, makeRec("tutor_reminder", r.ID, r))
	}
	receipts, err := a.st.cardReceipts("")
	if err != nil {
		return nil, err
	}
	for _, b := range receipts {
		out = append(out, makeRec("card_receipt", b.ID, b))
	}
	batches, err := a.st.MaterialBatches("")
	if err != nil {
		return nil, err
	}
	for _, b := range batches {
		out = append(out, makeRec("material_batch", b.ID, b))
	}
	materials, err := a.st.MaterialRevisions("")
	if err != nil {
		return nil, err
	}
	for _, row := range materials {
		out = append(out, makeRec("material", row.ID, row))
	}
	relations, err := a.st.RelationRevisions("")
	if err != nil {
		return nil, err
	}
	for _, row := range relations {
		out = append(out, makeRec("relation", row.ID, row))
	}
	navigation, err := a.st.NavigationHistory("")
	if err != nil {
		return nil, err
	}
	for _, r := range navigation {
		out = append(out, makeRec("navigation", r.ID, r))
	}
	breaks, err := a.st.BreakHistory()
	if err != nil {
		return nil, err
	}
	for _, r := range breaks {
		out = append(out, makeRec("review_break", r.ID, r))
	}
	evidence, err := a.st.EvidenceHistory("")
	if err != nil {
		return nil, err
	}
	for _, e := range evidence {
		out = append(out, makeRec("evidence", e.ID, e))
	}
	out = append(out, makeRec("settings", "practice", ratingSettings(cfg)))
	policies, err := a.st.policyRecords("")
	if err != nil {
		return nil, err
	}
	out = append(out, policies...)
	goals, err := a.st.goalRecords()
	if err != nil {
		return nil, err
	}
	out = append(out, goals...)
	history, err := a.st.StudyHistory()
	if err != nil {
		return nil, err
	}
	for _, event := range history {
		out = append(out, makeRec(event.Kind(), event.ID, event))
	}
	for _, r := range out {
		if r.Hash == "" || len(r.Payload) == 0 {
			return nil, fmt.Errorf("无法编码学习实体 %s", r.EntityType)
		}
	}
	return out, nil
}

// exportOne 按类型和稳定键（string）读取单条原始记录。上下文和选项由外层处理，缺失返回空，未知类型和读取失败返回错误。
func (a *PracticeAdapter) exportOne(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	if domain.IsDrillEntity(entityType) {
		e, err := a.st.FindDrill(entityID)
		if err != nil || e == nil || e.Entity() != entityType {
			return nil, err
		}
		rec := makeRec(entityType, e.ID, e)
		return &rec, nil
	}
	switch entityType {
	case doubtKind:
		rows, err := a.st.doubtRows(entityID, "")
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(doubtKind, entityID, rows[0])
		return &rec, nil
	case "relearn":
		events, err := a.st.relearnRows(entityID, "", "")
		if err != nil || len(events) == 0 {
			return nil, err
		}
		rec := makeRec(entityType, entityID, events[0])
		return &rec, nil
	case "review_void":
		records, err := a.st.voidRecords(entityID, "", true)
		if err != nil || len(records) == 0 {
			return nil, err
		}
		return &records[0], nil
	case "report", "report_edit":
		recs, err := a.st.reportRecords(entityType, entityID)
		if err != nil || len(recs) == 0 {
			return nil, err
		}
		return &recs[0], nil
	case "tutor_budget":
		rules, err := a.st.budgetHistory(entityID)
		if err != nil || len(rules) == 0 {
			return nil, err
		}
		rec := makeRec(entityType, entityID, rules[0])
		return &rec, nil
	case "tutor_reminder":
		rules, err := a.st.adviceHistory(entityID)
		if err != nil || len(rules) == 0 {
			return nil, err
		}
		rec := makeRec(entityType, entityID, rules[0])
		return &rec, nil
	case researchEntity:
		rows, err := a.st.ResearchRows("", entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(researchEntity, entityID, rows[0])
		return &rec, nil
	case shareEntity:
		if entityID == "" {
			return nil, nil
		}
		rows, err := a.st.ShareReceipts(entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(shareEntity, entityID, rows[0])
		return &rec, nil
	case growthEntity:
		rows, err := a.st.growthMarkers(entityID)
		if err != nil || len(rows) == 0 || entityID == "" {
			return nil, err
		}
		return &rows[0], nil
	case libraryEntity:
		rows, err := a.st.LibraryRows(entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(libraryEntity, entityID, rows[0])
		return &rec, nil
	case subjectEntity:
		rows, err := a.st.SubjectRows(entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(subjectEntity, entityID, rows[0])
		return &rec, nil
	case languageEntity:
		rows, err := a.st.LanguageRows("", entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(languageEntity, entityID, rows[0])
		return &rec, nil
	case "lab_revision":
		rows, err := a.st.LabRows("", entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec("lab_revision", entityID, rows[0])
		return &rec, nil
	case "card_receipt":
		list, err := a.st.cardReceipts(entityID)
		if err != nil || entityID == "" || len(list) != 1 {
			return nil, err
		}
		rec := makeRec(entityType, entityID, list[0])
		return &rec, nil
	case "material_batch":
		batches, err := a.st.MaterialBatches(entityID)
		if err != nil || len(batches) != 1 || entityID == "" {
			return nil, err
		}
		rec := makeRec(entityType, entityID, batches[0])
		return &rec, nil
	case "material":
		rows, err := a.st.materialRows("WHERE id=?", entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec("material", entityID, rows[0])
		return &rec, nil
	case "relation":
		rows, err := a.st.RelationRevisions(entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(entityType, entityID, rows[0])
		return &rec, nil
	case "navigation":
		rows, err := a.st.NavigationHistory(entityID)
		if err != nil || len(rows) == 0 {
			return nil, err
		}
		rec := makeRec(entityType, entityID, rows[0])
		return &rec, nil
	case "review_break":
		return a.st.breakRecord(entityID)
	case "evidence":
		e, err := a.st.FindEvidence(entityID)
		if err != nil || e == nil {
			return nil, err
		}
		rec := makeRec("evidence", e.ID, e)
		return &rec, nil
	case "review_policy":
		records, err := a.st.policyRecords(entityID)
		if err != nil || len(records) == 0 {
			return nil, err
		}
		return &records[0], nil
	case "study_day", "plan_revision", "session", "resume":
		return a.st.studyRecord(entityType, entityID)
	case "goal", "revision":
		rec, err := a.st.goalRecord(entityID)
		if rec != nil && rec.EntityType != entityType {
			return nil, errors.New("目标同步键与修订不一致")
		}
		return rec, err
	case "attempt":
		v, err := a.st.GetPracticeAttempt(entityID)
		if errors.Is(err, ErrNotFound) || (v != nil && v.Deleted) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("attempt", v.ID, toAttemptPayload(*v))
		return &r, nil
	case "draft":
		d, err := a.st.GetPracticeDraft(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("draft", d.Slug, practiceDraftPayload{Code: d.Code})
		return &r, nil
	case "answer":
		ans, err := a.st.GetPracticeAnswer(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("answer", ans.Slug, practiceAnswerPayload{
			ApproachMD: ans.ApproachMD, Code: ans.Code, Verified: ans.Verified,
			VerifyNote: ans.VerifyNote, Model: ans.Model, CreatedAt: ans.CreatedAt,
		})
		return &r, nil
	case "flag":
		f, err := a.st.GetPracticeProblemFlags(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("flag", f.Slug, practiceFlagPayload{Suspended: f.Suspended, Mastered: f.Mastered, UnorderedCmp: f.UnorderedCmp})
		return &r, nil
	case "list":
		l, err := a.st.GetPracticeList(entityID)
		if errors.Is(err, ErrNotFound) || (l != nil && l.Kind != "custom") {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("list", l.ID, practiceListPayload{Name: l.Name, Slugs: l.Slugs})
		return &r, nil
	case "interview":
		iv, err := a.st.GetPracticeInterview(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("interview", iv.ID, toInterviewPayload(*iv))
		return &r, nil
	case "interview_msg":
		m, err := a.st.GetInterviewMessage(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("interview_msg", m.ID, practiceInterviewMsgPayload{
			InterviewID: m.InterviewID, Role: m.Role, Content: m.Content, CreatedAt: m.CreatedAt.UTC().Unix(),
		})
		return &r, nil
	case "deck":
		d, err := a.st.GetPracticeDeck(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("deck", d.ID, practiceDeckPayload{Name: d.Name, Suspended: d.Suspended, Sort: d.Sort})
		return &r, nil
	case "card":
		c, err := a.st.GetPracticeCard(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("card", c.ID, toCardPayload(*c))
		return &r, nil
	case "card_review":
		rv, err := a.st.GetPracticeCardReview(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("card_review", rv.ID, practiceCardReviewPayload{
			CardID: rv.CardID, Cloze: rv.Cloze, Grade: rv.firstGrade(), Changes: rv.Changes, ReviewedAt: rv.ReviewedAt.UTC().Unix(),
		})
		return &r, nil
	case "settings":
		if entityID != "practice" {
			return nil, errors.New("学习偏好标识不正确")
		}
		cfg, err := a.st.GetPracticeSettings()
		if err != nil {
			return nil, err
		}
		r := makeRec("settings", "practice", ratingSettings(cfg))
		return &r, nil
	default:
		return nil, fmt.Errorf("不支持的学习实体 %q", entityType)
	}
}

// ApplyRemote 接收 ctx、远端记录 rec、同步基线 base 和内核选项 opts，返回合入决策或错误。
// 先核对本机待登记修改，回放不写出站队列。拒绝未授权的面试变更，避免旧设备覆盖本机私人内容。
func (a *PracticeAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if err := ctx.Err(); err != nil {
		return syncer.ApplyResult{}, err
	}
	if rec.EntityID == "" || rec.EntityType == "settings" && rec.EntityID != "practice" {
		return syncer.ApplyResult{}, errors.New("学习实体标识不正确")
	}
	local, err := a.st.GetPracticeLocalSettings()
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	// 旧偏好在宿主设置里，单连接数据库不能在事务中另取连接。仅首次接收偏好时用它补齐旧基线。
	var legacy *PracticeSettings
	if rec.EntityType == "settings" {
		current, err := a.st.GetPracticeSettings()
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		legacy = &current
	}
	// 读取权限归属、比较版本及删除子项必须共享 SQLite 快照。提交冲突让上层重试整条消息，不留下半次级联。
	tx, err := a.st.wb.DB().BeginTx(ctx, nil)
	if err != nil {
		return syncer.ApplyResult{}, err
	}
	defer tx.Rollback()
	unit := &Store{wb: a.st.wb, tx: tx, legacyPreferences: legacy}
	// 恢复已提交但宿主还未完成账本核销时，旧日志可能覆盖刚恢复的数据。
	// 在同一事务核对保护标记，延后消息且不推进远端游标，完成恢复后由同步引擎重放。
	if checkpoint, _, err := restorePending(unit); err != nil {
		return syncer.ApplyResult{}, err
	} else if checkpoint != "" {
		return syncer.ApplyResult{Deferred: true}, errors.New("学习恢复尚未完成，请先核对本机副本")
	}
	var pending int
	if err := unit.db().QueryRow("SELECT count(*) FROM practice_pending WHERE kind=? AND entity_id=?", rec.EntityType, rec.EntityID).Scan(&pending); err != nil {
		return syncer.ApplyResult{}, err
	}
	if pending > 0 {
		return syncer.ApplyResult{Deferred: true}, errors.New("本机学习修改尚未登记，请重试同步")
	}
	if rec.EntityType == "tutor_memory" {
		_, a, err := unit.memoryAccess()
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		// 未授权不落盘，也不越过尚未接收的日志。其他实体仍可合入，重新授权后重放待处理消息。
		if !a.Enabled || !a.Exchange {
			return syncer.ApplyResult{Deferred: true}, nil
		}
	}
	// 疑问与评分无依赖。父卡未到先暂缓，已删除的操作号不能复活，即使允许面试同步也禁止把面试卡挂到普通疑问。
	if rec.EntityType == doubtKind && !rec.Deleted {
		if base != nil && base.Deleted {
			return syncer.ApplyResult{}, nil
		}
		d, err := decodeDoubt(rec)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		c, err := unit.GetPracticeCard(d.Card)
		if errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if c.SourceKind == "interview" {
			return syncer.ApplyResult{}, errCardPrivacy
		}
	}
	// 卡片尚未到达时无法判断隐私归属。暂缓该消息，让本轮其余父项继续处理，避免丢失乱序重练。
	if rec.EntityType == "relearn" && !rec.Deleted {
		// 步骤号永不复用。已删除的步骤不必再等已移除的父卡，避免历史重放长期卡住同步游标。
		if base != nil && base.Deleted {
			return syncer.ApplyResult{}, nil
		}
		e, err := decodeRelearn(rec)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if owner, err := unit.voidOwner(e.Review); err != nil || owner != "" {
			return syncer.ApplyResult{}, err
		}
		// 正式评分存在后再接收步骤，防止错误引用污染备份。步骤内部仍允许撤销先于目标到达。
		rating, err := unit.GetPracticeCardReview(e.Review)
		if errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{Deferred: true}, nil
		}
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if rating.CardID != e.Card || rating.Cloze != e.Cloze || rating.firstGrade() != "again" {
			return syncer.ApplyResult{}, errReuse
		}
		if _, err = unit.GetPracticeCard(e.Card); errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{Deferred: true}, nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	if !local.InterviewSync {
		denied, err := unit.restricted(rec.EntityType, rec.EntityID, rec.Payload, rec.Deleted)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		if denied {
			return syncer.ApplyResult{}, nil
		}
	}
	// 设备的协议声明独立于偏好最后写入时间，冲突时也需记住旧端。恢复副本不能代替在线声明。
	if err = unit.observeReviewPeer(rec, opts.LocalDeviceID); err != nil {
		return syncer.ApplyResult{}, err
	}
	result, err := NewPracticeAdapter(unit).apply(ctx, rec, base, opts)
	if err != nil {
		return result, err
	}
	// 新到的父事件也可能补全先到的作答。在同一事务验证现已可见的链，允许缺项等待，流程矛盾则回滚，避免污染后续所有训练查询。
	// 整机恢复由快照预检一次完成，不在逐条导入时重复检查。
	if domain.IsDrillEntity(rec.EntityType) && result.NotifyChange {
		if _, err = unit.DrillBoard(); err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return syncer.ApplyResult{}, err
	}
	// 远端采用了不同内容时旧基线不再适用。主事务提交后再清缓存，避免单库模式另取连接死锁。
	if rec.EntityType == "draft" && result.NotifyChange {
		if cache := a.st.cacheDB(); cache != nil {
			_, _ = cache.Exec("DELETE FROM practice_draft_ancestor WHERE slug=?", rec.EntityID)
		}
	}
	// 新预算提交后再撤销旧许可，避免同步回滚时取消仍然有效的请求。
	if rec.EntityType == "tutor_budget" && result.NotifyChange && a.invalidateBudget != nil {
		a.invalidateBudget()
	}
	// 远端删除、撤销或改写原记录后重新核对依据。此时写事务已结束，可安全取得新的只读快照。
	if a.recheckSources != nil && (result.Applied || result.NotifyChange) && (rec.EntityType == "report_edit" || rec.EntityType == "attempt" || rec.EntityType == "card" || rec.EntityType == "card_review" || rec.EntityType == "review_void" || rec.EntityType == "session" || domain.IsDrillEntity(rec.EntityType)) {
		a.recheckSources()
	}
	if rec.EntityType == "tutor_memory" && result.NotifyChange && a.invalidateMemory != nil {
		a.invalidateMemory()
	}
	return result, nil
}

// apply 接收上下文、远端记录、共同基线及设备选项，返回具体合入结果；存储、解码或协议错误原样上报。
func (a *PracticeAdapter) apply(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	if rec.EntityType == "list" {
		l, err := a.st.GetPracticeList(rec.EntityID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		if l != nil && l.Kind != "custom" {
			return syncer.ApplyResult{}, errors.New("不能覆盖内置题单")
		}
	}
	if domain.IsDrillEntity(rec.EntityType) {
		return a.st.applyDrill(rec)
	}
	switch rec.EntityType {
	case "tutor_memory":
		return a.st.applyMemory(rec, false)
	case doubtKind:
		return a.st.applyDoubt(rec)
	case "relearn":
		return a.st.applyRelearn(rec)
	case "review_void":
		// 主卡删除会同步级联清理。独立删除消息不能取消仍有效的撤销，否则迟到的补交可以重新计分。
		if rec.Deleted {
			card, err := a.st.voidOwner(rec.EntityID)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			if card != "" {
				return syncer.ApplyResult{}, nil
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC}, nil
		}
		return a.st.applyVoid(rec)
	case "report", "report_edit":
		return a.st.applyReport(rec)
	case "tutor_budget":
		return a.st.applyBudget(rec)
	case "tutor_reminder":
		return a.st.applyAdvice(rec)
	case "review_break":
		return a.st.applyBreak(rec)
	case "navigation":
		return a.st.applyNavigation(rec)
	case researchEntity:
		return a.st.applyResearch(rec)
	case "lab_revision":
		return a.st.applyLab(rec)
	case languageEntity:
		return a.st.applyLanguage(rec)
	case libraryEntity:
		return a.st.applyLibrary(rec)
	case growthEntity:
		return a.st.applyGrowthMarker(rec)
	case shareEntity:
		return a.st.applyShare(rec)
	case subjectEntity:
		return a.st.applySubject(rec)
	case "card_receipt":
		return a.st.applyCardReceipt(rec)
	case "material_batch":
		return a.st.applyMaterialBatch(rec)
	case "material":
		return a.st.applyMaterial(rec)
	case "relation":
		return a.st.applyRelation(rec)
	case "evidence":
		return a.st.applyEvidence(rec)
	case "review_policy":
		return a.st.applyPolicy(rec)
	case "study_day", "plan_revision", "session", "resume":
		return a.st.applyStudy(rec)
	case "goal", "revision":
		return a.applyGoal(rec, base, opts)
	case "attempt":
		// 同号训练事实只允许创建一次。已经收到撤销时，迟到的旧记录不能复活它。快照恢复时没有同步基线。
		if !rec.Deleted && base != nil && base.Deleted && (base.LocalDirty || syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0) {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if rec.Deleted {
			localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if err := a.st.SyncDeletePracticeAttempt(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceAttemptPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		// 代码与运行结果是同一份不可变事实。合并独立的点评和归因历史，禁止旧端的空字段擦除新证据。
		cur, err := a.st.GetPracticeAttempt(rec.EntityID)
		if err != nil && !errors.Is(err, ErrNotFound) {
			return syncer.ApplyResult{}, err
		}
		if cur != nil {
			local := toAttemptPayload(*cur)
			if h, _ := syncer.CanonicalHash(local); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			left, right := local, p
			left.AIReview, right.AIReview = "", ""
			left.Assessment, right.Assessment = nil, nil
			if left != right {
				return syncer.ApplyResult{}, errors.New("同一作答的原始内容不一致")
			}
			p.Assessment, err = domain.MergeAssessment(local.Assessment, p.Assessment)
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			if p.AIReview == "" || local.AIReview != "" && syncer.CompareHLC(syncer.EffectiveLocalHLC(base, opts.LocalDeviceID), rec.HLC) > 0 {
				p.AIReview = local.AIReview
			}
		}
		merged, err := syncer.CanonicalHash(p)
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		// 合并值与远端不一致时只通知引擎补推一次，合入路径不得手动登记本地写入。
		err = a.st.SyncUpsertPracticeAttempt(PracticeAttempt{
			ID: rec.EntityID, Slug: p.Slug, Mode: p.Mode, Assessment: p.Assessment,
			StartedAt: time.Unix(p.StartedAt, 0).UTC(), FinishedAt: time.Unix(p.FinishedAt, 0).UTC(),
			Grade: p.Grade, HintsUsed: p.HintsUsed, UsedAnswer: p.UsedAnswer, Passed: p.Passed,
			Code: p.Code, DurationS: p.DurationS, Notes: p.Notes, AIReview: p.AIReview,
		})
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NeedsPush: merged != rec.Hash, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "draft":
		var p practiceDraftPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return a.applyDraft(rec, base, opts, p)

	case "answer":
		var p practiceAnswerPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			// Verified answer strictly beats unverified answer with conflict audit trail.
			if cur, err := a.st.GetPracticeAnswer(rec.EntityID); err == nil && cur != nil {
				if cur.Verified && !p.Verified {
					curP := practiceAnswerPayload{
						ApproachMD: cur.ApproachMD, Code: cur.Code, Verified: cur.Verified,
						VerifyNote: cur.VerifyNote, Model: cur.Model, CreatedAt: cur.CreatedAt,
					}
					localRaw, _ := json.Marshal(curP)
					conf := syncer.NewConflictRecord(syncer.ConflictBuildParams{
						Module: SyncModPractice, EntityType: "answer", EntityID: rec.EntityID,
						Kind: "edit_conflict", Winner: "local", Label: "参考题解 " + rec.EntityID,
						LocalPayload: localRaw, RemotePayload: rec.Payload,
						LocalHLC: syncer.EffectiveLocalHLC(base, opts.LocalDeviceID), RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
					})
					return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf}, nil
				}
				if !cur.Verified && p.Verified {
					if err := a.st.SyncUpsertPracticeAnswer(PracticeAnswer{
						Slug: rec.EntityID, ApproachMD: p.ApproachMD, Code: p.Code,
						Verified: p.Verified, VerifyNote: p.VerifyNote, Model: p.Model, CreatedAt: p.CreatedAt,
					}); err != nil {
						return syncer.ApplyResult{}, err
					}
					return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
				}
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "answer", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeAnswer(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := practiceAnswerPayload{
					ApproachMD: cur.ApproachMD, Code: cur.Code, Verified: cur.Verified,
					VerifyNote: cur.VerifyNote, Model: cur.Model, CreatedAt: cur.CreatedAt,
				}
				raw, h := marshalAndHash(lp)
				return true, h, raw, "参考题解 " + rec.EntityID, nil
			},
			RemoteLabel: func() string { return "参考题解 " + rec.EntityID },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPracticeAnswer(PracticeAnswer{
					Slug: rec.EntityID, ApproachMD: p.ApproachMD, Code: p.Code,
					Verified: p.Verified, VerifyNote: p.VerifyNote, Model: p.Model, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeletePracticeAnswer(rec.EntityID) },
		})

	case "flag":
		var p practiceFlagPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "flag", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeProblemFlags(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := practiceFlagPayload{Suspended: cur.Suspended, Mastered: cur.Mastered, UnorderedCmp: cur.UnorderedCmp}
				raw, h := marshalAndHash(lp)
				return true, h, raw, "题目标记 " + rec.EntityID, nil
			},
			RemoteLabel: func() string { return "题目标记 " + rec.EntityID },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPracticeProblemFlags(PracticeProblemFlags{
					Slug: rec.EntityID, Suspended: p.Suspended, Mastered: p.Mastered, UnorderedCmp: p.UnorderedCmp,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeletePracticeProblemFlags(rec.EntityID) },
		})

	case "list":
		var p practiceListPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "list", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeList(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				slugs := cur.Slugs
				if slugs == nil {
					slugs = []string{}
				}
				lp := practiceListPayload{Name: cur.Name, Slugs: slugs}
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPracticeList(PracticeList{ID: rec.EntityID, Name: p.Name, Kind: "custom", Slugs: p.Slugs})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeletePracticeList(rec.EntityID) },
		})

	case "interview":
		var p practiceInterviewPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "interview", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeInterview(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toInterviewPayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Topic, nil
			},
			RemoteLabel: func() string { return p.Topic },
			ApplyRemote: func() (bool, error) {
				var fin *time.Time
				if p.FinishedAt > 0 {
					t := time.Unix(p.FinishedAt, 0).UTC()
					fin = &t
				}
				err := a.st.SyncUpsertPracticeInterview(PracticeInterview{
					ID: rec.EntityID, Kind: p.Kind, Topic: p.Topic, Status: p.Status, Stage: p.Stage,
					StartedAt: time.Unix(p.StartedAt, 0).UTC(), FinishedAt: fin,
					Report: p.Report, ScoresJSON: p.ScoresJSON, WeakTags: p.WeakTags,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeletePracticeInterview(rec.EntityID) },
		})

	case "interview_msg":
		if rec.Deleted {
			localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if err := a.st.SyncDeleteInterviewMessage(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceInterviewMsgPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetInterviewMessage(rec.EntityID); err == nil && cur != nil {
			curP := practiceInterviewMsgPayload{InterviewID: cur.InterviewID, Role: cur.Role, Content: cur.Content, CreatedAt: cur.CreatedAt.UTC().Unix()}
			if h, _ := syncer.CanonicalHash(curP); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertInterviewMessage(InterviewMessage{
			ID: rec.EntityID, InterviewID: p.InterviewID, Role: p.Role, Content: p.Content, CreatedAt: time.Unix(p.CreatedAt, 0).UTC(),
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "deck":
		if rec.Deleted && rec.EntityID == DefaultPracticeDeckID {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p practiceDeckPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "deck", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeDeck(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := practiceDeckPayload{Name: cur.Name, Suspended: cur.Suspended, Sort: cur.Sort}
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Name, nil
			},
			RemoteLabel: func() string { return p.Name },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPracticeDeck(PracticeDeck{
					ID: rec.EntityID, Name: p.Name, Suspended: p.Suspended, Sort: p.Sort,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeletePracticeDeck(rec.EntityID) },
		})

	case "card":
		var remote practiceCardPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &remote); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		local, err := a.st.GetPracticeCard(rec.EntityID)
		if errors.Is(err, ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		var localRaw json.RawMessage
		var localHash, localLabel string
		if local != nil {
			// 逐字段合并沿用本机来源。若分类不同，先拒绝整条消息，避免把对端面试正文合入普通卡片。
			// 删除消息没有正文，仍由外层按本机归属及有效许可判断。
			if !rec.Deleted && (local.SourceKind == "interview") != (remote.SourceKind == "interview") {
				return syncer.ApplyResult{}, errCardPrivacy
			}
			lp := toCardPayload(*local)
			localRaw, localHash = marshalAndHash(lp)
			localLabel = local.Front
			if len([]rune(localLabel)) > 24 {
				localLabel = string([]rune(localLabel)[:24]) + "…"
			}
		}
		dec := syncer.DecideEntity(syncer.DecideInput{
			Rec:           rec,
			Base:          base,
			LocalExists:   local != nil,
			LocalHash:     localHash,
			LocalDeviceID: opts.LocalDeviceID,
			SupportsMerge: true,
		})
		label := localLabel
		if label == "" {
			label = remote.Front
			if len([]rune(label)) > 24 {
				label = string([]rune(label)[:24]) + "…"
			}
		}
		switch dec.Kind {
		case syncer.DecisionSkip:
			return syncer.ApplyResult{Applied: false}, nil
		case syncer.DecisionConverge:
			h := rec.Hash
			if rec.Deleted {
				h = "deleted"
			}
			return syncer.ApplyResult{Applied: true, NewHash: h, NewHLC: dec.BestHLC}, nil
		case syncer.DecisionDeleteLocal:
			if err := a.st.SyncDeletePracticeCard(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		case syncer.DecisionKeepLocal:
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModPractice, EntityType: "card", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "local", Label: label,
					LocalPayload: localRaw, RemotePayload: nil,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			baseHash := rec.Hash
			if rec.Deleted {
				baseHash = "deleted"
			}
			return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: baseHash, NewHLC: rec.HLC, Conflict: conf}, nil
		case syncer.DecisionApplyRemote:
			err = a.st.SyncUpsertPracticeCard(PracticeCard{
				ID: rec.EntityID, DeckID: remote.DeckID, Kind: remote.Kind, Front: remote.Front, Back: remote.Back,
				Tags: remote.Tags, SourceKind: remote.SourceKind, SourceID: remote.SourceID, SourceURL: remote.SourceURL,
				Status: remote.Status, FieldTS: remote.FieldTS, CreatedAt: remote.CreatedAt,
			})
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if dec.Conflict {
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModPractice, EntityType: "card", EntityID: rec.EntityID,
					Kind: dec.ConflictKind, Winner: "remote", Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, Conflict: conf, NotifyChange: true}, nil
		case syncer.DecisionMerge:
			// Deterministic per-field LWW merge (works for BOTH localUnpushed AND bothPushedConcurrent!).
			remoteHLCNewer := dec.LocalHLC == "" || syncer.CompareHLC(rec.HLC, dec.LocalHLC) >= 0
			merged, collided := mergeCardFields(*local, remote, remoteHLCNewer)
			if err := a.st.SyncUpsertPracticeCard(merged); err != nil {
				return syncer.ApplyResult{}, err
			}
			var conf *wbstore.SyncConflict
			if collided {
				winner := "local"
				if remoteHLCNewer {
					winner = "remote"
				}
				conf = syncer.NewConflictRecord(syncer.ConflictBuildParams{
					Module: SyncModPractice, EntityType: "card", EntityID: rec.EntityID,
					Kind: "field_conflict", Winner: winner, Label: label,
					LocalPayload: localRaw, RemotePayload: rec.Payload,
					LocalHLC: dec.LocalHLC, RemoteHLC: rec.HLC, RemoteDeviceName: rec.DeviceName,
				})
			}
			mergedHash, _ := syncer.CanonicalHash(toCardPayload(merged))
			needsPush := mergedHash != rec.Hash
			newHash := mergedHash
			if needsPush {
				newHash = rec.Hash
			}
			return syncer.ApplyResult{
				Applied:      true,
				NeedsPush:    needsPush,
				NewHash:      newHash,
				NewHLC:       dec.BestHLC,
				Conflict:     conf,
				NotifyChange: true,
			}, nil
		}
		return syncer.ApplyResult{Applied: false}, nil

	case "card_review":
		// 同号训练事实只允许创建一次。已经收到撤销时，迟到的旧记录不能复活它。快照恢复时没有同步基线。
		if !rec.Deleted && base != nil && base.Deleted && (base.LocalDirty || syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0) {
			return syncer.ApplyResult{Applied: false}, nil
		}
		if rec.Deleted {
			localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			cur, err := a.st.GetPracticeCardReview(rec.EntityID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return syncer.ApplyResult{}, err
			}
			if cur != nil {
				if err = a.st.putVoid(rec.EntityID, cur.CardID, false); err != nil {
					return syncer.ApplyResult{}, err
				}
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		// 撤销引用操作号，无论哪个设备的时钟更快，旧评分都不能覆盖撤销。
		if owner, err := a.st.voidOwner(rec.EntityID); err != nil {
			return syncer.ApplyResult{}, err
		} else if owner != "" {
			return syncer.ApplyResult{}, nil
		}
		var p practiceCardReviewPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		return a.applyRating(rec, p)

	case "settings":
		var cfg PracticeSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeSettings()
				if err != nil {
					return false, "", nil, "学习模块设置", err
				}
				raw, h := marshalAndHash(ratingSettings(cur))
				return true, h, raw, "学习模块设置", nil
			},
			RemoteLabel: func() string { return "学习模块设置" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSavePracticeSettings(cfg)
				return err == nil, err
			},
		})
	}
	return syncer.ApplyResult{}, fmt.Errorf("不支持的学习实体 %q，请升级后重试", rec.EntityType)
}

// mergeCardFields 接收本地卡片、远端载荷与时钟先后标记，返回合并值和碰撞标记。仅处理内存字段，无外部错误。
func mergeCardFields(local PracticeCard, remote practiceCardPayload, remoteHLCNewer bool) (PracticeCard, bool) {
	out := local
	// 同内容跨端导入共用卡号。首次出现的时间取两端较早值，与持久化规则保持一致。
	if local.SourceKind == "card_pack" && remote.SourceKind == "card_pack" && remote.CreatedAt > 0 {
		out.CreatedAt = min(local.CreatedAt, remote.CreatedAt)
	}
	mergedTS := map[string]int64{}
	for k, v := range local.FieldTS {
		mergedTS[k] = v
	}
	collided := false
	pick := func(field string, differs bool) bool {
		rt := remote.FieldTS[field]
		lt := local.FieldTS[field]
		if differs && rt > 0 && lt > 0 {
			collided = true
		}
		if rt > lt || (rt == lt && differs && remoteHLCNewer) {
			if rt > mergedTS[field] {
				mergedTS[field] = rt
			}
			return true
		}
		return false
	}
	if pick("deck_id", local.DeckID != remote.DeckID) {
		out.DeckID = remote.DeckID
	}
	if pick("kind", local.Kind != remote.Kind) {
		out.Kind = remote.Kind
	}
	if pick("front", local.Front != remote.Front) {
		out.Front = remote.Front
	}
	if pick("back", local.Back != remote.Back) {
		out.Back = remote.Back
	}
	if pick("status", local.Status != remote.Status) {
		out.Status = remote.Status
	}
	ltH, _ := syncer.CanonicalHash(local.Tags)
	rtH, _ := syncer.CanonicalHash(remote.Tags)
	if pick("tags", ltH != rtH) {
		out.Tags = remote.Tags
	}
	out.FieldTS = mergedTS
	return out, collided
}

// ApplyConflictPayload 接收上下文、类型与标识、选中载荷、删除标记和内核选项。返回写入或登记错误。
// 处理冲突是新的本地操作，需要与普通编辑使用相同事务和稳定键。
func (a *PracticeAdapter) ApplyConflictPayload(ctx context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, opts syncer.ApplyOpts) error {
	err := a.st.write(func(unit *Store) error {
		a := NewPracticeAdapter(unit)
		switch entityType {
		case "draft":
			if deleted {
				if err := a.st.SyncDeletePracticeDraft(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("draft", entityID, true)
				return nil
			}
			var p practiceDraftPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if err := a.st.SyncUpsertPracticeDraft(PracticeDraft{Slug: entityID, Code: p.Code}); err != nil {
				return err
			}
			a.st.recordSyncChange("draft", entityID, false)
			return nil
		case "answer":
			if deleted {
				if err := a.st.SyncDeletePracticeAnswer(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("answer", entityID, true)
				return nil
			}
			var p practiceAnswerPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if err := a.st.SyncUpsertPracticeAnswer(PracticeAnswer{
				Slug: entityID, ApproachMD: p.ApproachMD, Code: p.Code, Verified: p.Verified,
				VerifyNote: p.VerifyNote, Model: p.Model, CreatedAt: p.CreatedAt,
			}); err != nil {
				return err
			}
			a.st.recordSyncChange("answer", entityID, false)
			return nil
		case "flag":
			if deleted {
				if err := a.st.SyncDeletePracticeProblemFlags(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("flag", entityID, true)
				return nil
			}
			var p practiceFlagPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if err := a.st.SyncUpsertPracticeProblemFlags(PracticeProblemFlags{
				Slug: entityID, Suspended: p.Suspended, Mastered: p.Mastered, UnorderedCmp: p.UnorderedCmp,
			}); err != nil {
				return err
			}
			a.st.recordSyncChange("flag", entityID, false)
			return nil
		case "list":
			if deleted {
				if err := a.st.SyncDeletePracticeList(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("list", entityID, true)
				return nil
			}
			var p practiceListPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if err := a.st.SyncUpsertPracticeList(PracticeList{ID: entityID, Name: p.Name, Kind: "custom", Slugs: p.Slugs}); err != nil {
				return err
			}
			a.st.recordSyncChange("list", entityID, false)
			return nil
		case "interview":
			if deleted {
				if err := a.st.SyncDeletePracticeInterview(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("interview", entityID, true)
				return nil
			}
			var p practiceInterviewPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			var fin *time.Time
			if p.FinishedAt > 0 {
				t := time.Unix(p.FinishedAt, 0).UTC()
				fin = &t
			}
			if err := a.st.SyncUpsertPracticeInterview(PracticeInterview{
				ID: entityID, Kind: p.Kind, Topic: p.Topic, Status: p.Status, Stage: p.Stage,
				StartedAt: time.Unix(p.StartedAt, 0).UTC(), FinishedAt: fin,
				Report: p.Report, ScoresJSON: p.ScoresJSON, WeakTags: p.WeakTags,
			}); err != nil {
				return err
			}
			a.st.recordSyncChange("interview", entityID, false)
			return nil
		case "deck":
			if deleted && entityID != DefaultPracticeDeckID {
				if err := a.st.SyncDeletePracticeDeck(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("deck", entityID, true)
				return nil
			}
			var p practiceDeckPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if err := a.st.SyncUpsertPracticeDeck(PracticeDeck{ID: entityID, Name: p.Name, Suspended: p.Suspended, Sort: p.Sort}); err != nil {
				return err
			}
			a.st.recordSyncChange("deck", entityID, false)
			return nil
		case "card":
			if deleted {
				if err := a.st.SyncDeletePracticeCard(entityID); err != nil {
					return err
				}
				a.st.recordSyncChange("card", entityID, true)
				return nil
			}
			var p practiceCardPayload
			if err := json.Unmarshal(payload, &p); err != nil {
				return err
			}
			if err := a.st.SyncUpsertPracticeCard(PracticeCard{
				ID: entityID, DeckID: p.DeckID, Kind: p.Kind, Front: p.Front, Back: p.Back,
				Tags: p.Tags, SourceKind: p.SourceKind, SourceID: p.SourceID, SourceURL: p.SourceURL,
				Status: p.Status, FieldTS: p.FieldTS, CreatedAt: p.CreatedAt,
			}); err != nil {
				return err
			}
			a.st.recordSyncChange("card", entityID, false)
			return nil
		case "settings":
			var cfg PracticeSettings
			if err := json.Unmarshal(payload, &cfg); err != nil {
				return err
			}
			if err := a.st.SyncSavePracticeSettings(cfg); err != nil {
				return err
			}
			a.st.recordSyncChange("settings", "practice", false)
			return nil
		}
		return fmt.Errorf("不支持的学习冲突类型 %q", entityType)
	})
	// 人工裁决产生新分支，后续保存重新采集可信基线。缓存清理失败不会影响已登记的裁决。
	if err == nil && entityType == "draft" {
		if cache := a.st.cacheDB(); cache != nil {
			_, _ = cache.Exec("DELETE FROM practice_draft_ancestor WHERE slug=?", entityID)
		}
	}
	return err
}

// marshalAndHash 接收规范化同步值，返回 JSON 和内容摘要。调用方仅传递基础类型组成的协议结构。
func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}
