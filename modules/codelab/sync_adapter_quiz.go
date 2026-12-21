package codelab

import (
	"encoding/json"
	"errors"

	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"
)

type codelabQuizPayload struct {
	RepoID    string                  `json:"repo_id"`
	Commit    string                  `json:"commit"`
	File      string                  `json:"file"`
	Items     []CodelabQuizItem `json:"items"`
	CreatedAt int64                   `json:"created_at"`
}

func toCodelabQuizPayload(q CodelabQuiz) codelabQuizPayload {
	return codelabQuizPayload{RepoID: q.RepoID, Commit: q.Commit, File: q.File, Items: q.Items, CreatedAt: q.CreatedAt}
}

func (p codelabQuizPayload) quiz(id string) CodelabQuiz {
	return CodelabQuiz{ID: id, RepoID: p.RepoID, Commit: p.Commit, File: p.File, Items: p.Items, CreatedAt: p.CreatedAt}
}

// mergeQuiz combines two versions of a file's quiz the same way on every device: the newer quiz
// wins, and within one quiz every question keeps its latest graded answer.
func mergeQuiz(a, b codelabQuizPayload) codelabQuizPayload {
	if a.CreatedAt != b.CreatedAt {
		if a.CreatedAt > b.CreatedAt {
			return a
		}
		return b
	}
	same := len(a.Items) == len(b.Items)
	for i := 0; same && i < len(a.Items); i++ {
		same = a.Items[i].Question == b.Items[i].Question
	}
	if !same { // two quizzes of the same second
		ra, _ := json.Marshal(a)
		rb, _ := json.Marshal(b)
		if string(ra) > string(rb) {
			return a
		}
		return b
	}
	out := a
	out.Items = append([]CodelabQuizItem{}, a.Items...)
	for i, it := range b.Items {
		cur := out.Items[i]
		if it.GradedAt > cur.GradedAt || (it.GradedAt == cur.GradedAt && it.Answer+"\x00"+it.Feedback > cur.Answer+"\x00"+cur.Feedback) {
			out.Items[i] = it
		}
	}
	return out
}

func (a *CodelabAdapter) applyQuiz(rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	cur, err := a.st.GetCodelabQuiz(rec.EntityID)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return syncer.ApplyResult{}, err
	}
	if rec.Deleted {
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "quiz", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				if cur == nil {
					return false, "", nil, "", nil
				}
				raw, h := marshalAndHash(toCodelabQuizPayload(*cur))
				return true, h, raw, "读后检验 " + cur.File, nil
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabQuiz(rec.EntityID) },
		})
	}
	var p codelabQuizPayload
	if err := json.Unmarshal(rec.Payload, &p); err != nil {
		return syncer.ApplyResult{}, err
	}
	if cur == nil {
		// Deleted here after the remote change: keep the deletion and push it.
		if base != nil && base.LocalDirty && syncer.CompareHLC(syncer.EffectiveLocalHLC(base, opts.LocalDeviceID), rec.HLC) > 0 {
			return syncer.ApplyResult{NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
		}
		if err := a.st.SyncUpsertCodelabQuiz(p.quiz(rec.EntityID)); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil
	}
	local := toCodelabQuizPayload(*cur)
	merged := mergeQuiz(local, p)
	_, localHash := marshalAndHash(local)
	_, mergedHash := marshalAndHash(merged)
	if mergedHash != localHash {
		if err := a.st.SyncUpsertCodelabQuiz(merged.quiz(rec.EntityID)); err != nil {
			return syncer.ApplyResult{}, err
		}
	}
	needsPush := mergedHash != rec.Hash
	return syncer.ApplyResult{
		Applied: !needsPush, NeedsPush: needsPush, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: mergedHash != localHash,
	}, nil
}
