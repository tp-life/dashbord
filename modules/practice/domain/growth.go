// 成长档案只投影本人已有的学习事实。个人纪录、连续天数和分组对比均可重算，不能反过来写入成绩或掌握度。
package domain

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// GrowthScope 是用户选择的统计范围。日期按规划时区首尾均含，可选单一目标、知识点、活动或具体一条记录。
type GrowthScope struct {
	From    string `json:"from"`
	To      string `json:"to"`
	Goal    string `json:"goal,omitempty"`
	Concept string `json:"concept,omitempty"`
	Kind    string `json:"kind,omitempty"`
	Key     string `json:"key,omitempty"`
}

// GrowthRow 的 Key 只由来源类型和原操作号生成。原文、代码和引用标识仅在本人要求对比时返回。
type GrowthRow struct {
	Key      string `json:"key"`
	Group    string `json:"group,omitempty"`
	Kind     string `json:"kind"`
	Title    string `json:"title"`
	Detail   string `json:"detail"`
	At       int64  `json:"at"`
	Date     string `json:"date"`
	Verified bool   `json:"verified,omitempty"`
	Resolved bool   `json:"resolved,omitempty"`
	ID       string `json:"-"`
	Body     string `json:"-"`
	goals    map[string]bool
	concepts map[string]bool
	spans    []Span
}

// GrowthArchive 是本次快照的可用记录。名称只供选择，目标和知识点一律使用稳定编号关联。
type GrowthArchive struct {
	Rows     []GrowthRow
	Goals    map[string]string
	Concepts map[string]string
}

// GrowthInput 归集已获准使用的学习事实。未授权的面试及其派生内容在进入时间线前排除，孤立作答等待关联到齐。
type GrowthInput struct {
	ReportInput
	Labs     []LabRevision
	Language []LanguageEntry
	Library  []LibraryEvent
	Research []ResearchEvent
	Excluded map[string]bool
	Hidden   map[string]bool
}

// GrowthKey 接收来源分类、原始标识，返回仅用于成长档案的稳定摘要。删除标记不持有标题、个人作答或原始标识。
func GrowthKey(kind, id string) string { return stableKey("practice-growth-v1", kind, id) }

// growthLabel 接收任意单行或多行文字，返回长度受限的展示名。保持 Unicode 字符完整，防止列表泄露长篇内容。
func growthLabel(text string) string {
	v := []rune(strings.Join(strings.Fields(text), " "))
	if len(v) > 78 {
		return string(v[:78]) + "…"
	}
	return string(v)
}

// Archive 接收统计时刻，返回同一快照中的可见时间线。重复引用不重复计数，作答优先按实际提交时间归属，未来记录等到时间到达后再显示。
func (in GrowthInput) Archive(now time.Time) GrowthArchive {
	out := GrowthArchive{Rows: []GrowthRow{}, Goals: map[string]string{}, Concepts: map[string]string{}}
	byConcept := map[string][]string{}
	byNode := map[[2]string]string{}
	type link struct{ goal, concept string }
	related := map[string][]link{}
	for _, g := range in.Goals {
		if g.Goal.Status == "trashed" || len(g.Conflicts) > 0 {
			continue
		}
		out.Goals[g.ID] = g.Goal.Title
		for _, n := range g.Goal.Nodes {
			if n.ConceptID != "" {
				out.Concepts[n.ConceptID] = n.Concept
				byConcept[n.ConceptID] = append(byConcept[n.ConceptID], g.ID)
				byNode[[2]string{g.ID, n.ID}] = n.ConceptID
			}
			if n.Record != nil {
				key := GrowthKey(n.Record.Kind, n.Record.ID)
				related[key] = append(related[key], link{g.ID, n.ConceptID})
			}
		}
	}
	// 已撤回、未决或缺少原件的证据不能把记录重新归类。仅采纳仍然可解析的知识点关联。
	for _, c := range EvidenceCases(in.Evidence) {
		e := c.Entry
		if c.Status == "withdrawn" || c.Status == "conflict" || c.Status == "appeal" || e.At > now.Unix() || !in.Facts.Available(e) {
			continue
		}
		kind := map[string]string{"code": "attempt", "quiz": "submission", "retell": "submission", "recall": "card_review"}[e.Kind]
		if kind != "" && e.Ref != "" {
			key := GrowthKey(kind, e.Ref)
			related[key] = append(related[key], link{"", e.Concept})
		}
	}
	// add 接收单条活动、对比身份、目标和知识点，无返回值。多目标共享知识点时同一活动可命中多个筛选，整体只出现一次。
	add := func(r GrowthRow, group, goal, concept string) {
		r.Key = GrowthKey(r.Kind, r.ID)
		if in.Hidden[r.Key] || r.At <= 0 || r.At > now.Unix() {
			return
		}
		if group != "" {
			r.Group = GrowthKey(r.Kind, group)
		}
		r.Date = time.Unix(r.At, 0).In(now.Location()).Format(time.DateOnly)
		r.Title = growthLabel(r.Title)
		r.goals = map[string]bool{}
		r.concepts = map[string]bool{}
		for _, a := range append(related[r.Key], link{goal, concept}) {
			if _, ok := out.Goals[a.goal]; ok {
				r.goals[a.goal] = true
			}
			if a.concept == "" {
				continue
			}
			r.concepts[a.concept] = true
			if out.Concepts[a.concept] == "" {
				out.Concepts[a.concept] = a.concept
			}
			for _, g := range byConcept[a.concept] {
				r.goals[g] = true
			}
		}
		out.Rows = append(out.Rows, r)
	}
	// 复用错题本的真实复测规则，普通自评、查看答案后的通过都不能解除薄弱点。被移除的活动不再用于档案内的证明。
	var attempts []AttemptFact
	for _, f := range in.Facts.Code {
		if !in.Excluded[f.ID] && !in.Hidden[GrowthKey("attempt", f.ID)] {
			attempts = append(attempts, f)
		}
	}
	solved := map[string]bool{}
	for _, m := range Mistakes(attempts, now.Unix()) {
		for _, failure := range m.replayFailures() {
			if failure.resolution != "" {
				solved[failure.fact.ID] = true
			}
		}
	}
	for _, f := range attempts {
		detail := "作答已保存"
		if f.Independent() {
			detail = "独立验证通过"
		} else if f.Hints > 0 || f.Answer {
			detail = "借助提示或答案"
		}
		if solved[f.ID] {
			detail = "薄弱点已解决"
		} else if f.missed() {
			detail += " · 待补弱"
		}
		add(GrowthRow{Kind: "attempt", Resolved: solved[f.ID], ID: f.ID, Title: f.Slug, At: f.At, Detail: detail, Verified: f.Independent()}, f.Slug, "", "")
	}
	for _, f := range in.Facts.Recall {
		grade := map[string]string{"again": "需要重学", "hard": "困难", "good": "记得", "easy": "轻松"}[f.Grade]
		add(GrowthRow{Kind: "card_review", ID: f.ID, Title: "知识卡片复习", Detail: grade, At: f.At}, "", "", "")
	}
	// 重放只操作档案副本，不修改报告或复习队列所使用的原始判定。
	visible := map[string]*Submission{}
	for id, answer := range in.Drills.Submitted(now.Unix()) {
		if in.Hidden[GrowthKey("submission", id)] {
			continue
		}
		copy := *answer
		copy.Resolved = false
		visible[id] = &copy
	}
	in.Drills.Attempts = visible
	in.Drills.ResolveReviews(in.Evidence, now)
	for _, a := range in.Drills.Attempts {
		if a.Diagnostic {
			continue
		}
		detail := map[string]string{"passed": "独立通过", "failed": "待补弱", "assisted": "有辅助", "pending": "待评阅"}[a.Status]
		if detail == "" {
			detail = "等待复核"
		}
		if a.Resolved {
			detail = "薄弱点已解决"
		}
		add(GrowthRow{Kind: "submission", ID: a.ID, Title: a.Question.Prompt, At: a.At, Detail: detail, Body: a.Answer, Verified: a.Status == "passed", Resolved: a.Resolved}, a.Question.ID, "", a.Concept)
	}
	for _, s := range in.Sessions {
		if s.Seconds <= 0 {
			continue
		}
		add(GrowthRow{Kind: "session", ID: s.ID, Title: s.Task.Title, At: s.Started, Detail: fmt.Sprintf("专注 %d 分 %d 秒", s.Seconds/60, s.Seconds%60), spans: s.Spans}, "", s.Task.Goal, byNode[[2]string{s.Task.Goal, s.Task.Ref}])
	}
	for _, v := range in.Labs {
		detail := fmt.Sprintf("第 %d 版 · %s", v.Seq, v.Source.Language)
		if v.Work != nil {
			detail += fmt.Sprintf(" · 实战阶段 %d", v.Work.Stage+1)
		}
		if v.Evidence != nil {
			detail += fmt.Sprintf(" · 用例 %d/%d", v.Evidence.Passed, v.Evidence.Total)
		}
		add(GrowthRow{Kind: "lab", ID: v.ID, Title: v.Source.Title, At: v.At, Detail: detail, Verified: v.Evidence != nil && v.Evidence.Status == "passed"}, v.Project, "", "")
	}
	// 同一版本内的同一单元才可以比较。跨版本增删或重排后，下标不能当作相同问题。
	library := map[string]LibraryEvent{}
	for _, e := range in.Library {
		if !e.Private() {
			library[e.ID] = e
		}
	}
	for _, e := range library {
		if e.Action != "recall" {
			continue
		}
		start := library[e.Parent]
		parent := library[start.Parent]
		if e.CheckParent(start) != nil || start.CheckParent(parent) != nil || parent.Content == nil || e.Position < 0 || e.Position >= len(parent.Content.Units) {
			continue
		}
		add(GrowthRow{Kind: "library", ID: e.ID, Title: parent.Content.Title + " · " + parent.Content.Units[e.Position].Prompt, At: e.At, Detail: fmt.Sprintf("复述自评 %d/4", e.Grade), Body: e.Answer}, fmt.Sprintf("%s/%d", parent.ID, e.Position), "", "")
	}
	words := map[string]string{}
	for _, e := range in.Language {
		if e.Kind == "word" {
			words[e.ID] = e.Word
		}
	}
	for _, e := range in.Language {
		if e.Answer == "" || words[e.Root] == "" {
			continue
		}
		label := map[string]string{"dictation": "听写", "shadow": "跟读", "writing": "写作", "dialogue": "对话"}[e.Kind]
		add(GrowthRow{Kind: "language", ID: e.ID, Title: words[e.Root], At: e.At, Detail: label, Body: e.Answer}, e.Root+"/"+e.Kind, "", "")
	}
	tasks := map[string]*ResearchTask{}
	for _, e := range in.Research {
		if e.Task != nil {
			tasks[e.ID] = e.Task
		}
	}
	for _, e := range in.Research {
		if e.Text == "" || tasks[e.Root] == nil {
			continue
		}
		add(GrowthRow{Kind: "research", ID: e.ID, Title: tasks[e.Root].Title, At: e.At, Detail: "研究记录", Body: e.Text}, e.Root+"/"+e.Kind, tasks[e.Root].Goal, "")
	}
	// 同秒并发按稳定操作号排序，不因设备、数据库返回顺序而交换首末两次成果。
	slices.SortFunc(out.Rows, func(a, b GrowthRow) int {
		return cmp.Or(cmp.Compare(b.At, a.At), cmp.Compare(b.ID, a.ID), cmp.Compare(b.Kind, a.Kind))
	})
	return out
}

// Select 接收闭区间与当前时区，返回由近到远的匹配活动或无效范围错误。失效筛选不退回全部历史，避免误删。
func (a GrowthArchive) Select(s GrowthScope, now time.Time) ([]GrowthRow, error) {
	from, err := time.ParseInLocation(time.DateOnly, s.From, now.Location())
	to, err2 := time.ParseInLocation(time.DateOnly, s.To, now.Location())
	if err != nil || err2 != nil || from.After(to) || from.Year() < 1970 || to.Year() > 9999 {
		return nil, errors.New("请核对成长档案起止日期")
	}
	rows := []GrowthRow{}
	for _, r := range a.Rows {
		if r.Date < s.From || r.Date > s.To || s.Kind != "" && s.Kind != r.Kind || s.Goal != "" && !r.goals[s.Goal] || s.Concept != "" && !r.concepts[s.Concept] || s.Key != "" && s.Key != r.Key {
			continue
		}
		rows = append(rows, r)
	}
	return rows, nil
}

// GrowthTopics 接收全部可见活动及知识点名称，返回至少两个不同题目通过验证的知识点。反复刷同一题不重复授予徽章。
func (a GrowthArchive) GrowthTopics() []string {
	verified := map[string]map[string]bool{}
	for _, r := range a.Rows {
		if !r.Verified || r.Group == "" {
			continue
		}
		for id := range r.concepts {
			if verified[id] == nil {
				verified[id] = map[string]bool{}
			}
			verified[id][r.Group] = true
		}
	}
	out := []string{}
	for id, groups := range verified {
		if len(groups) >= 2 {
			out = append(out, a.Concepts[id])
		}
	}
	slices.Sort(out)
	return out
}

// GrowthText 无参数，返回带文件名的版本正文。仅用于已授权的同项目比较，不运行代码，不读取外部路径，无错误。
func (v LabRevision) GrowthText() string {
	var code strings.Builder
	for _, file := range v.Source.Files {
		code.WriteString("—— " + file.Name + " ——\n" + file.Text + "\n")
	}
	return code.String()
}

// RemovalImpact 接收当前投影、已选活动及规划时钟，返回全部档案在移除前后的汇总。仅读取快照，无存储错误。
// 删除的是复测记录时，更早的错题可能重新变成待解决。须重新计算保留活动的状态，不能只扣减选中行。
func (in GrowthInput) RemovalImpact(current GrowthArchive, selected []GrowthRow, now time.Time) (GrowthTotals, GrowthTotals) {
	in.Hidden = maps.Clone(in.Hidden)
	if in.Hidden == nil {
		in.Hidden = map[string]bool{}
	}
	for _, row := range selected {
		in.Hidden[row.Key] = true
	}
	before, _ := GrowthStats(current.Rows, now)
	after, _ := GrowthStats(in.Archive(now).Rows, now)
	return before, after
}
