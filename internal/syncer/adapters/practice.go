package adapters

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
)

// PracticeAdapter syncs all portable learning data:
//   - attempt (practice_attempts, append-only)
//   - draft (practice_drafts, keyed by slug)
//   - answer (practice_answers, keyed by slug; verified wins)
//   - flag (practice_problem_flags, keyed by slug)
//   - list (practice_lists where kind="custom")
//   - interview (practice_interviews)
//   - interview_msg (practice_interview_messages, child of interview)
//   - deck (practice_decks)
//   - card (practice_cards, field-level LWW merge)
//   - card_review (practice_card_reviews, append-only)
//   - settings (app_settings["practice"])
//
// Strictly excluded: practice_problems (catalog cache), cache.db tables (content/solutions/runs),
// and app_settings["practice_local"] (machine-local Go binary path).
type PracticeAdapter struct {
	st *store.Store
}

func NewPracticeAdapter(st *store.Store) *PracticeAdapter {
	return &PracticeAdapter{st: st}
}

func (a *PracticeAdapter) Module() string { return store.SyncModPractice }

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

func toAttemptPayload(v store.PracticeAttempt) practiceAttemptPayload {
	return practiceAttemptPayload{
		Slug: v.Slug, Mode: v.Mode, StartedAt: v.StartedAt.UTC().Unix(), FinishedAt: v.FinishedAt.UTC().Unix(),
		Grade: v.Grade, HintsUsed: v.HintsUsed, UsedAnswer: v.UsedAnswer, Passed: v.Passed,
		Code: v.Code, DurationS: v.DurationS, Notes: v.Notes, AIReview: v.AIReview,
	}
}

func toInterviewPayload(iv store.PracticeInterview) practiceInterviewPayload {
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

func toCardPayload(c store.PracticeCard) practiceCardPayload {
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

func makeRec(entityType, entityID string, payload any) syncer.ChangeRecord {
	raw, _ := json.Marshal(payload)
	h, _ := syncer.CanonicalHash(payload)
	return syncer.ChangeRecord{EntityType: entityType, EntityID: entityID, Hash: h, Payload: raw}
}

func (a *PracticeAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord

	if atts, err := a.st.ListPracticeAttempts(""); err == nil {
		for _, v := range atts {
			out = append(out, makeRec("attempt", v.ID, toAttemptPayload(v)))
		}
	}
	if drafts, err := a.st.ListPracticeDrafts(); err == nil {
		for _, d := range drafts {
			out = append(out, makeRec("draft", d.Slug, practiceDraftPayload{Code: d.Code}))
		}
	}
	if answers, err := a.st.ListPracticeAnswers(); err == nil {
		for _, ans := range answers {
			out = append(out, makeRec("answer", ans.Slug, practiceAnswerPayload{
				ApproachMD: ans.ApproachMD, Code: ans.Code, Verified: ans.Verified,
				VerifyNote: ans.VerifyNote, Model: ans.Model, CreatedAt: ans.CreatedAt,
			}))
		}
	}
	if flags, err := a.st.ListPracticeProblemFlags(); err == nil {
		for _, f := range flags {
			out = append(out, makeRec("flag", f.Slug, practiceFlagPayload{
				Suspended: f.Suspended, Mastered: f.Mastered, UnorderedCmp: f.UnorderedCmp,
			}))
		}
	}
	if lists, err := a.st.ListPracticeLists(true); err == nil {
		for _, l := range lists {
			slugs := l.Slugs
			if slugs == nil {
				slugs = []string{}
			}
			out = append(out, makeRec("list", l.ID, practiceListPayload{Name: l.Name, Slugs: slugs}))
		}
	}
	if ivs, err := a.st.ListPracticeInterviews(); err == nil {
		for _, iv := range ivs {
			out = append(out, makeRec("interview", iv.ID, toInterviewPayload(iv)))
		}
	}
	if msgs, err := a.st.ListInterviewMessages(""); err == nil {
		for _, m := range msgs {
			out = append(out, makeRec("interview_msg", m.ID, practiceInterviewMsgPayload{
				InterviewID: m.InterviewID, Role: m.Role, Content: m.Content, CreatedAt: m.CreatedAt.UTC().Unix(),
			}))
		}
	}
	if decks, err := a.st.ListPracticeDecks(); err == nil {
		for _, d := range decks {
			out = append(out, makeRec("deck", d.ID, practiceDeckPayload{Name: d.Name, Suspended: d.Suspended, Sort: d.Sort}))
		}
	}
	if cards, err := a.st.ListPracticeCards("", ""); err == nil {
		for _, c := range cards {
			out = append(out, makeRec("card", c.ID, toCardPayload(c)))
		}
	}
	if revs, err := a.st.ListPracticeCardReviews(""); err == nil {
		for _, r := range revs {
			out = append(out, makeRec("card_review", r.ID, practiceCardReviewPayload{
				CardID: r.CardID, Cloze: r.Cloze, Grade: r.Grade, ReviewedAt: r.ReviewedAt.UTC().Unix(),
			}))
		}
	}
	if cfg, err := a.st.GetPracticeSettings(); err == nil {
		out = append(out, makeRec("settings", "practice", cfg))
	}
	return out, nil
}

func (a *PracticeAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "attempt":
		v, err := a.st.GetPracticeAttempt(entityID)
		if errors.Is(err, store.ErrNotFound) || (v != nil && v.Deleted) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("attempt", v.ID, toAttemptPayload(*v))
		return &r, nil
	case "draft":
		d, err := a.st.GetPracticeDraft(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("draft", d.Slug, practiceDraftPayload{Code: d.Code})
		return &r, nil
	case "answer":
		ans, err := a.st.GetPracticeAnswer(entityID)
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("flag", f.Slug, practiceFlagPayload{Suspended: f.Suspended, Mastered: f.Mastered, UnorderedCmp: f.UnorderedCmp})
		return &r, nil
	case "list":
		l, err := a.st.GetPracticeList(entityID)
		if errors.Is(err, store.ErrNotFound) || (l != nil && l.Kind != "custom") {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("list", l.ID, practiceListPayload{Name: l.Name, Slugs: l.Slugs})
		return &r, nil
	case "interview":
		iv, err := a.st.GetPracticeInterview(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("interview", iv.ID, toInterviewPayload(*iv))
		return &r, nil
	case "interview_msg":
		m, err := a.st.GetInterviewMessage(entityID)
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("deck", d.ID, practiceDeckPayload{Name: d.Name, Suspended: d.Suspended, Sort: d.Sort})
		return &r, nil
	case "card":
		c, err := a.st.GetPracticeCard(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		r := makeRec("card", c.ID, toCardPayload(*c))
		return &r, nil
	case "card_review":
		rv, err := a.st.GetPracticeCardReview(entityID)
		if errors.Is(err, store.ErrNotFound) {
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
		cfg, err := a.st.GetPracticeSettings()
		if err != nil {
			return nil, err
		}
		r := makeRec("settings", "practice", cfg)
		return &r, nil
	default:
		return nil, nil
	}
}

func (a *PracticeAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, _ syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "attempt":
		if rec.Deleted {
			_ = a.st.SyncDeletePracticeAttempt(rec.EntityID)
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
		}
		err := a.st.SyncUpsertPracticeAttempt(store.PracticeAttempt{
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
		if rec.Deleted {
			if base != nil && base.LocalDirty {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeletePracticeDraft(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		// Never blindly overwrite locally edited unpushed draft (docs/plans/practice.md §15.5).
		if base != nil && base.LocalDirty {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var p practiceDraftPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeDraft(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(practiceDraftPayload{Code: cur.Code}); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertPracticeDraft(store.PracticeDraft{Slug: rec.EntityID, Code: p.Code}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "answer":
		if rec.Deleted {
			if base != nil && base.LocalDirty {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeletePracticeAnswer(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceAnswerPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeAnswer(rec.EntityID); err == nil && cur != nil {
			curP := practiceAnswerPayload{
				ApproachMD: cur.ApproachMD, Code: cur.Code, Verified: cur.Verified,
				VerifyNote: cur.VerifyNote, Model: cur.Model, CreatedAt: cur.CreatedAt,
			}
			if h, _ := syncer.CanonicalHash(curP); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			// Verified answer strictly beats unverified answer (docs/plans/practice.md §15.5).
			if cur.Verified && !p.Verified {
				return syncer.ApplyResult{Applied: false}, nil
			}
			if cur.Verified == p.Verified && base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		if err := a.st.SyncUpsertPracticeAnswer(store.PracticeAnswer{
			Slug: rec.EntityID, ApproachMD: p.ApproachMD, Code: p.Code,
			Verified: p.Verified, VerifyNote: p.VerifyNote, Model: p.Model, CreatedAt: p.CreatedAt,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "flag":
		if rec.Deleted {
			if base != nil && base.LocalDirty {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeletePracticeProblemFlags(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceFlagPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeProblemFlags(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(practiceFlagPayload{Suspended: cur.Suspended, Mastered: cur.Mastered, UnorderedCmp: cur.UnorderedCmp}); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		if err := a.st.SyncUpsertPracticeProblemFlags(store.PracticeProblemFlags{
			Slug: rec.EntityID, Suspended: p.Suspended, Mastered: p.Mastered, UnorderedCmp: p.UnorderedCmp,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "list":
		if rec.Deleted {
			if base != nil && base.LocalDirty {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeletePracticeList(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceListPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeList(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(practiceListPayload{Name: cur.Name, Slugs: cur.Slugs}); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		if err := a.st.SyncUpsertPracticeList(store.PracticeList{ID: rec.EntityID, Name: p.Name, Kind: "custom", Slugs: p.Slugs}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "interview":
		if rec.Deleted {
			_ = a.st.SyncDeletePracticeInterview(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceInterviewPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeInterview(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(toInterviewPayload(*cur)); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		var fin *time.Time
		if p.FinishedAt > 0 {
			t := time.Unix(p.FinishedAt, 0).UTC()
			fin = &t
		}
		err := a.st.SyncUpsertPracticeInterview(store.PracticeInterview{
			ID: rec.EntityID, Kind: p.Kind, Topic: p.Topic, Status: p.Status, Stage: p.Stage,
			StartedAt: time.Unix(p.StartedAt, 0).UTC(), FinishedAt: fin,
			Report: p.Report, ScoresJSON: p.ScoresJSON, WeakTags: p.WeakTags,
		})
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "interview_msg":
		if rec.Deleted {
			_ = a.st.SyncDeleteInterviewMessage(rec.EntityID)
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
		if err := a.st.SyncUpsertInterviewMessage(store.InterviewMessage{
			ID: rec.EntityID, InterviewID: p.InterviewID, Role: p.Role, Content: p.Content, CreatedAt: time.Unix(p.CreatedAt, 0).UTC(),
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "deck":
		if rec.Deleted {
			if rec.EntityID == store.DefaultPracticeDeckID {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeletePracticeDeck(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p practiceDeckPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeDeck(rec.EntityID); err == nil && cur != nil {
			if h, _ := syncer.CanonicalHash(practiceDeckPayload{Name: cur.Name, Suspended: cur.Suspended, Sort: cur.Sort}); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
		}
		if err := a.st.SyncUpsertPracticeDeck(store.PracticeDeck{
			ID: rec.EntityID, Name: p.Name, Suspended: p.Suspended, Sort: p.Sort,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "card":
		if rec.Deleted {
			_ = a.st.SyncDeletePracticeCard(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var remote practiceCardPayload
		if err := json.Unmarshal(rec.Payload, &remote); err != nil {
			return syncer.ApplyResult{}, err
		}
		local, err := a.st.GetPracticeCard(rec.EntityID)
		if errors.Is(err, store.ErrNotFound) {
			local = nil
		} else if err != nil {
			return syncer.ApplyResult{}, err
		}
		if local == nil {
			err := a.st.SyncUpsertPracticeCard(store.PracticeCard{
				ID: rec.EntityID, DeckID: remote.DeckID, Kind: remote.Kind, Front: remote.Front, Back: remote.Back,
				Tags: remote.Tags, SourceKind: remote.SourceKind, SourceID: remote.SourceID, SourceURL: remote.SourceURL,
				Status: remote.Status, FieldTS: remote.FieldTS, CreatedAt: remote.CreatedAt,
			})
			if err != nil {
				return syncer.ApplyResult{}, err
			}
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		localP := toCardPayload(*local)
		if h, _ := syncer.CanonicalHash(localP); h == rec.Hash {
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
		}
		if base != nil && base.LocalDirty {
			// Deterministic per-field LWW merge (front, back, deck_id, status, kind, tags).
			merged := mergeCardFields(*local, remote)
			if err := a.st.SyncUpsertPracticeCard(merged); err != nil {
				return syncer.ApplyResult{}, err
			}
			// Returning rec.Hash/rec.HLC lets syncer Step 2 detect mergedHash != rec.Hash and push cleanly!
			return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		if base != nil && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		err = a.st.SyncUpsertPracticeCard(store.PracticeCard{
			ID: rec.EntityID, DeckID: remote.DeckID, Kind: remote.Kind, Front: remote.Front, Back: remote.Back,
			Tags: remote.Tags, SourceKind: remote.SourceKind, SourceID: remote.SourceID, SourceURL: remote.SourceURL,
			Status: remote.Status, FieldTS: remote.FieldTS, CreatedAt: remote.CreatedAt,
		})
		if err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "card_review":
		if rec.Deleted {
			_ = a.st.SyncDeletePracticeCardReview(rec.EntityID)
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
		if err := a.st.SyncUpsertPracticeCardReview(store.PracticeCardReview{
			ID: rec.EntityID, CardID: p.CardID, Cloze: p.Cloze, Grade: p.Grade, ReviewedAt: time.Unix(p.ReviewedAt, 0).UTC(),
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "settings":
		if base != nil && base.LocalDirty && syncer.CompareHLC(rec.HLC, base.BaseHLC) <= 0 {
			return syncer.ApplyResult{Applied: false}, nil
		}
		var cfg store.PracticeSettings
		if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetPracticeSettings(); err == nil {
			if h, _ := syncer.CanonicalHash(cur); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncSavePracticeSettings(cfg); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}
	return syncer.ApplyResult{}, nil
}

func mergeCardFields(local store.PracticeCard, remote practiceCardPayload) store.PracticeCard {
	out := local
	mergedTS := map[string]int64{}
	for k, v := range local.FieldTS {
		mergedTS[k] = v
	}
	pick := func(field string) bool {
		rt := remote.FieldTS[field]
		lt := local.FieldTS[field]
		if rt > lt {
			mergedTS[field] = rt
			return true
		}
		return false
	}
	if pick("deck_id") {
		out.DeckID = remote.DeckID
	}
	if pick("kind") {
		out.Kind = remote.Kind
	}
	if pick("front") {
		out.Front = remote.Front
	}
	if pick("back") {
		out.Back = remote.Back
	}
	if pick("status") {
		out.Status = remote.Status
	}
	if pick("tags") {
		out.Tags = remote.Tags
	}
	out.FieldTS = mergedTS
	return out
}

func (a *PracticeAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	// Clear existing synced tables cleanly before restoring snapshot (keep built-in lists & catalog cache).
	if atts, err := a.st.ListPracticeAttempts(""); err == nil {
		for _, v := range atts {
			_ = a.st.SyncDeletePracticeAttempt(v.ID)
		}
	}
	if drafts, err := a.st.ListPracticeDrafts(); err == nil {
		for _, d := range drafts {
			_ = a.st.SyncDeletePracticeDraft(d.Slug)
		}
	}
	if answers, err := a.st.ListPracticeAnswers(); err == nil {
		for _, ans := range answers {
			_ = a.st.SyncDeletePracticeAnswer(ans.Slug)
		}
	}
	if flags, err := a.st.ListPracticeProblemFlags(); err == nil {
		for _, f := range flags {
			_ = a.st.SyncDeletePracticeProblemFlags(f.Slug)
		}
	}
	if lists, err := a.st.ListPracticeLists(true); err == nil {
		for _, l := range lists {
			_ = a.st.SyncDeletePracticeList(l.ID)
		}
	}
	if ivs, err := a.st.ListPracticeInterviews(); err == nil {
		for _, iv := range ivs {
			_ = a.st.SyncDeletePracticeInterview(iv.ID)
		}
	}
	if cards, err := a.st.ListPracticeCards("", ""); err == nil {
		for _, c := range cards {
			_ = a.st.SyncDeletePracticeCard(c.ID)
		}
	}
	if decks, err := a.st.ListPracticeDecks(); err == nil {
		for _, d := range decks {
			if d.ID != store.DefaultPracticeDeckID {
				_ = a.st.SyncDeletePracticeDeck(d.ID)
			}
		}
	}
	for _, rec := range records {
		if rec.Deleted {
			continue
		}
		if _, err := a.ApplyRemote(ctx, rec, nil, opts); err != nil {
			res.Skipped++
		} else {
			res.Restored++
		}
	}
	return res, nil
}
