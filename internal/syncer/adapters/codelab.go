package adapters

import (
	"context"
	"encoding/json"
	"errors"

	"dashbord/internal/store"
	"dashbord/internal/syncer"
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
	st *store.Store
}

func NewCodelabAdapter(st *store.Store) *CodelabAdapter {
	return &CodelabAdapter{st: st}
}

func (a *CodelabAdapter) Module() string { return store.SyncModCodelab }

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
	Model     string `json:"model"`
	CreatedAt int64  `json:"created_at"`
}

type codelabRoutePayload struct {
	RepoID    string                   `json:"repo_id"`
	Commit    string                   `json:"commit"`
	Goal      string                   `json:"goal"`
	Steps     []store.CodelabRouteStep `json:"steps"`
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

func toCodelabRepoPayload(r store.CodelabRepo) codelabRepoPayload {
	return codelabRepoPayload{
		RemoteURL: r.RemoteURL, DisplayName: r.DisplayName, Ref: r.Ref,
		Commit: r.Commit, Subdir: r.Subdir, CreatedAt: r.CreatedAt,
	}
}

func toCodelabRoutePayload(rt store.CodelabRoute) codelabRoutePayload {
	steps := rt.Steps
	if steps == nil {
		steps = []store.CodelabRouteStep{}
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
			out = append(out, makeRec("map", mp.ID, codelabMapPayload{
				RepoID: mp.RepoID, Commit: mp.Commit, OneLiner: mp.OneLiner,
				SummaryMD: mp.SummaryMD, Mermaid: mp.Mermaid, Model: mp.Model, CreatedAt: mp.CreatedAt,
			}))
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
	if cfg, err := a.st.GetCodelabSettings(); err == nil {
		out = append(out, makeRec("settings", "codelab", cfg))
	}
	return out, nil
}

func (a *CodelabAdapter) ExportEntity(_ context.Context, entityType, entityID string, _ syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	switch entityType {
	case "repo":
		r, err := a.st.GetCodelabRepo(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("repo", r.ID, toCodelabRepoPayload(*r))
		return &rec, nil
	case "map":
		mp, err := a.st.GetCodelabMap(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("map", mp.ID, codelabMapPayload{
			RepoID: mp.RepoID, Commit: mp.Commit, OneLiner: mp.OneLiner,
			SummaryMD: mp.SummaryMD, Mermaid: mp.Mermaid, Model: mp.Model, CreatedAt: mp.CreatedAt,
		})
		return &rec, nil
	case "route":
		rt, err := a.st.GetCodelabRoute(entityID)
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("route", rt.ID, toCodelabRoutePayload(*rt))
		return &rec, nil
	case "progress":
		p, err := a.st.GetCodelabProgress(entityID)
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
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
		if errors.Is(err, store.ErrNotFound) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		rec := makeRec("quiz", q.ID, toCodelabQuizPayload(*q))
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

func (a *CodelabAdapter) ApplyRemote(_ context.Context, rec syncer.ChangeRecord, base *store.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	switch rec.EntityType {
	case "repo":
		var p codelabRepoPayload
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &p); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "repo", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabRepo(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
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
				err := a.st.SyncUpsertCodelabRepo(store.CodelabRepo{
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
					curP := codelabMapPayload{
						RepoID: cur.RepoID, Commit: cur.Commit, OneLiner: cur.OneLiner,
						SummaryMD: cur.SummaryMD, Mermaid: cur.Mermaid, Model: cur.Model, CreatedAt: cur.CreatedAt,
					}
					if h, _ := syncer.CanonicalHash(curP); h != rec.Hash {
						return syncer.ApplyResult{Applied: false, NeedsPush: true, NewHash: rec.Hash, NewHLC: rec.HLC}, nil
					}
				}
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "map", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabMap(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
					return false, "", nil, "", nil
				}
				if err != nil {
					return false, "", nil, "", err
				}
				lp := codelabMapPayload{
					RepoID: cur.RepoID, Commit: cur.Commit, OneLiner: cur.OneLiner,
					SummaryMD: cur.SummaryMD, Mermaid: cur.Mermaid, Model: cur.Model, CreatedAt: cur.CreatedAt,
				}
				raw, h := marshalAndHash(lp)
				return true, h, raw, "架构地图 " + cur.Commit, nil
			},
			RemoteLabel: func() string { return "架构地图 " + p.Commit },
			ApplyRemote: func() (bool, error) {
				err := a.st.SyncUpsertCodelabMap(store.CodelabMap{
					ID: rec.EntityID, RepoID: p.RepoID, Commit: p.Commit, OneLiner: p.OneLiner,
					SummaryMD: p.SummaryMD, Mermaid: p.Mermaid, Model: p.Model, CreatedAt: p.CreatedAt,
				})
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "route", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabRoute(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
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
				err := a.st.SyncUpsertCodelabRoute(store.CodelabRoute{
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "progress", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabProgress(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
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
				err := a.st.SyncUpsertCodelabProgress(store.CodelabProgress{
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "mark", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabMark(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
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
				err := a.st.SyncUpsertCodelabMark(store.CodelabMark{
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
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "qa", Rec: rec, Base: base, Opts: opts,
			LoadLocal: func() (bool, string, json.RawMessage, string, error) {
				cur, err := a.st.GetCodelabQA(rec.EntityID)
				if errors.Is(err, store.ErrNotFound) {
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
				err := a.st.SyncUpsertCodelabQA(store.CodelabQA{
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
		if err := a.st.SyncUpsertCodelabFileRead(store.CodelabFileRead{
			ID: rec.EntityID, RepoID: p.RepoID, Commit: p.Commit, Path: p.Path, ReadAt: p.ReadAt,
		}); err != nil {
			return syncer.ApplyResult{}, err
		}
		return syncer.ApplyResult{Applied: true, NewHash: rec.Hash, NewHLC: rec.HLC, NotifyChange: true}, nil

	case "settings":
		var cfg store.CodelabSettings
		if !rec.Deleted {
			if err := json.Unmarshal(rec.Payload, &cfg); err != nil {
				return syncer.ApplyResult{}, err
			}
		}
		return applyStandardLWW(lwwEntitySpec{
			Module: store.SyncModCodelab, EntityType: "settings", Rec: rec, Base: base, Opts: opts,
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
			a.st.RecordSyncChange(store.SyncModCodelab, "repo", entityID, true)
			return nil
		}
		var p codelabRepoPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabRepo(store.CodelabRepo{
			ID: entityID, RemoteURL: p.RemoteURL, DisplayName: p.DisplayName,
			Ref: p.Ref, Commit: p.Commit, Subdir: p.Subdir, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "repo", entityID, false)
		return nil
	case "map":
		if deleted {
			_ = a.st.SyncDeleteCodelabMap(entityID)
			a.st.RecordSyncChange(store.SyncModCodelab, "map", entityID, true)
			return nil
		}
		var p codelabMapPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabMap(store.CodelabMap{
			ID: entityID, RepoID: p.RepoID, Commit: p.Commit, OneLiner: p.OneLiner,
			SummaryMD: p.SummaryMD, Mermaid: p.Mermaid, Model: p.Model, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "map", entityID, false)
		return nil
	case "route":
		if deleted {
			_ = a.st.SyncDeleteCodelabRoute(entityID)
			a.st.RecordSyncChange(store.SyncModCodelab, "route", entityID, true)
			return nil
		}
		var p codelabRoutePayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabRoute(store.CodelabRoute{
			ID: entityID, RepoID: p.RepoID, Commit: p.Commit, Goal: p.Goal, Steps: p.Steps, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "route", entityID, false)
		return nil
	case "progress":
		if deleted {
			_ = a.st.SyncDeleteCodelabProgress(entityID)
			a.st.RecordSyncChange(store.SyncModCodelab, "progress", entityID, true)
			return nil
		}
		var p codelabProgressPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabProgress(store.CodelabProgress{
			ID: entityID, RouteID: p.RouteID, StepIndex: p.StepIndex, DoneAt: p.DoneAt, Notes: p.Notes,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "progress", entityID, false)
		return nil
	case "mark":
		if deleted {
			_ = a.st.SyncDeleteCodelabMark(entityID)
			a.st.RecordSyncChange(store.SyncModCodelab, "mark", entityID, true)
			return nil
		}
		var p codelabMarkPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabMark(store.CodelabMark{
			ID: entityID, RepoID: p.RepoID, Commit: p.Commit, File: p.File, Line: p.Line,
			Kind: p.Kind, Content: p.Content, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "mark", entityID, false)
		return nil
	case "qa":
		if deleted {
			_ = a.st.SyncDeleteCodelabQA(entityID)
			a.st.RecordSyncChange(store.SyncModCodelab, "qa", entityID, true)
			return nil
		}
		var p codelabQAPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabQA(store.CodelabQA{
			ID: entityID, RepoID: p.RepoID, File: p.File, StartLine: p.StartLine,
			EndLine: p.EndLine, Question: p.Question, Answer: p.Answer, CreatedAt: p.CreatedAt,
		}); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "qa", entityID, false)
		return nil
	case "quiz":
		if deleted {
			_ = a.st.SyncDeleteCodelabQuiz(entityID)
			a.st.RecordSyncChange(store.SyncModCodelab, "quiz", entityID, true)
			return nil
		}
		var p codelabQuizPayload
		if err := json.Unmarshal(payload, &p); err != nil {
			return err
		}
		if err := a.st.SyncUpsertCodelabQuiz(p.quiz(entityID)); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "quiz", entityID, false)
		return nil
	case "settings":
		var cfg store.CodelabSettings
		if err := json.Unmarshal(payload, &cfg); err != nil {
			return err
		}
		if err := a.st.SyncSaveCodelabSettings(cfg); err != nil {
			return err
		}
		a.st.RecordSyncChange(store.SyncModCodelab, "settings", "codelab", false)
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
