package codelab

import (
	"context"
	"encoding/json"
	"errors"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// CodelabAdapter syncs portable source-reading data:
//   - repo (codelab_repos: remote URL, display name, ref, commit, subdir; NO local_dir!)
//   - map (codelab_maps: deterministic by repo+commit)
//   - route (codelab_routes: reading goal & steps)
//   - progress (codelab_progress: deterministic by route+step_index)
//   - mark (codelab_marks: line notes)
//   - qa (codelab_qa: AI Q&A turns)
//   - file_read (codelab_files_read: deterministic by repo+commit+path)
//   - quiz (codelab_quizzes: latest quiz per file, deterministic by repo+file, merged per question)
//   - settings (app_settings["codelab"])
//
// Strictly excluded: codelab_repo_local (machine-local path/project_id), codelab_local (clone root),
// cloned source trees, and cache.db codelab_analysis.
type CodelabAdapter struct {
	st *Store
}

func NewCodelabAdapter(st *Store) *CodelabAdapter {
	return &CodelabAdapter{st: st}
}

func (a *CodelabAdapter) Module() string { return SyncModCodelab }

type codelabRepoPayload struct {
	RemoteURL   string `json:"remote_url"`
	DisplayName string `json:"display_name"`
	Ref         string `json:"ref"`
	Commit      string `json:"commit"`
	Subdir      string `json:"subdir"`
	CreatedAt   int64  `json:"created_at"`
}

type codelabMapPayload struct {
	RepoID    string `json:"repo_id"`
	Commit    string `json:"commit"`
	OneLiner  string `json:"one_liner"`
	SummaryMD string `json:"summary_md"`
	Mermaid   string `json:"mermaid"`
	GuideJSON string `json:"guide_json,omitempty"`
	Model     string `json:"model"`
	CreatedAt int64  `json:"created_at"`
}

func toCodelabMapPayload(mp CodelabMap) codelabMapPayload {
	return codelabMapPayload{
		RepoID:    mp.RepoID,
		Commit:    mp.Commit,
		OneLiner:  mp.OneLiner,
		SummaryMD: mp.SummaryMD,
		Mermaid:   mp.Mermaid,
		GuideJSON: marshalGuideJSON(mp.Guide),
		Model:     mp.Model,
		CreatedAt: mp.CreatedAt,
	}
}

func fromCodelabMapPayload(id string, p codelabMapPayload) CodelabMap {
	return CodelabMap{
		ID:        id,
		RepoID:    p.RepoID,
		Commit:    p.Commit,
		OneLiner:  p.OneLiner,
		SummaryMD: p.SummaryMD,
		Mermaid:   p.Mermaid,
		Guide:     unmarshalGuideJSON(p.GuideJSON),
		Model:     p.Model,
		CreatedAt: p.CreatedAt,
	}
}

type codelabRoutePayload struct {
	RepoID    string                   `json:"repo_id"`
	Commit    string                   `json:"commit"`
	Goal      string                   `json:"goal"`
	Steps     []CodelabRouteStep `json:"steps"`
	CreatedAt int64                    `json:"created_at"`
}

type codelabProgressPayload struct {
	RouteID   string `json:"route_id"`
	StepIndex int    `json:"step_index"`
	DoneAt    int64  `json:"done_at"`
	Notes     string `json:"notes"`
}

type codelabMarkPayload struct {
	RepoID    string `json:"repo_id"`
	Commit    string `json:"commit"`
	File      string `json:"file"`
	Line      int    `json:"line"`
	Kind      string `json:"kind"`
	Content   string `json:"content"`
	CreatedAt int64  `json:"created_at"`
}

type codelabQAPayload struct {
	RepoID    string `json:"repo_id"`
	File      string `json:"file"`
	StartLine int    `json:"start_line"`
	EndLine   int    `json:"end_line"`
	Question  string `json:"question"`
	Answer    string `json:"answer"`
	CreatedAt int64  `json:"created_at"`
}

type codelabFileReadPayload struct {
	RepoID string `json:"repo_id"`
	Commit string `json:"commit"`
	Path   string `json:"path"`
	ReadAt int64  `json:"read_at"`
}

type codelabChatSessionPayload struct {
	RepoID    string `json:"repo_id"`
	Commit    string `json:"commit"`
	Subdir    string `json:"subdir"`
	Title     string `json:"title"`
	CreatedAt int64  `json:"created_at"`
}

type codelabChatMessagePayload struct {
	SessionID        string `json:"session_id"`
	RepoID           string `json:"repo_id"`
	Role             string `json:"role"`
	Content          string `json:"content"`
	ScopeJSON        string `json:"scope_json,omitempty"`
	CitationsJSON    string `json:"citations_json,omitempty"`
	TraceSummaryJSON string `json:"trace_summary_json,omitempty"`
	CreatedAt        int64  `json:"created_at"`
}

func toCodelabChatSessionPayload(s CodelabChatSession) codelabChatSessionPayload {
	return codelabChatSessionPayload{
		RepoID: s.RepoID, Commit: s.Commit, Subdir: s.Subdir, Title: s.Title, CreatedAt: s.CreatedAt,
	}
}

func fromCodelabChatSessionPayload(id string, p codelabChatSessionPayload) CodelabChatSession {
	return CodelabChatSession{
		ID: id, RepoID: p.RepoID, Commit: p.Commit, Subdir: p.Subdir, Title: p.Title, CreatedAt: p.CreatedAt,
	}
}

func toCodelabChatMessagePayload(m CodelabChatMessage) codelabChatMessagePayload {
	return codelabChatMessagePayload{
		SessionID:        m.SessionID,
		RepoID:           m.RepoID,
		Role:             m.Role,
		Content:          m.Content,
		ScopeJSON:        marshalScopeJSON(m.Scope),
		CitationsJSON:    marshalCitationsJSON(m.Citations),
		TraceSummaryJSON: marshalTraceSummaryJSON(m.TraceSummary),
		CreatedAt:        m.CreatedAt,
	}
}

func fromCodelabChatMessagePayload(id string, p codelabChatMessagePayload) CodelabChatMessage {
	return CodelabChatMessage{
		ID:           id,
		SessionID:    p.SessionID,
		RepoID:       p.RepoID,
		Role:         p.Role,
		Content:      p.Content,
		Scope:        unmarshalScopeJSON(p.ScopeJSON),
		Citations:    unmarshalCitationsJSON(p.CitationsJSON),
		TraceSummary: unmarshalTraceSummaryJSON(p.TraceSummaryJSON),
		CreatedAt:    p.CreatedAt,
	}
}

func toCodelabRepoPayload(r CodelabRepo) codelabRepoPayload {
	return codelabRepoPayload{
		RemoteURL: r.RemoteURL, DisplayName: r.DisplayName, Ref: r.Ref,
		Commit: r.Commit, Subdir: r.Subdir, CreatedAt: r.CreatedAt,
	}
}

func toCodelabRoutePayload(rt CodelabRoute) codelabRoutePayload {
	steps := rt.Steps
	if steps == nil {
		steps = []CodelabRouteStep{}
	}
	return codelabRoutePayload{
		RepoID: rt.RepoID, Commit: rt.Commit, Goal: rt.Goal, Steps: steps, CreatedAt: rt.CreatedAt,
	}
}

func (a *CodelabAdapter) ExportAll(_ context.Context, _ syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	var out []syncer.ChangeRecord
	if repos, err := a.st.ListCodelabRepos(); err == nil {
		for _, r := range repos {
			out = append(out, makeRec("repo", r.ID, toCodelabRepoPayload(r)))
		}
	}
	if maps, err := a.st.ListCodelabMaps(""); err == nil {
		for _, mp := range maps {
			out = append(out, makeRec("map", mp.ID, toCodelabMapPayload(mp)))
		}
	}
	if routes, err := a.st.ListCodelabRoutes(""); err == nil {
		for _, rt := range routes {
			out = append(out, makeRec("route", rt.ID, toCodelabRoutePayload(rt)))
		}
	}
	if progs, err := a.st.ListCodelabProgress(""); err == nil {
		for _, p := range progs {
			out = append(out, makeRec("progress", p.ID, codelabProgressPayload{
				RouteID: p.RouteID, StepIndex: p.StepIndex, DoneAt: p.DoneAt, Notes: p.Notes,
			}))
		}
	}
	if marks, err := a.st.ListCodelabMarks("", ""); err == nil {
		for _, m := range marks {
			out = append(out, makeRec("mark", m.ID, codelabMarkPayload{
				RepoID: m.RepoID, Commit: m.Commit, File: m.File, Line: m.Line,
				Kind: m.Kind, Content: m.Content, CreatedAt: m.CreatedAt,
			}))
		}
	}
	if qas, err := a.st.ListCodelabQA(""); err == nil {
		for _, q := range qas {
			out = append(out, makeRec("qa", q.ID, codelabQAPayload{
				RepoID: q.RepoID, File: q.File, StartLine: q.StartLine, EndLine: q.EndLine,
				Question: q.Question, Answer: q.Answer, CreatedAt: q.CreatedAt,
			}))
		}
	}
	if reads, err := a.st.ListCodelabFilesRead("", ""); err == nil {
		for _, rd := range reads {
			out = append(out, makeRec("file_read", rd.ID, codelabFileReadPayload{
				RepoID: rd.RepoID, Commit: rd.Commit, Path: rd.Path, ReadAt: rd.ReadAt,
			}))
		}
	}
	if quizzes, err := a.st.ListCodelabQuizzes(""); err == nil {
		for _, q := range quizzes {
			out = append(out, makeRec("quiz", q.ID, toCodelabQuizPayload(q)))
		}
	}
	if sessions, err := a.st.ListCodelabChatSessions(""); err == nil {
		for _, s := range sessions {
			out = append(out, makeRec("chat_session", s.ID, toCodelabChatSessionPayload(s)))
		}
	}
	if msgs, err := a.st.ListCodelabChatMessages(""); err == nil {
		for _, m := range msgs {
			out = append(out, makeRec("chat_message", m.ID, toCodelabChatMessagePayload(m)))
		}
	}
	if cfg, err := a.st.GetCodelabSettings(); err == nil {
		out = append(out, makeRec("settings", "codelab", cfg))
	}
	return out, nil
}

func (a *CodelabAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "repo":
		r, err := a.st.GetCodelabRepo(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("repo", r.ID, toCodelabRepoPayload(*r))
		return &rec, nil
	case "map":
		mp, err := a.st.GetCodelabMap(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("map", mp.ID, toCodelabMapPayload(*mp))
		return &rec, nil
	case "route":
		rt, err := a.st.GetCodelabRoute(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("route", rt.ID, toCodelabRoutePayload(*rt))
		return &rec, nil
	case "progress":
		p, err := a.st.GetCodelabProgress(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("progress", p.ID, codelabProgressPayload{
			RouteID: p.RouteID, StepIndex: p.StepIndex, DoneAt: p.DoneAt, Notes: p.Notes,
		})
		return &rec, nil
	case "mark":
		m, err := a.st.GetCodelabMark(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("mark", m.ID, codelabMarkPayload{
			RepoID: m.RepoID, Commit: m.Commit, File: m.File, Line: m.Line,
			Kind: m.Kind, Content: m.Content, CreatedAt: m.CreatedAt,
		})
		return &rec, nil
	case "qa":
		q, err := a.st.GetCodelabQA(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("qa", q.ID, codelabQAPayload{
			RepoID: q.RepoID, File: q.File, StartLine: q.StartLine, EndLine: q.EndLine,
			Question: q.Question, Answer: q.Answer, CreatedAt: q.CreatedAt,
		})
		return &rec, nil
	case "file_read":
		rd, err := a.st.GetCodelabFileRead(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("file_read", rd.ID, codelabFileReadPayload{
			RepoID: rd.RepoID, Commit: rd.Commit, Path: rd.Path, ReadAt: rd.ReadAt,
		})
		return &rec, nil
	case "quiz":
		q, err := a.st.GetCodelabQuiz(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("quiz", q.ID, toCodelabQuizPayload(*q))
		return &rec, nil
	case "chat_session":
		s, err := a.st.GetCodelabChatSession(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("chat_session", s.ID, toCodelabChatSessionPayload(*s))
		return &rec, nil
	case "chat_message":
		m, err := a.st.GetCodelabChatMessage(entityID)
		if errors.Is(err, ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("chat_message", m.ID, toCodelabChatMessagePayload(*m))
		return &rec, nil
	case "settings":
		cfg, err := a.st.GetCodelabSettings()
		if err != nil {
			return nil, err
		}
		rec := makeRec("settings", "codelab", cfg)
		return &rec, nil
	}
	return nil, nil
}

func (a *CodelabAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "repo":
		var p codelabRepoPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "repo", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabRepo(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toCodelabRepoPayload(*cur)
				raw, h := marshalAndHash(lp)
				lbl := cur.DisplayName
				if lbl == "" {
					lbl = cur.RemoteURL
				}
				return true, h, raw, lbl, nil
			},
			RemoteLabel: func() string {
				if p.DisplayName != "" {
					return p.DisplayName
				}
				return p.RemoteURL
			},
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabRepo(CodelabRepo{
					ID: rec.EntityID, RemoteURL: p.RemoteURL, DisplayName: p.DisplayName,
					Ref: p.Ref, Commit: p.Commit, Subdir: p.Subdir, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabRepo(rec.EntityID) },
		})

	case "map":
		var p codelabMapPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			if cur, err := a.st.GetCodelabMap(rec.EntityID); err == nil && cur != nil {
				if cur.CreatedAt > p.CreatedAt {
					curP := toCodelabMapPayload(*cur)
					if h, _ := syncer.CanonicalHash(curP); h != rec.Hash {
						return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
					}
				}
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "map", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabMap(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toCodelabMapPayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, "架构地图 " + cur.Commit, nil
			},
			RemoteLabel: func() string { return "架构地图 " + p.Commit },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabMap(fromCodelabMapPayload(rec.EntityID, p))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabMap(rec.EntityID) },
		})

	case "route":
		var p codelabRoutePayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "route", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabRoute(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := toCodelabRoutePayload(*cur)
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Goal, nil
			},
			RemoteLabel: func() string { return p.Goal },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabRoute(CodelabRoute{
					ID: rec.EntityID, RepoID: p.RepoID, Commit: p.Commit, Goal: p.Goal, Steps: p.Steps, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabRoute(rec.EntityID) },
		})

	case "progress":
		var p codelabProgressPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
			// Preserve non-empty notes if both completed the same step offline without overwriting with empty.
			if cur, err := a.st.GetCodelabProgress(rec.EntityID); err == nil && cur != nil {
				if cur.Notes != "" && p.Notes == "" && (base == nil || base.BaseHash == "" || base.LocalDirty) {
					return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
				}
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "progress", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabProgress(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := codelabProgressPayload{RouteID: cur.RouteID, StepIndex: cur.StepIndex, DoneAt: cur.DoneAt, Notes: cur.Notes}
				raw, h := marshalAndHash(lp)
				return true, h, raw, "阅读进度", nil
			},
			RemoteLabel: func() string { return "阅读进度" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabProgress(CodelabProgress{
					ID: rec.EntityID, RouteID: p.RouteID, StepIndex: p.StepIndex, DoneAt: p.DoneAt, Notes: p.Notes,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabProgress(rec.EntityID) },
		})

	case "mark":
		var p codelabMarkPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "mark", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabMark(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := codelabMarkPayload{
					RepoID: cur.RepoID, Commit: cur.Commit, File: cur.File, Line: cur.Line,
					Kind: cur.Kind, Content: cur.Content, CreatedAt: cur.CreatedAt,
				}
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.File, nil
			},
			RemoteLabel: func() string { return p.File },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabMark(CodelabMark{
					ID: rec.EntityID, RepoID: p.RepoID, Commit: p.Commit, File: p.File, Line: p.Line,
					Kind: p.Kind, Content: p.Content, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabMark(rec.EntityID) },
		})

	case "qa":
		var p codelabQAPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "qa", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabQA(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := codelabQAPayload{
					RepoID: cur.RepoID, File: cur.File, StartLine: cur.StartLine, EndLine: cur.EndLine,
					Question: cur.Question, Answer: cur.Answer, CreatedAt: cur.CreatedAt,
				}
				raw, h := marshalAndHash(lp)
				return true, h, raw, cur.Question, nil
			},
			RemoteLabel: func() string { return p.Question },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabQA(CodelabQA{
					ID: rec.EntityID, RepoID: p.RepoID, File: p.File, StartLine: p.StartLine,
					EndLine: p.EndLine, Question: p.Question, Answer: p.Answer, CreatedAt: p.CreatedAt,
				})
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabQA(rec.EntityID) },
		})

	case "quiz":
		return a.applyQuiz(rec, base, opts)

	case "file_read":
		if rec.Deleted {
			localHLC := syncer.EffectiveLocalHLC(base, opts.LocalDeviceID)
			if localHLC != "" && syncer.CompareHLC(rec.HLC, localHLC) < 0 {
				return syncer.ApplyResult{Applied: false}, nil
			}
			_ = a.st.SyncDeleteCodelabFileRead(rec.EntityID)
			return syncer.ApplyResult{Applied: true, NewHash: "deleted", NewHLC: rec.HLC, NotifyChange: true}, nil
		}
		var p codelabFileReadPayload
		if err := json.Unmarshal(rec.Payload, &p); err != nil {
			return syncer.ApplyResult{}, err
		}
		if cur, err := a.st.GetCodelabFileRead(rec.EntityID); err == nil && cur != nil {
			curP := codelabFileReadPayload{RepoID: cur.RepoID, Commit: cur.Commit, Path: cur.Path, ReadAt: cur.ReadAt}
			if h, _ := syncer.CanonicalHash(curP); h == rec.Hash {
				return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
			// Deterministic convergence: keep earliest ReadAt when both read offline.
			if cur.ReadAt < p.ReadAt {
				return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
			}
		}
		if err := a.st.SyncUpsertCodelabFileRead(CodelabFileRead{
			ID: rec.EntityID, RepoID: p.RepoID, Commit: p.Commit, Path: p.Path, ReadAt: p.ReadAt,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "chat_session":
		var p codelabChatSessionPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "chat_session", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabChatSession(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(toCodelabChatSessionPayload(*cur))
				return true, h, raw, firstNonEmpty(cur.Title, "领读会话"), nil
			},
			RemoteLabel: func() string { return firstNonEmpty(p.Title, "领读会话") },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabChatSession(fromCodelabChatSessionPayload(rec.EntityID, p))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabChatSession(rec.EntityID) },
		})

	case "chat_message":
		var p codelabChatMessagePayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "chat_message", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabChatMessage(rec.EntityID)
				if errors.Is(err, ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				raw, h := marshalAndHash(toCodelabChatMessagePayload(*cur))
				return true, h, raw, truncateRunes(cur.Content, 30), nil
			},
			RemoteLabel: func() string { return truncateRunes(p.Content, 30) },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabChatMessage(fromCodelabChatMessagePayload(rec.EntityID, p))
				return err == nil, err
			},
			DeleteLocal: func() error { return a.st.SyncDeleteCodelabChatMessage(rec.EntityID) },
		})

	case "settings":
		var cfg CodelabSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return syncer.ApplyStandardLWW(syncer.LWWEntitySpec{
			Module: SyncModCodelab, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabSettings()
				if err != nil {
					return false, "", nil, "源码阅读设置", nil
				}
				raw, h := marshalAndHash(cur)
				return true, h, raw, "源码阅读设置", nil
			},
			RemoteLabel: func() string { return "源码阅读设置" },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncSaveCodelabSettings(cfg)
				return err == nil, err
			},
		})
	}
	return syncer.ApplyResult{}, nil
}

func (a *CodelabAdapter) ApplyConflictPayload(_ context.Context, entityType, entityID string, payload json.RawMessage, deleted bool, _ syncer.ApplyOpts) error {
	switch entityType {
	case "repo":
		if deleted {
			_ = a.st.SyncDeleteCodelabRepo(entityID)
			a.st.recordSyncChange("repo", entityID, true)
			return nil
		}
		var p codelabRepoPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabRepo(CodelabRepo{
			ID: entityID, RemoteURL: p.RemoteURL, DisplayName: p.DisplayName,
			Ref: p.Ref, Commit: p.Commit, Subdir: p.Subdir, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.recordSyncChange("repo", entityID, false)
		return nil
	case "map":
		if deleted {
			_ = a.st.SyncDeleteCodelabMap(entityID)
			a.st.recordSyncChange("map", entityID, true)
			return nil
		}
		var p codelabMapPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabMap(fromCodelabMapPayload(entityID, p)); err != nil {
			return err
		}
		a.st.recordSyncChange("map", entityID, false)
		return nil
	case "route":
		if deleted {
			_ = a.st.SyncDeleteCodelabRoute(entityID)
			a.st.recordSyncChange("route", entityID, true)
			return nil
		}
		var p codelabRoutePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabRoute(CodelabRoute{
			ID: entityID, RepoID: p.RepoID, Commit: p.Commit, Goal: p.Goal, Steps: p.Steps, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.recordSyncChange("route", entityID, false)
		return nil
	case "progress":
		if deleted {
			_ = a.st.SyncDeleteCodelabProgress(entityID)
			a.st.recordSyncChange("progress", entityID, true)
			return nil
		}
		var p codelabProgressPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabProgress(CodelabProgress{
			ID: entityID, RouteID: p.RouteID, StepIndex: p.StepIndex, DoneAt: p.DoneAt, Notes: p.Notes,
		}); err != nil {
			return err
		}
		a.st.recordSyncChange("progress", entityID, false)
		return nil
	case "mark":
		if deleted {
			_ = a.st.SyncDeleteCodelabMark(entityID)
			a.st.recordSyncChange("mark", entityID, true)
			return nil
		}
		var p codelabMarkPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabMark(CodelabMark{
			ID: entityID, RepoID: p.RepoID, Commit: p.Commit, File: p.File, Line: p.Line,
			Kind: p.Kind, Content: p.Content, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.recordSyncChange("mark", entityID, false)
		return nil
	case "qa":
		if deleted {
			_ = a.st.SyncDeleteCodelabQA(entityID)
			a.st.recordSyncChange("qa", entityID, true)
			return nil
		}
		var p codelabQAPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabQA(CodelabQA{
			ID: entityID, RepoID: p.RepoID, File: p.File, StartLine: p.StartLine,
			EndLine: p.EndLine, Question: p.Question, Answer: p.Answer, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.recordSyncChange("qa", entityID, false)
		return nil
	case "quiz":
		if deleted {
			_ = a.st.SyncDeleteCodelabQuiz(entityID)
			a.st.recordSyncChange("quiz", entityID, true)
			return nil
		}
		var p codelabQuizPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabQuiz(p.quiz(entityID)); err != nil {
			return err
		}
		a.st.recordSyncChange("quiz", entityID, false)
		return nil
	case "chat_session":
		if deleted {
			_ = a.st.SyncDeleteCodelabChatSession(entityID)
			a.st.recordSyncChange("chat_session", entityID, true)
			return nil
		}
		var p codelabChatSessionPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabChatSession(fromCodelabChatSessionPayload(entityID, p)); err != nil {
			return err
		}
		a.st.recordSyncChange("chat_session", entityID, false)
		return nil
	case "chat_message":
		if deleted {
			_ = a.st.SyncDeleteCodelabChatMessage(entityID)
			a.st.recordSyncChange("chat_message", entityID, true)
			return nil
		}
		var p codelabChatMessagePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabChatMessage(fromCodelabChatMessagePayload(entityID, p)); err != nil {
			return err
		}
		a.st.recordSyncChange("chat_message", entityID, false)
		return nil
	case "settings":
		var cfg CodelabSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveCodelabSettings(cfg); err != nil {
			return err
		}
		a.st.recordSyncChange("settings", "codelab", false)
		return nil
	}
	return nil
}

func (a *CodelabAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var res syncer.RestoreResult
	if repos, err := a.st.ListCodelabRepos(); err == nil {
		for _, r := range repos {
			_ = a.st.SyncDeleteCodelabRepo(r.ID)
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

func marshalAndHash(v any) (json.RawMessage, string) {
	raw, _ := json.Marshal(v)
	h, _ := syncer.CanonicalHash(v)
	return raw, h
}

func makeRec(entityType, entityID string, payload any) syncer.ChangeRecord {
	raw, _ := json.Marshal(payload)
	h, _ := syncer.CanonicalHash(payload)
	return syncer.ChangeRecord{EntityType: entityType, EntityID: entityID, Hash: h, Payload: raw}
}
