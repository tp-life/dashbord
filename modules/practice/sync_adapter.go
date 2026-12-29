package practice

import (
	"context"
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
	st *Store
}

// NewPracticeAdapter 接收已迁移的学习仓储 st，返回适配器，无数据库读写或异常。
func NewPracticeAdapter(st *Store) *PracticeAdapter {
	return &PracticeAdapter{st: st}
}

// Module 无参数，返回原有同步模块标识，不产生错误。
func (a *PracticeAdapter) Module() string { return SyncModPractice }

type practiceAttemptPayload struct {
	Slug       string `json:"slug"`
	Mode       string `json:"mode"`
	StartedAt  int64  `json:"started_at"`
	FinishedAt int64  `json:"finished_at"`
	Grade      string `json:"grade"`
	HintsUsed  int    `json:"hints_used"`
	UsedAnswer bool   `json:"used_answer"`
	Passed     bool   `json:"passed"`
	Code       string `json:"code"`
	DurationS  int    `json:"duration_s"`
	Notes      string `json:"notes"`
	AIReview   string `json:"ai_review"`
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
	CardID     string `json:"card_id"`
	Cloze      int    `json:"cloze"`
	Grade      string `json:"grade"`
	ReviewedAt int64  `json:"reviewed_at"`
}

// toAttemptPayload 接收作答 v（PracticeAttempt），返回不含本地删除状态的同步值。统一为秒级时间，无错误。
func toAttemptPayload(v PracticeAttempt) practiceAttemptPayload {
	return practiceAttemptPayload{
		Slug: v.Slug, Mode: v.Mode, StartedAt: v.StartedAt.UTC().Unix(), FinishedAt: v.FinishedAt.UTC().Unix(),
		Grade: v.Grade, HintsUsed: v.HintsUsed, UsedAnswer: v.UsedAnswer, Passed: v.Passed,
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
		cards, err := a.st.ListPracticeCards("", "")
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
				CardID: r.CardID, Cloze: r.Cloze, Grade: r.Grade, ReviewedAt: r.ReviewedAt.UTC().Unix(),
			}))
		}
	}
	out = append(out, makeRec("settings", "practice", cfg))
	goals, err := a.st.goalRecords()
	if err != nil {
		return nil, err
	}
	out = append(out, goals...)
	for _, r := range out {
		if r.Hash == "" || len(r.Payload) == 0 {
			return nil, fmt.Errorf("无法编码学习实体 %s", r.EntityType)
		}
	}
	return out, nil
}

// exportOne 按类型和稳定键（string）读取单条原始记录。上下文和选项由外层处理，缺失返回空，未知类型和读取失败返回错误。
func (a *PracticeAdapter) exportOne(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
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
			CardID: rv.CardID, Cloze: rv.Cloze, Grade: rv.Grade, ReviewedAt: rv.ReviewedAt.UTC().Unix(),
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
		r := makeRec("settings", "practice", cfg)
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
	var pending int
	if err := unit.db().QueryRow("SELECT count(*) FROM practice_pending WHERE kind=? AND entity_id=?", rec.EntityType, rec.EntityID).Scan(&pending); err != nil {
		return syncer.ApplyResult{}, err
	}
	if pending > 0 {
		return syncer.ApplyResult{Deferred: true}, errors.New("本机学习修改尚未登记，请重试同步")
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
	result, err := NewPracticeAdapter(unit).apply(ctx, rec, base, opts)
	if err != nil {
		return result, err
	}
	if err = tx.Commit(); err != nil {
		return syncer.ApplyResult{}, err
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
	switch rec.EntityType {
	case "goal", "revision":
		return a.applyGoal(rec, base, opts)
	case "attempt":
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
		if cur, err := a.st.GetPracticeAttempt(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(toAttemptPayload(*cur)); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			// The AI review is the only field written after creation: a version from before the
			// review must not wipe it, so keep ours and push it out.
			if p.AIReview == "" && cur.AIReview != "" {
				return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		err := a.st.SyncUpsertPracticeAttempt(PracticeAttempt{
			ID: rec.EntityID, Slug: p.Slug, Mode: p.Mode,
			StartedAt: time.Unix(p.StartedAt, 0).UTC(), FinishedAt: time.Unix(p.FinishedAt, 0).UTC(),
			Grade: p.Grade, HintsUsed: p.HintsUsed, UsedAnswer: p.UsedAnswer, Passed: p.Passed,
			Code: p.Code, DurationS: p.DurationS, Notes: p.Notes, AIReview: p.AIReview,
		})
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "draft":
		var p practiceDraftPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModPractice, EntityType: "draft", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetPracticeDraft(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := practiceDraftPayload{Code: cur.Code}
				raw, h := marshalAndHash(lp)
				return true, h, raw, "代码草稿 " + rec.EntityID, nil
			},
			RemoteLabel: func() string { return "代码草稿 " + rec.EntityID },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertPracticeDraft(PracticeDraft{Slug: rec.EntityID, Code: p.Code})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeletePracticeDraft(rec.EntityID) },
		})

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
		if rec.Deleted {
			localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if err := a.st.SyncDeletePracticeCardReview(rec.EntityID); err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceCardReviewPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeCardReview(rec.EntityID); err == nil && cur != nil {
			curP := practiceCardReviewPayload{CardID: cur.CardID, Cloze: cur.Cloze, Grade: cur.Grade, ReviewedAt: cur.ReviewedAt.UTC().Unix()}
			if h, _ := syncer.CanonicalHash(curP); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertPracticeCardReview(PracticeCardReview{
			ID: rec.EntityID, CardID: p.CardID, Cloze: p.Cloze, Grade: p.Grade, ReviewedAt: time.Unix(p.ReviewedAt, 0).UTC(),
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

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
				raw, h := marshalAndHash(cur)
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
	return a.st.write(func(unit *Store) error {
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
}

// marshalAndHash 接收规范化同步值，返回 JSON 和内容摘要。调用方仅传递基础类型组成的协议结构。
func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}
