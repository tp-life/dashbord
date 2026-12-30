// 学习报告聚合固定统计范围、输入版本与可核对的结论。报告不能反向产生学习证据，不保存代码、答案、卡面或停点正文。
package domain

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// ReportScope 描述日历区间、单次专注或训练、单个路线阶段或完成的目标。只保存学习模块自己的稳定引用。
type ReportScope struct {
	Section string `json:"section,omitempty"`
	Kind    string `json:"kind"`
	Day     Day    `json:"day"`
	Session string `json:"session,omitempty"`
	Drill   string `json:"drill,omitempty"`
	Goal    string `json:"goal,omitempty"`
	Node    string `json:"node,omitempty"`
}

// ReportStats 保存原始分母。回忆、自评与未验证的代码不能并入独立通过次数。时长仅含有记录的工作段。
type ReportStats struct {
	Seconds   int64 `json:"seconds"`
	Sessions  int   `json:"sessions"`
	Finished  int   `json:"finished"`
	Attempts  int   `json:"attempts"`
	Passed    int   `json:"passed"`
	Weak      int   `json:"weak"`
	Pending   int   `json:"pending"`
	Recalls   int   `json:"recalls"`
	Forgotten int   `json:"forgotten"`
}

// ReportLine 是历史摘要。可选知识点与场景只用于重新核对当前访问权限，不保存来源地址和原始文字。
type ReportLine struct {
	Group   string `json:"group"`
	Text    string `json:"text"`
	Concept string `json:"concept,omitempty"`
	Scene   string `json:"scene,omitempty"`
}

// StudyReport 使用范围和统计版本计算稳定标识。重复生成同一份结果不会添加第二份历史，批注另行保存。
type StudyReport struct {
	ID       string       `json:"id"`
	Scope    ReportScope  `json:"scope"`
	Version  string       `json:"version"`
	Title    string       `json:"title"`
	Through  string       `json:"through"`
	Stats    ReportStats  `json:"stats"`
	Previous *ReportStats `json:"previous,omitempty"`
	Lines    []ReportLine `json:"lines"`
	Next     string       `json:"next"`
	Empty    bool         `json:"empty"`
}

// ReportInput 只在同一次计算中持有可用事实，不参与持久化。来源由调用方在一致快照中按授权过滤。
type ReportInput struct {
	Goals    []Projection
	Sessions []*Session
	Drills   DrillBoard
	Facts    TrainingFacts
	Evidence []Evidence
}

var reportNames = map[string]string{"session": "会话报告", "daily": "每日学习报告", "weekly": "每周学习报告", "monthly": "每月学习报告", "stage": "阶段报告", "goal": "目标完成报告"}

// ReportBounds 接收日历类型与当地日期，返回含当日的起始日、结束日开区间和上期起始日。非日历类型按日处理。
// 以自然日加减，不假定夏令时跨日只有 24 小时。周一作为一周开始。
func ReportBounds(kind string, date time.Time) (time.Time, time.Time, time.Time) {
	date = time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, date.Location())
	switch kind {
	case "weekly":
		start := date.AddDate(0, 0, -(int(date.Weekday())+6)%7)
		return start, start.AddDate(0, 0, 7), start.AddDate(0, 0, -7)
	case "monthly":
		start := date.AddDate(0, 0, 1-date.Day())
		return start, start.AddDate(0, 1, 0), start.AddDate(0, -1, 0)
	}
	return date, date.AddDate(0, 0, 1), date.AddDate(0, 0, -1)
}

// Validate 无参数，验证每类范围唯一且日期、标识可读，返回非法范围错误。历史引用缺失时仍允许恢复已保存的快照。
func (s ReportScope) Validate() error {
	if _, _, err := s.Day.Bounds(); err != nil {
		return err
	}
	if reportNames[s.Kind] == "" || len(s.Goal)+len(s.Drill)+len(s.Session)+len(s.Node)+len(s.Section) > 4096 {
		return errors.New("报告类型或范围无效")
	}
	if (s.Kind == "session") != (s.Session != "" || s.Drill != "") || s.Session != "" && s.Drill != "" || (s.Kind == "stage" || s.Kind == "goal") != (s.Goal != "") || (s.Kind == "stage") != (s.Node != "" || s.Section != "") || s.Section != "" && s.Node != "" {
		return errors.New("请选择匹配的会话、目标、阶段、章节或步骤")
	}
	return nil
}

// reportDigest 接收不含循环引用的报告值或事实摘要，返回稳定的内容键。参数只来自固定结构，均可编码为 JSON。
func reportDigest(v any) string {
	data, _ := json.Marshal(v)
	return stableKey("report-v1", string(data))
}

// reportID 无参数，返回去掉自身编号后的内容标识，无错误。时间截点由报告范围决定，不使用当前设备生成时钟。
func (r StudyReport) reportID() string { r.ID = ""; return reportDigest(r) }

// Validate 无参数，返回存储或传输中的结构、范围、版本错误。拒绝非法跳转和异常摘要，避免恢复出不可再导出的记录。
func (r StudyReport) Validate() error {
	if err := r.Scope.Validate(); err != nil {
		return err
	}
	if r.ID != r.reportID() || len(r.Version) != 64 || r.Title == "" || r.Next == "" || len(r.Lines) > 600 {
		return errors.New("报告内容与版本号不符")
	}
	if _, err := time.Parse(time.DateOnly, r.Through); err != nil || r.Through < r.Scope.Day.Date {
		return errors.New("报告截止日无效")
	}
	for _, line := range r.Lines {
		if line.Text == "" || len(line.Text) > 2048 || !slices.Contains([]string{"成果", "待处理", "能力变化", "目标进度", "验收与覆盖", "方法建议"}, line.Group) || (line.Concept == "") != (line.Scene == "") {
			return errors.New("报告条目或学习引用无效")
		}
	}
	return nil
}

// brief 接收展示文字与字符上限，返回单行摘要。截断按字符处理，避免损坏中文或拼接额外的 Markdown 行。
func brief(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) > limit {
		return string([]rune(text)[:limit]) + "…"
	}
	return text
}

// reportBuilder 仅在一次报告构建期间持有版本依据、筛选范围及中间计数，计算完成即释放。
type reportBuilder struct {
	members map[string]bool
	StudyReport
	input            ReportInput
	from, end, prior int64
	stamps           []string
	concepts         map[[2]string]string
	selected         map[string]bool
	omitted          int
}

// add 接收分组与简短说明，追加到快照，无返回值。控制报告最大长度，统计在截断前已经独立计算。
func (b *reportBuilder) add(group, text string) {
	if len(b.Lines) >= 560 {
		b.omitted++
		return
	}
	b.Lines = append(b.Lines, ReportLine{Group: group, Text: brief(text, 240)})
}

// stamp 接收影响当前报告的事实版本，无返回值。只将其摘要纳入版本标识，不复制原始文字或敏感材料。
func (b *reportBuilder) stamp(v any) { b.stamps = append(b.stamps, reportDigest(v)) }

// BuildReport 接收用户范围及服务端时刻，按自然日界和会话引用汇总，返回确定性报告或范围、时区、资料缺失错误。
func (in ReportInput) BuildReport(scope ReportScope, now time.Time) (StudyReport, error) {
	var zero StudyReport
	if err := scope.Validate(); err != nil {
		return zero, err
	}
	date, _, err := scope.Day.Bounds()
	if err != nil || date.After(now) {
		return zero, errors.New("不能生成未来的学习报告")
	}
	start, stop, prior := ReportBounds(scope.Kind, date)
	b := reportBuilder{input: in, concepts: map[[2]string]string{}, selected: map[string]bool{}, from: start.Unix(), end: min(stop.Unix(), now.Unix()+1), prior: prior.Unix()}
	b.Scope = scope
	b.Scope.Day.Date = start.Format(time.DateOnly)
	b.Title = reportNames[scope.Kind]
	b.Through = time.Unix(b.end-1, 0).In(start.Location()).Format(time.DateOnly)
	b.Lines = []ReportLine{}
	if scope.Kind == "weekly" || scope.Kind == "monthly" {
		b.Previous = &ReportStats{}
	}
	if scope.Goal != "" || scope.Kind == "session" {
		// 会话和阶段没有独立的用户起始日。以明确引用筛选，不能把同时段其他活动算作该会话的成果。
		b.from = 0
		b.end = now.Unix() + 1
		b.Scope.Day.Date = now.In(start.Location()).Format(time.DateOnly)
		b.Through = b.Scope.Day.Date
	}
	if err = b.resolveScope(); err != nil {
		return zero, err
	}
	// 历史报告还原截点前的复测链。只修改本轮局部副本，以免一次预览影响另一个区间。
	var history []Evidence
	for _, e := range in.Evidence {
		if e.At < b.end {
			history = append(history, e)
		}
	}
	b.input.Drills.Attempts = make(map[string]*Submission, len(in.Drills.Attempts))
	// 跨日复测按交卷时间判断反馈是否已经可用。历史报告不得使用截止时间之后才解锁的题目答案。
	for id, v := range in.Drills.Submitted(b.end - 1) {
		copy := *v
		b.input.Drills.Attempts[id] = &copy
	}
	b.input.Drills.ResolveReviews(history, time.Unix(b.end-1, 0))
	b.input.Facts.Drills = b.input.Drills.Attempts
	// 能力和验收结论优先占用明细空间，防止大量重复作答挤掉阶段覆盖说明。
	if scope.Kind != "session" {
		b.abilities()
	}
	b.focus()
	b.results()
	b.conclude()
	slices.Sort(b.stamps)
	b.Version = reportDigest(b.stamps)
	b.ID = b.reportID()
	return b.StudyReport, b.Validate()
}

// resolveScope 无参数，核对会话或目标并建立精确场景索引。完成目标须核对当前状态，不能从手动勾选推断独立能力。
func (b *reportBuilder) resolveScope() error {
	s := b.Scope
	if s.Session != "" {
		for _, v := range b.input.Sessions {
			if v.ID == s.Session {
				b.Title += " · " + brief(v.Task.Title, 64)
				b.Scope.Day = v.Day
				// 以原规划时区显示跨日专注。时段右端不包含在内，恰好到午夜的学习归在前一天。
				start, _, err := v.Day.Bounds()
				if err != nil {
					return err
				}
				last := max(v.Started, lastActivity(v)-1)
				b.Through = time.Unix(min(last, b.end-1), 0).In(start.Location()).Format(time.DateOnly)
				return nil
			}
		}
		return errors.New("未找到专注会话，请核对同步进度")
	}
	if s.Drill != "" {
		for _, v := range b.input.Drills.Sessions {
			if v.Head == s.Drill {
				if v.Current != nil {
					return errors.New("请先交卷再查看训练报告")
				}
				b.Title += " · " + brief(v.Set.Title, 64)
				// 训练分支最后一次编辑可能晚于交卷。按本分支可见的实际作答取首尾，避免每次打开旧报告生成新日期。
				start, _, err := s.Day.Bounds()
				if err != nil {
					return err
				}
				first, last := b.end, int64(0)
				for _, id := range v.Results {
					if a := b.input.Drills.Attempts[id]; a != nil && a.At < b.end {
						first, last = min(first, a.At), max(last, a.At)
						b.selected[id] = true
					}
				}
				if len(b.selected) == 0 {
					return errors.New("该训练尚无可用作答")
				}
				b.Scope.Day.Date = time.Unix(first, 0).In(start.Location()).Format(time.DateOnly)
				b.Through = time.Unix(last, 0).In(start.Location()).Format(time.DateOnly)
				if v.Set.Mode == "diagnose" {
					b.add("方法建议", "诊断只用于判断起点，不计独立通过和掌握度。")
				}
				return nil
			}
		}
		return errors.New("训练分支已经变化，请重新选择")
	}
	for _, p := range b.input.Goals {
		if p.Goal.Status == "trashed" || s.Goal != "" && p.ID != s.Goal {
			continue
		}
		if s.Goal != "" {
			if len(p.Conflicts) > 0 {
				return errors.New("请先处理目标路线冲突")
			}
			if s.Kind == "goal" && p.Goal.Status != "completed" {
				return errors.New("目标尚未完成，可先查看阶段报告")
			}
			b.Title += " · " + brief(p.Goal.Title, 60)
			b.stamp(p.Version)
		}
		scene := strings.TrimSpace(p.Goal.Subject)
		if utf8.RuneCountInString(scene) > 80 {
			scene = string([]rune(scene)[:80])
		}
		done := map[string]bool{}
		for _, v := range b.input.Sessions {
			if v.Task.Goal == p.ID && v.Task.Kind == "route" && v.Done && max(v.Started, lastActivity(v)-1) < b.end {
				done[v.Task.Ref] = true
			}
		}
		// 阶段与章节先解析为稳定节点集合。失效或空范围必须显式报错，禁止退化为整目标报告。
		if s.Section != "" {
			for _, part := range p.Goal.Sections() {
				if part.ID == s.Section {
					b.members = part.Members
					b.Title += " · " + brief(part.Title, 80)
					break
				}
			}
			if len(b.members) == 0 {
				return errors.New("所选阶段或章节为空或已移除，请重新选择")
			}
		} else if s.Node != "" {
			b.members = map[string]bool{s.Node: true}
		}
		total, completed, skipped := 0, 0, 0
		for _, n := range p.Goal.OrderedNodes() {
			if b.members != nil && !b.members[n.ID] {
				continue
			}
			total++
			if s.Node != "" {
				b.Title += " · " + brief(n.Title, 48)
			}
			if done[n.ID] {
				completed++
			} else if n.SkipReason != "" {
				// 跳过原因可能包含个人信息。仅统计免排数量，不写入报告或导出。
				skipped++
			}
			if n.ConceptID == "" {
				if s.Goal != "" {
					b.add("验收与覆盖", n.Title+" · 尚未关联知识点，缺少验收证据")
				}
				continue
			}
			key := [2]string{n.ConceptID, scene}
			if b.concepts[key] == "" {
				b.concepts[key] = brief(n.Concept, 64)
			}
		}
		if s.Goal != "" && total == 0 {
			return errors.New("路线步骤已移除，请重新选择")
		}
		if s.Goal != "" || b.Previous != nil && completed > 0 {
			b.add("目标进度", fmt.Sprintf("%s · 路线已完成 %d / %d 步", p.Goal.Title, completed, total))
			if skipped > 0 {
				b.add("目标进度", fmt.Sprintf("另有 %d 步已跳过，不计入完成或掌握", skipped))
			}
		}
		// 阶段报告只陈述所选步骤的覆盖，不把整条路线的验收条件计入局部。
		if s.Kind == "stage" {
			return nil
		}
		if s.Goal != "" {
			for _, line := range strings.Split(p.Goal.Criteria, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				state := "尚未确认"
				if slices.Contains(p.Goal.Accepted, line) {
					state = "本人确认，仍需核对独立证据"
				}
				b.add("验收与覆盖", "目标条件 · "+line+" · "+state)
			}
			return nil
		}
	}
	if s.Goal != "" {
		return errors.New("学习目标不可用或已移入回收站")
	}
	return nil
}

// focus 无参数，按会话引用和实际时段归并学习秒数，无返回值。跨日切段、休息扣除和多端重叠共用学习日算法。
func (b *reportBuilder) focus() {
	var current, previous []Span
	for _, v := range b.input.Sessions {
		if b.Scope.Drill != "" || b.Scope.Session != "" && b.Scope.Session != v.ID || b.Scope.Goal != "" && (v.Task.Goal != b.Scope.Goal || b.members != nil && ((v.Task.Kind != "route" && v.Task.Kind != "recall") || !b.members[v.Task.Ref])) {
			continue
		}
		if v.Started >= b.end {
			continue
		}
		// 上期和本期按相同规则切段。跨期会话在有专注时段的区间计入，完成只归属最后一个有效秒。
		last := max(v.Started, lastActivity(v)-1)
		if b.Previous != nil && v.Started < b.from && last >= b.prior {
			seconds, _ := measure(v.Spans, b.prior, b.from)
			if v.Started >= b.prior || seconds > 0 {
				previous = append(previous, v.Spans...)
				b.Previous.Sessions++
				if v.Done && last < b.from {
					b.Previous.Finished++
				}
			}
		}
		if last < b.from {
			continue
		}
		seconds, _ := measure(v.Spans, b.from, b.end)
		if v.Started < b.from && seconds == 0 {
			continue
		}
		current = append(current, v.Spans...)
		b.Stats.Sessions++
		group, state := "待处理", "可从上次停点继续"
		if v.Done && last < b.end {
			group, state = "成果", "已完成"
			b.Stats.Finished++
		}
		b.add(group, fmt.Sprintf("%s · %s · %d 分 %d 秒", v.Task.Title, state, seconds/60, seconds%60))
		b.stamp([]any{v.ID, seconds, state})
	}
	b.Stats.Seconds, _ = measure(current, b.from, b.end)
	if b.Previous != nil {
		b.Previous.Seconds, _ = measure(previous, b.prior, b.from)
	}
}

// period 接收发生秒数，返回本期或上期的统计槽，范围外返回空。使用左闭右开区间避免零点重复计数。
func (b *reportBuilder) period(at int64) *ReportStats {
	if at >= b.from && at < b.end {
		return &b.Stats
	}
	if at >= b.prior && at < b.from {
		return b.Previous
	}
	return nil
}

// results 无参数，按原提交去重统计训练、代码和卡片，返回值为空。训练关联证据仅决定资格，不再增加一次尝试。
func (b *reportBuilder) results() {
	type outcome struct {
		at                int64
		id, title, status string
		resolved          bool
		stamp             any
	}
	var rows []outcome
	// 跨日交卷时，按首次可核对结果的时刻归入日报、周报和月报，避免前一天未交、次日又漏计。
	// 单卷报告仍按实际回答时刻排序。分支共享同一次提交只按最早交卷时间结算一次。
	closed := b.input.Drills.completedAt(b.end - 1)
	for _, v := range b.input.Drills.Attempts {
		if b.Scope.Kind == "session" && !b.selected[v.ID] || b.Scope.Goal != "" && b.concepts[[2]string{v.Concept, v.Scene}] == "" {
			continue
		}
		if v.Diagnostic && b.Scope.Drill == "" {
			continue
		}
		at := closed[v.ID]
		if b.Scope.Kind == "session" {
			at = v.At
		}
		if b.period(at) == nil {
			continue
		}
		status := v.Status
		if v.Diagnostic {
			status = "diagnose"
		}
		label := "专项训练 · " + brief(v.Question.Prompt, 40)
		if v.Cause != "" {
			label += " · " + strings.Join(v.causeGroups(), "、")
		}
		rows = append(rows, outcome{at, v.ID, label, status, v.Resolved, []any{v.ID, status, v.causeVersions(), v.Resolution, v.ResolvedAt}})
	}
	if b.Scope.Kind != "session" && b.Scope.Goal == "" {
		var code []AttemptFact
		for _, v := range b.input.Facts.Code {
			if v.At < b.end {
				code = append(code, v)
			}
		}
		weak := map[string]bool{}
		for _, m := range Mistakes(code, b.end-1) {
			for _, row := range m.replayFailures() {
				weak[row.fact.ID] = row.resolution != ""
			}
		}
		for _, v := range code {
			if b.period(v.At) == nil {
				continue
			}
			status := "pending"
			title := "算法题 · " + brief(v.Slug, 60)
			closed := false
			if v.Independent() {
				status = "passed"
			} else if resolved, missed := weak[v.ID]; missed {
				// 每条历史使用自己的复测结果，避免同题再次失败把上期已通过的记录一并重开。
				status = "failed"
				closed = resolved
				if current := v.Assessment.CurrentCauses(); len(current.Kinds) > 0 {
					title += " · " + strings.Join(current.Kinds, "、")
				}
			}
			rows = append(rows, outcome{v.At, v.ID, title, status, closed, v})
		}
		for _, v := range b.input.Facts.Recall {
			if p := b.period(v.At); p != nil {
				p.Recalls++
				if v.Grade == "again" {
					p.Forgotten++
				}
				b.stamp(v)
			}
		}
	}
	// 按发生时间和来源编号排序；跨设备接收次序不影响同一报告的编号。比较两个记录并返回顺序，无错误。
	slices.SortFunc(rows, func(a, c outcome) int {
		return cmp.Or(cmp.Compare(c.at, a.at), cmp.Compare(a.id, c.id), cmp.Compare(a.title, c.title))
	})
	for _, v := range rows {
		p := b.period(v.at)
		b.stamp(v.stamp)
		if v.status == "diagnose" {
			b.add("成果", v.title+" · 已完成起点诊断作答")
			continue
		}
		p.Attempts++
		group, state := "待处理", "待复核或缺少验证"
		switch v.status {
		case "passed":
			p.Passed++
			group, state = "成果", "独立通过"
		case "failed", "assisted":
			p.Weak++
			state = "需独立复测"
			if v.resolved {
				group, state = "成果", "曾需补弱，已独立复测"
			}
		default:
			p.Pending++
		}
		if p == &b.Stats {
			b.add(group, v.title+" · "+state)
		}
	}
}

// abilities 无参数，逐场景重放期初、期末能力，生成覆盖说明和建议，无写入或返回值。只认有权限且未被撤销的来源。
// 复核可能晚于提交，比较两端时分别排除当时尚未发生的操作，不用今天的掌握等级倒填上月。
func (b *reportBuilder) abilities() {
	// 上期末尚未交卷的证据不能借本期末的反馈抬高上期等级。只构造一次索引，避免逐个知识点扫描所有试卷。
	previousFacts := b.input.Facts
	previousFacts.Drills = b.input.Drills.Submitted(b.from - 1)
	byID := map[string][]Evidence{}
	for _, e := range b.input.Evidence {
		if e.At < b.end {
			byID[e.Concept] = append(byID[e.Concept], e)
		}
	}
	keys := make([][2]string, 0, len(b.concepts))
	for key := range b.concepts {
		keys = append(keys, key)
	}
	// 比较知识点和场景，返回稳定顺序。不同设备遍历映射的次序不参与版本编号。
	slices.SortFunc(keys, func(a, c [2]string) int { return cmp.Or(cmp.Compare(a[0], c[0]), cmp.Compare(a[1], c[1])) })
	for _, k := range keys {
		rows := byID[k[0]]
		if len(rows) == 0 && b.Scope.Goal == "" {
			continue
		}
		var before []Evidence
		changed := false
		for _, v := range rows {
			if v.Scene != k[1] && !(v.Shared && v.Kind == "explain") {
				continue
			}
			// 前一天写入的作答证据可能今天才交卷。此时应列为本期能力变化，同时保留原始作答时间。
			if v.At >= b.from || (v.Kind == "quiz" || v.Kind == "retell") && previousFacts.Drills[v.Ref] == nil && b.input.Facts.Drills[v.Ref] != nil {
				changed = true
			}
			if v.At < b.from {
				before = append(before, v)
			}
		}
		if !changed && b.Scope.Goal == "" {
			continue
		}
		m := EvaluateMastery(rows, b.input.Facts, k[1], time.Unix(b.end-1, 0))
		count, passed := 0, 0
		var latestKind string
		var latest int64
		for _, v := range m.Cases {
			if slices.Contains([]string{"future", "missing", "withdrawn", "incomplete", "duplicate"}, v.Status) {
				continue
			}
			count++
			if v.Status == "passed" {
				passed++
				if v.At > latest {
					latest, latestKind = v.At, v.Entry.Kind
				}
			}
			b.stamp([]any{v.Entry.ID, v.Heads, v.Status, v.Verified, v.At})
		}
		if count == 0 && b.Scope.Goal == "" {
			continue
		}
		name := b.concepts[k] + " · " + k[1]
		text := fmt.Sprintf("%s · 独立通过 %d / %d 份证据 · 等级 %d", name, passed, count, m.Level)
		group := "验收与覆盖"
		if b.Scope.Goal == "" {
			old := EvaluateMastery(before, previousFacts, k[1], time.Unix(b.from-1, 0))
			text = fmt.Sprintf("%s · 等级 %d → %d · 累计独立通过 %d / %d 份证据", name, old.Level, m.Level, passed, count)
			group = "能力变化"
		} else if count == 0 {
			text = name + " · 尚无有效证据"
		} else if m.Level < 3 {
			text += " · 未验证独立应用"
		}
		// 阶段报告只列已通过证据的日期和类型。复核原文仍在证据页，经权限检查后才打开。
		if latest > 0 && b.Scope.Goal != "" {
			kinds := map[string]string{"project": "项目实践", "quiz": "专项训练", "retell": "复述", "explain": "讲解", "code": "算法作答", "recall": "卡片回忆"}
			start, _, _ := b.Scope.Day.Bounds()
			text += " · 最近通过 " + time.Unix(latest, 0).In(start.Location()).Format(time.DateOnly) + " " + kinds[latestKind]
		}
		if len(b.Lines) < 560 {
			b.Lines = append(b.Lines, ReportLine{Group: group, Text: brief(text, 240), Concept: k[0], Scene: k[1]})
		} else {
			b.omitted++
		}
		if n := m.Attention(); n.Priority != 0 {
			b.add("待处理", name+" · "+n.Reason)
		}
		if b.Scope.Goal != "" && b.Next == "" && m.Level < 5 {
			b.Next = name + " · " + m.Next
		}
	}
}

// conclude 无参数，汇总下一步与样本说明，不修改成绩。样本不足时只给次数，不以百分比推断能力提高。
func (b *reportBuilder) conclude() {
	p := b.Stats
	b.Empty = b.Scope.Goal == "" && p.Sessions == 0 && p.Recalls == 0 && p.Attempts == 0
	unresolved := false
	for _, v := range b.Lines {
		if v.Group == "待处理" {
			unresolved = true
		}
		if v.Group == "成果" || v.Group == "能力变化" {
			b.Empty = false
		}
	}
	if p.Recalls > 0 {
		b.add("成果", fmt.Sprintf("普通卡片复习 %d 次，忘记 %d 次，评分不计入独立作答。", p.Recalls, p.Forgotten))
	}
	if v := b.Previous; v != nil {
		if p.Attempts == 0 || v.Attempts == 0 {
			b.add("方法建议", "本期或上期缺少作答样本，暂时不能判断薄弱趋势。")
		} else {
			b.add("方法建议", fmt.Sprintf("需补弱作答占比 · 上期 %d / %d（%.1f%%）→ 本期 %d / %d（%.1f%%）。本期尚未结束时样本可能偏少。", v.Weak, v.Attempts, float64(v.Weak)*100/float64(v.Attempts), p.Weak, p.Attempts, float64(p.Weak)*100/float64(p.Attempts)))
		}
	}
	if b.Scope.Goal != "" {
		b.add("方法建议", "定期在新场景独立应用，优先复测超过 30 天未使用的知识点。完成记录不代表能力已达标。")
		if b.Next == "" {
			b.Next = "安排一次迁移练习，记录项目成果，再核对下一阶段的验收条件。"
		}
	}
	if b.Empty {
		b.Next = "所选范围内暂无可用的学习记录。请核对日期、时区与同步进度，或先完成一次练习。"
	} else if b.Next == "" {
		switch {
		case unresolved && p.Weak > 0:
			b.Next = "从未解决的作答中选一题，核对错因后独立复测。"
		case p.Pending > 0:
			b.Next = "先核对待评作答，补充运行验证或人工复核。"
		case p.Forgotten > 0:
			b.Next = "从复习队列重看遗忘的内容，再尝试闭卷回忆。"
		case p.Sessions > p.Finished:
			b.Next = "从未完成会话的停点继续，完成后记录验收结果。"
		case unresolved:
			b.Next = "核对尚未解决的证据或申诉，再决定下一步训练。"
		default:
			b.Next = "换一个应用场景，独立完成一次迁移练习。"
		}
	}
	if b.omitted > 0 {
		b.Lines = append(b.Lines, ReportLine{Group: "方法建议", Text: fmt.Sprintf("其余 %d 条明细已折叠，汇总包含全部样本。请缩小范围查看。", b.omitted)})
	}
}
