package schedule

import (
	"context"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	practicecontract "dashbord/modules/practice/contract"
)

var (
	reExtractURL = regexp.MustCompile(`https?://[^\s<>()\[\]{}"'，。；！？、）】》」]+`)
	reLCProbURL  = regexp.MustCompile(`(?i)leetcode\.(?:cn|com)/problems/[a-z0-9][a-z0-9-]*`)
)

func normalizePlanTargets(in []PlanTarget) []PlanTarget {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]PlanTarget, 0, len(in))
	for _, t := range in {
		t.Kind = strings.TrimSpace(t.Kind)
		t.ID = strings.TrimSpace(t.ID)
		t.Label = strings.TrimSpace(t.Label)
		t.Meta = strings.TrimSpace(t.Meta)
		if t.Kind == "" || t.ID == "" {
			continue
		}
		key := t.Kind + "\x00" + t.ID
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func splitRawIDs(rawID string, rawIDs []string) []string {
	var out []string
	seen := map[string]bool{}
	add := func(s string) {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			return
		}
		seen[s] = true
		out = append(out, s)
	}
	for _, s := range rawIDs {
		for _, part := range splitIDToken(s) {
			add(part)
		}
	}
	for _, part := range splitIDToken(rawID) {
		add(part)
	}
	return out
}

func splitIDToken(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	if !strings.ContainsAny(s, ",，、;|") {
		return []string{s}
	}
	return strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '|'
	})
}

func compactLowerStr(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range strings.ToLower(s) {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

// sanitizeSourceTargets validates kind/source_id/source_ids against PlannerContext,
// populates structured PlanTargets (supporting multi-problem / multi-entity items),
// and also matches items mentioned by title/slug in title+description when the AI omits IDs.
func sanitizeSourceTargets(pctx *PlannerContext, kind, id string, ids []string, title, desc string) (string, string, []PlanTarget) {
	kind = strings.TrimSpace(kind)
	rawIDs := splitRawIDs(id, ids)
	var targets []PlanTarget
	seen := map[string]bool{}
	addTarget := func(t PlanTarget) {
		t.Kind = strings.TrimSpace(t.Kind)
		t.ID = strings.TrimSpace(t.ID)
		if t.Kind == "" || t.ID == "" {
			return
		}
		k := t.Kind + "\x00" + t.ID
		if seen[k] {
			return
		}
		seen[k] = true
		targets = append(targets, t)
	}

	switch kind {
	case "todo":
		for _, cand := range rawIDs {
			if td, ok := pctx.ValidTodoIDs[cand]; ok {
				addTarget(PlanTarget{Kind: "todo", ID: td.ID, Label: td.Title})
			}
		}
		if len(targets) == 0 {
			kind = "goal_new"
		}
	case "project_task":
		for _, cand := range rawIDs {
			if tk, ok := pctx.ValidProjectTaskIDs[cand]; ok {
				addTarget(PlanTarget{Kind: "project_task", ID: tk.ID, Label: tk.Title, Meta: tk.ProjectID})
			}
		}
		if len(targets) == 0 {
			kind = "goal_new"
		}
	case "practice":
		for _, cand := range rawIDs {
			if pctx.ValidPracticeSlugs[cand] {
				ps := pctx.ValidPractice[cand]
				addTarget(PlanTarget{Kind: "practice", ID: cand, Label: ps.Title, Meta: ps.Difficulty})
			}
		}
	case "codelab":
		for _, cand := range rawIDs {
			if pctx.ValidCodelabRepoIDs[cand] {
				cl := pctx.ValidCodelab[cand]
				addTarget(PlanTarget{Kind: "codelab", ID: cand, Label: cl.RepoName})
			}
		}
	case "collect":
		for _, cand := range rawIDs {
			if pctx.ValidCollectIDs[cand] {
				it := pctx.ValidCollect[cand]
				addTarget(PlanTarget{Kind: "collect", ID: cand, Label: it.Title})
			}
		}
	case "rss":
		for _, cand := range rawIDs {
			if pctx.ValidRSSIDs[cand] {
				a := pctx.ValidRSS[cand]
				addTarget(PlanTarget{Kind: "rss", ID: cand, Label: a.Title})
			}
		}
	case "note":
		for _, cand := range rawIDs {
			if nt, ok := pctx.ValidNotes[cand]; ok {
				addTarget(PlanTarget{Kind: "note", ID: cand, Label: nt})
			}
		}
		if len(targets) == 0 {
			kind = "goal_new"
		}
	case "weekly":
		if pctx.WeeklyNoteID != "" {
			addTarget(PlanTarget{Kind: "weekly", ID: pctx.WeeklyNoteID, Label: "最近周报"})
		}
	default:
		kind = "goal_new"
	}

	// If AI mentioned context items in title/description without listing all IDs (e.g. multiple problems
	// in one "刷题" item), detect them against the collected candidates so they persist immediately.
	combined := strings.TrimSpace(title + "\n" + desc)
	if combined != "" {
		compCombined := compactLowerStr(combined)
		for _, p := range pctx.PracticeProblems {
			if p.Slug == "" {
				continue
			}
			tKey := compactLowerStr(p.Title)
			if strings.Contains(compCombined, strings.ToLower(p.Slug)) || (len([]rune(tKey)) >= 2 && strings.Contains(compCombined, tKey)) {
				addTarget(PlanTarget{Kind: "practice", ID: p.Slug, Label: p.Title, Meta: p.Difficulty})
			}
		}
		if kind == "codelab" && len(targets) == 0 {
			for _, cl := range pctx.CodelabItems {
				if cl.RepoID != "" && cl.RepoName != "" && strings.Contains(compCombined, compactLowerStr(cl.RepoName)) {
					addTarget(PlanTarget{Kind: "codelab", ID: cl.RepoID, Label: cl.RepoName})
				}
			}
		}
		if kind == "collect" && len(targets) == 0 {
			for _, it := range pctx.CollectItems {
				if it.ID != "" && len([]rune(it.Title)) >= 3 && strings.Contains(compCombined, compactLowerStr(it.Title)) {
					addTarget(PlanTarget{Kind: "collect", ID: it.ID, Label: it.Title})
				}
			}
		}
		if kind == "rss" && len(targets) == 0 {
			for _, a := range pctx.RSSItems {
				if a.ID != "" && len([]rune(a.Title)) >= 3 && strings.Contains(compCombined, compactLowerStr(a.Title)) {
					addTarget(PlanTarget{Kind: "rss", ID: a.ID, Label: a.Title})
				}
			}
		}
	}

	firstID := ""
	for _, t := range targets {
		if t.Kind == kind || (kind == "weekly" && t.Kind == "weekly") {
			firstID = t.ID
			break
		}
	}
	if firstID == "" && kind == "weekly" {
		firstID = pctx.WeeklyNoteID
	}
	return kind, firstID, normalizePlanTargets(targets)
}

func formatProblemLabel(m practicecontract.ProblemMatch) string {
	title := strings.TrimSpace(m.Title)
	if title == "" {
		title = m.Slug
	}
	if fid := strings.TrimSpace(m.FrontendID); fid != "" {
		return fid + ". " + title
	}
	return title
}

func extractExternalURLTargets(text string, skipLeetCodeProblems bool) []PlanTarget {
	if !strings.Contains(text, "http://") && !strings.Contains(text, "https://") {
		return nil
	}
	raws := reExtractURL.FindAllString(text, 4)
	if len(raws) == 0 {
		return nil
	}
	var out []PlanTarget
	seen := map[string]bool{}
	for _, raw := range raws {
		raw = strings.TrimRight(raw, ".,;:!?)]}'\"")
		if raw == "" || seen[raw] {
			continue
		}
		if skipLeetCodeProblems && reLCProbURL.MatchString(raw) {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			continue
		}
		seen[raw] = true
		label := u.Host
		if path := strings.Trim(u.Path, "/"); path != "" {
			segs := strings.Split(path, "/")
			last := segs[len(segs)-1]
			if len(last) > 24 {
				last = last[:24] + "…"
			}
			label = u.Host + "/" + last
		}
		out = append(out, PlanTarget{Kind: "url", ID: raw, Label: label})
	}
	return out
}

func appendTargetView(list *[]PlanTargetView, seen map[string]bool, t PlanTargetView) {
	t.Kind = strings.TrimSpace(t.Kind)
	t.ID = strings.TrimSpace(t.ID)
	t.Label = strings.TrimSpace(t.Label)
	t.Meta = strings.TrimSpace(t.Meta)
	if t.Kind == "" || t.ID == "" {
		return
	}
	key := t.Kind + "\x00" + t.ID
	if seen[key] {
		return
	}
	seen[key] = true
	*list = append(*list, t)
}

// resolvePracticeBatch calls practice.resolve_problems.v1 once for a batch of slugs and texts.
func (m *Module) resolvePracticeBatch(slugs []string, items []practicecontract.ProblemLookupItem) practicecontract.ResolveProblemsRes {
	if m.Broker == nil || !practicecontract.ResolveProblemsV1.Available(m.Broker) {
		return practicecontract.ResolveProblemsRes{}
	}
	if len(slugs) == 0 && len(items) == 0 {
		return practicecontract.ResolveProblemsRes{}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	res, err := practicecontract.ResolveProblemsV1.Invoke(ctx, m.Broker, m.ID(), practicecontract.ResolveProblemsReq{
		At:    m.now(),
		Slugs: slugs,
		Items: items,
	})
	if err != nil {
		return practicecontract.ResolveProblemsRes{}
	}
	return res
}

// enrichDailyPlanTargets resolves persisted + legacy + text-mentioned jump targets for every item in a DailyPlanView.
func (m *Module) enrichDailyPlanTargets(items []DailyPlanItemView, todosByID map[string]ScheduleTodo, taskMetaByID map[string]struct{ ProjectID, Title string }) {
	if len(items) == 0 {
		return
	}
	var allSlugs []string
	slugSeen := map[string]bool{}
	lookupItems := make([]practicecontract.ProblemLookupItem, len(items))
	addSlug := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || slugSeen[s] {
			return
		}
		slugSeen[s] = true
		allSlugs = append(allSlugs, s)
	}

	for i := range items {
		it := &items[i]
		for _, t := range it.DailyPlanItem.Targets {
			if t.Kind == "practice" {
				addSlug(t.ID)
			}
		}
		if it.SourceKind == "practice" && it.SourceID != "" {
			addSlug(it.SourceID)
		}
		text := strings.TrimSpace(it.Title + "\n" + it.Description)
		todoKey := it.TodoID
		if todoKey == "" && it.SourceKind == "todo" {
			todoKey = it.SourceID
		}
		if td, ok := todosByID[todoKey]; ok && td.Description != "" && !strings.Contains(text, td.Description) {
			text = strings.TrimSpace(text + "\n" + td.Description)
		}
		lookupItems[i] = practicecontract.ProblemLookupItem{
			Text:   text,
			Strict: it.SourceKind != "practice",
		}
	}

	resolved := m.resolvePracticeBatch(allSlugs, lookupItems)
	projNames := map[string]string{}
	needProjNames := false
	for _, it := range items {
		todoKey := it.TodoID
		if todoKey == "" && it.SourceKind == "todo" {
			todoKey = it.SourceID
		}
		if td, ok := todosByID[todoKey]; ok && td.ProjectID != "" {
			needProjNames = true
			break
		}
	}
	if needProjNames {
		projNames = m.projectNameMap()
	}

	for i := range items {
		it := &items[i]
		seen := map[string]bool{}
		var out []PlanTargetView

		// 1. Start from persisted Targets on DailyPlanItem.
		for _, t := range it.DailyPlanItem.Targets {
			tv := PlanTargetView{PlanTarget: t}
			if t.Kind == "practice" {
				if pm, ok := resolved.BySlug[strings.ToLower(t.ID)]; ok {
					tv.Label = formatProblemLabel(pm)
					if pm.Difficulty != "" {
						tv.Meta = pm.Difficulty
					}
					tv.Done = pm.DoneToday
				}
			} else if t.Kind == "project_task" && tv.Meta == "" {
				if tm, ok := taskMetaByID[t.ID]; ok {
					tv.Meta = tm.ProjectID
					if tv.Label == "" {
						tv.Label = tm.Title
					}
				}
			}
			appendTargetView(&out, seen, tv)
		}

		// 2. Include legacy single SourceID if not already represented.
		if it.SourceID != "" && it.SourceKind != "" && it.SourceKind != "goal_new" && it.SourceKind != "todo" {
			tv := PlanTargetView{PlanTarget: PlanTarget{Kind: it.SourceKind, ID: it.SourceID}}
			switch it.SourceKind {
			case "practice":
				if pm, ok := resolved.BySlug[strings.ToLower(it.SourceID)]; ok {
					tv.Label = formatProblemLabel(pm)
					tv.Meta = pm.Difficulty
					tv.Done = pm.DoneToday
				}
			case "project_task":
				if tm, ok := taskMetaByID[it.SourceID]; ok {
					tv.Meta = tm.ProjectID
					tv.Label = tm.Title
				}
			}
			appendTargetView(&out, seen, tv)
		}

		// 3. Append any practice problems matched in title/description (handles multi-problem & legacy plans).
		if i < len(resolved.Matched) {
			for _, pm := range resolved.Matched[i] {
				appendTargetView(&out, seen, PlanTargetView{
					PlanTarget: PlanTarget{
						Kind:  "practice",
						ID:    pm.Slug,
						Label: formatProblemLabel(pm),
						Meta:  pm.Difficulty,
					},
					Done: pm.DoneToday,
				})
			}
		}

		// 4. Include linked note / project from an underlying ScheduleTodo (when present).
		todoKey := it.TodoID
		if todoKey == "" && it.SourceKind == "todo" {
			todoKey = it.SourceID
		}
		if td, ok := todosByID[todoKey]; ok {
			if td.NoteID != "" {
				appendTargetView(&out, seen, PlanTargetView{
					PlanTarget: PlanTarget{Kind: "note", ID: td.NoteID, Label: "关联笔记"},
				})
			}
			if td.ProjectID != "" {
				lbl := projNames[td.ProjectID]
				if lbl == "" {
					lbl = "关联项目"
				}
				appendTargetView(&out, seen, PlanTargetView{
					PlanTarget: PlanTarget{Kind: "project", ID: td.ProjectID, Label: lbl},
				})
			}
		}

		// 5. Extract external URLs from title/description (skipping LeetCode URLs already resolved to practice targets).
		hasPractice := false
		for _, tv := range out {
			if tv.Kind == "practice" {
				hasPractice = true
				break
			}
		}
		for _, ut := range extractExternalURLTargets(lookupItems[i].Text, hasPractice) {
			appendTargetView(&out, seen, PlanTargetView{PlanTarget: ut})
		}

		it.Targets = out
	}
}

// enrichWhatNowTargets resolves jump targets for WhatNowResponse primary and alternatives.
func (m *Module) enrichWhatNowTargets(resp *WhatNowResponse) {
	opts := make([]*WhatNowOption, 0, 1+len(resp.Alternatives))
	opts = append(opts, &resp.Primary)
	for i := range resp.Alternatives {
		opts = append(opts, &resp.Alternatives[i])
	}

	var allSlugs []string
	slugSeen := map[string]bool{}
	lookupItems := make([]practicecontract.ProblemLookupItem, len(opts))
	addSlug := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || slugSeen[s] {
			return
		}
		slugSeen[s] = true
		allSlugs = append(allSlugs, s)
	}
	for i, opt := range opts {
		for _, t := range opt.Targets {
			if t.Kind == "practice" {
				addSlug(t.ID)
			}
		}
		if opt.SourceKind == "practice" && opt.SourceID != "" {
			addSlug(opt.SourceID)
		}
		lookupItems[i] = practicecontract.ProblemLookupItem{
			Text:   strings.TrimSpace(opt.Title + "\n" + opt.FirstStep),
			Strict: opt.SourceKind != "practice",
		}
	}

	resolved := m.resolvePracticeBatch(allSlugs, lookupItems)
	for i, opt := range opts {
		seen := map[string]bool{}
		var out []PlanTargetView
		for _, t := range opt.Targets {
			tv := t
			if t.Kind == "practice" {
				if pm, ok := resolved.BySlug[strings.ToLower(t.ID)]; ok {
					tv.Label = formatProblemLabel(pm)
					if pm.Difficulty != "" {
						tv.Meta = pm.Difficulty
					}
					tv.Done = pm.DoneToday
				}
			}
			appendTargetView(&out, seen, tv)
		}
		if opt.SourceID != "" && opt.SourceKind != "" && opt.SourceKind != "goal_new" && opt.SourceKind != "todo" {
			tv := PlanTargetView{PlanTarget: PlanTarget{Kind: opt.SourceKind, ID: opt.SourceID}}
			if opt.SourceKind == "practice" {
				if pm, ok := resolved.BySlug[strings.ToLower(opt.SourceID)]; ok {
					tv.Label = formatProblemLabel(pm)
					tv.Meta = pm.Difficulty
					tv.Done = pm.DoneToday
				}
			}
			appendTargetView(&out, seen, tv)
		}
		if i < len(resolved.Matched) {
			for _, pm := range resolved.Matched[i] {
				appendTargetView(&out, seen, PlanTargetView{
					PlanTarget: PlanTarget{
						Kind:  "practice",
						ID:    pm.Slug,
						Label: formatProblemLabel(pm),
						Meta:  pm.Difficulty,
					},
					Done: pm.DoneToday,
				})
			}
		}
		hasPractice := false
		for _, tv := range out {
			if tv.Kind == "practice" {
				hasPractice = true
				break
			}
		}
		for _, ut := range extractExternalURLTargets(lookupItems[i].Text, hasPractice) {
			appendTargetView(&out, seen, PlanTargetView{PlanTarget: ut})
		}
		opt.Targets = out
	}
}

// enrichTodoItems attaches jump targets to TodoItems by inheriting targets from recent adopted
// DailyPlanItems plus detecting practice problems and URLs mentioned in each todo.
func (m *Module) enrichTodoItems(items []TodoItem) {
	if len(items) == 0 {
		return
	}
	planItemByTodo := map[string]DailyPlanItem{}
	if plans, err := m.st.ListDailyPlans(14); err == nil {
		for _, pl := range plans {
			for _, it := range pl.Items {
				if it.TodoID != "" {
					if _, exists := planItemByTodo[it.TodoID]; !exists {
						planItemByTodo[it.TodoID] = it
					}
				}
			}
		}
	}

	var allSlugs []string
	slugSeen := map[string]bool{}
	lookupItems := make([]practicecontract.ProblemLookupItem, len(items))
	addSlug := func(s string) {
		s = strings.ToLower(strings.TrimSpace(s))
		if s == "" || slugSeen[s] {
			return
		}
		slugSeen[s] = true
		allSlugs = append(allSlugs, s)
	}

	for i := range items {
		td := &items[i]
		hasPracticeTarget := false
		for _, t := range td.ScheduleTodo.Targets {
			if t.Kind == "practice" {
				addSlug(t.ID)
				hasPracticeTarget = true
			}
		}
		pi, hasPI := planItemByTodo[td.ID]
		if hasPI {
			for _, t := range pi.Targets {
				if t.Kind == "practice" {
					addSlug(t.ID)
				}
			}
			if pi.SourceKind == "practice" && pi.SourceID != "" {
				addSlug(pi.SourceID)
			}
		}
		lookupItems[i] = practicecontract.ProblemLookupItem{
			Text:   strings.TrimSpace(td.Title + "\n" + td.Description),
			Strict: !(hasPracticeTarget || (hasPI && pi.SourceKind == "practice")),
		}
	}

	resolved := m.resolvePracticeBatch(allSlugs, lookupItems)
	for i := range items {
		td := &items[i]
		seen := map[string]bool{}
		var out []PlanTargetView
		// 1. Persisted targets on the todo itself (survives plan regeneration, >14d aging, repeat rollover, and sync).
		for _, t := range td.ScheduleTodo.Targets {
			if t.Kind == "todo" {
				continue
			}
			tv := PlanTargetView{PlanTarget: t}
			if t.Kind == "practice" {
				if pm, ok := resolved.BySlug[strings.ToLower(t.ID)]; ok {
					tv.Label = formatProblemLabel(pm)
					if pm.Difficulty != "" {
						tv.Meta = pm.Difficulty
					}
					tv.Done = pm.DoneToday
				}
			}
			appendTargetView(&out, seen, tv)
		}
		// 2. Fallback inheritance from recent DailyPlans (for todos adopted before targets_json persistence).
		if pi, hasPI := planItemByTodo[td.ID]; hasPI {
			for _, t := range pi.Targets {
				if t.Kind == "todo" {
					continue
				}
				tv := PlanTargetView{PlanTarget: t}
				if t.Kind == "practice" {
					if pm, ok := resolved.BySlug[strings.ToLower(t.ID)]; ok {
						tv.Label = formatProblemLabel(pm)
						if pm.Difficulty != "" {
							tv.Meta = pm.Difficulty
						}
						tv.Done = pm.DoneToday
					}
				}
				appendTargetView(&out, seen, tv)
			}
			if pi.SourceID != "" && pi.SourceKind != "" && pi.SourceKind != "goal_new" && pi.SourceKind != "todo" {
				tv := PlanTargetView{PlanTarget: PlanTarget{Kind: pi.SourceKind, ID: pi.SourceID}}
				if pi.SourceKind == "practice" {
					if pm, ok := resolved.BySlug[strings.ToLower(pi.SourceID)]; ok {
						tv.Label = formatProblemLabel(pm)
						tv.Meta = pm.Difficulty
						tv.Done = pm.DoneToday
					}
				}
				appendTargetView(&out, seen, tv)
			}
		}
		if i < len(resolved.Matched) {
			for _, pm := range resolved.Matched[i] {
				appendTargetView(&out, seen, PlanTargetView{
					PlanTarget: PlanTarget{
						Kind:  "practice",
						ID:    pm.Slug,
						Label: formatProblemLabel(pm),
						Meta:  pm.Difficulty,
					},
					Done: pm.DoneToday,
				})
			}
		}
		hasPractice := false
		for _, tv := range out {
			if tv.Kind == "practice" {
				hasPractice = true
				break
			}
		}
		for _, ut := range extractExternalURLTargets(lookupItems[i].Text, hasPractice) {
			appendTargetView(&out, seen, PlanTargetView{PlanTarget: ut})
		}
		td.Targets = out
	}
}
