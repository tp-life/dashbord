// 通用训练聚合由固定版本题目、会话和作答修订组成。每次操作只追加一条事实，成绩与错题状态从事实重放。
package domain

import (
	"cmp"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// Exercise 是不可变试题内容。选择题答案用大写选项编号，填空可列多个等价答案，主观题参考文本不参与自动判分。
type Exercise struct {
	// 学科属于不可变题目版本，随练习事件同步、备份与导出。旧版留空不改变原始摘要；
	// 仅用于筛题，不能由分类推断作答场景、关联知识点或提升成绩。
	Subject string   `json:"subject,omitempty"`
	Kind    string   `json:"kind"`
	Prompt  string   `json:"prompt"`
	Options []string `json:"options,omitempty"`
	Key     string   `json:"key,omitempty"`
	Hint    string   `json:"hint,omitempty"`
	Reason  string   `json:"reason,omitempty"`
}

// DrillSet 固定开始时的题目版本和规则。知识点可空，未关联时保留原作答供日后选用。
type DrillSet struct {
	// 学科训练在开卷时固定证据要求和自评维度。旧会话没有这些字段，重放时不向历史追补评分。
	Rubric      []string `json:"rubric,omitempty"`
	Requirement string   `json:"requirement,omitempty"`
	Spot        bool     `json:"spot,omitempty"`
	Minutes     int      `json:"minutes,omitempty"`
	Retry       []string `json:"retry,omitempty"`
	Title       string   `json:"title"`
	Mode        string   `json:"mode"`
	Concept     string   `json:"concept,omitempty"`
	Scene       string   `json:"scene"`
	Items       []string `json:"items"`
}

// DrillCommand 是用户可以提交的操作。Base 指向所见版本，禁止客户端直接写入成绩、帮助级别或验证状态。
type DrillCommand struct {
	// 分项自评只随提交保存，不用于提升客观成绩。缺省允许旧设备和离线副本继续提交。
	Marks []int `json:"marks,omitempty"`
	// 可选方法编号沿用 hint 事件和操作号，旧版基础提示不带此字段，继续保持原始同步摘要。
	Guide      string     `json:"guide,omitempty"`
	More       []string   `json:"more,omitempty"`
	MergeHeads []string   `json:"merge_heads,omitempty"`
	Variation  *Variation `json:"variation,omitempty"`
	ID         string     `json:"id"`
	Base       string     `json:"base,omitempty"`
	Action     string     `json:"action"`
	Exercise   *Exercise  `json:"exercise,omitempty"`
	Set        *DrillSet  `json:"set,omitempty"`
	Answer     string     `json:"answer,omitempty"`
	Raw        string     `json:"raw,omitempty"`
	Unsure     bool       `json:"unsure,omitempty"`
	Cause      string     `json:"cause,omitempty"`
}

// DrillEvent 保存权威时间和逻辑次序。相同父项上不同来源的操作分别保留，重连不按设备时钟覆盖。
type DrillEvent struct {
	// 模板作者可见参考答案。服务器仅在实例化题目时写入此标志，首练不能据此提升独立掌握等级。
	FromTemplate bool `json:"from_template,omitempty"`
	DrillCommand
	// 仅由批量导入用例登记新增题和保护点，不接收客户端自报的归属。
	Imported  bool     `json:"imported,omitempty"`
	PackItems []string `json:"pack_items,omitempty"`
	// Previewed 由服务端记录本设备首次提交时已核对过答案。两端离线首练合并后仍各自受限。
	Previewed bool  `json:"previewed,omitempty"`
	At        int64 `json:"at"`
	Seq       int   `json:"seq"`
}

// Entity 无参数，返回同步与备份共用的实体名。题目、提交、错因与会话事件分别以操作号为键，无异常。
func (e DrillEvent) Entity() string {
	switch e.Action {
	case "exercise":
		return "exercise"
	case "submit":
		return "submission"
	case "cause":
		return "drill_cause"
	}
	return "drill"
}

// Subjective 无参数，判断是否必须使用人工解释量表，无异常。
func (q Exercise) Subjective() bool { return q.Kind == "short" || q.Kind == "teach" }

// answerOK 接收作答内容 a，返回格式是否合法。选择题只能引用题目内选项，多选以升序字母集合表示，无异常。
func (q Exercise) answerOK(a string) bool {
	if strings.TrimSpace(a) == "" || len(a) > 8192 {
		return false
	}
	switch q.Kind {
	case "single", "multi":
		if q.Kind == "single" && len(a) != 1 {
			return false
		}
		for i, c := range []byte(a) {
			if c < 'A' || int(c-'A') >= len(q.Options) || i > 0 && a[i-1] >= c {
				return false
			}
		}
	case "judge":
		return a == "对" || a == "错"
	}
	return true
}

// validate 无参数，校验可选学科、题型、选项及参考文本，返回格式错误。无答案、重复选项和不完整提示无法发布。
func (q Exercise) validate() error {
	if q.Subject != "" && !validLabels([]string{q.Subject}, 1, 40) {
		return errors.New("学科名称须为不超过 40 字的单行文字，首尾不能有空白")
	}
	if !slices.Contains([]string{"single", "multi", "judge", "blank", "short", "teach"}, q.Kind) || strings.TrimSpace(q.Prompt) == "" || len(q.Prompt) > 8192 || strings.TrimSpace(q.Hint) == "" || len(q.Hint) > 2048 || strings.TrimSpace(q.Reason) == "" || len(q.Reason) > 4096 || !q.answerOK(q.Key) {
		return errors.New("请检查题型、题面、提示、参考答案与依据")
	}
	if q.Kind == "single" || q.Kind == "multi" {
		if len(q.Options) < 2 || len(q.Options) > 8 {
			return errors.New("请选择 2 到 8 个选项")
		}
		seen := map[string]bool{}
		for _, v := range q.Options {
			if v == "" || strings.TrimSpace(v) != v || len(v) > 1024 || seen[v] {
				return errors.New("选项不能为空或重复")
			}
			seen[v] = true
		}
	} else if len(q.Options) > 0 {
		return errors.New("本题型不需要选项")
	}
	if q.Kind == "blank" {
		for _, key := range strings.Split(q.Key, "\n") {
			if strings.TrimSpace(key) == "" {
				return errors.New("等价答案中不能有空行")
			}
		}
	}
	return nil
}

// Validate 无参数，返回单条事件的字段或大小错误。同步可乱序，跨事件规则由完整重放另行检查。
func (e DrillEvent) Validate() error {
	if len(e.ID) != 36 || e.At <= 0 || e.Seq < 1 || e.Seq > 1000000 || e.Base == e.ID || e.Base != "" && len(e.Base) != 36 || len(e.Answer) > 8192 {
		return errors.New("训练操作号、版本、时间或回答长度无效")
	}
	if err := e.validatePack(); err != nil {
		return err
	}
	if e.Guide != "" && (e.Action != "hint" || guideStage(e.Guide) < 0) {
		return errors.New("只有提示操作可选择已知引导方法")
	}
	if e.FromTemplate && (e.Action != "exercise" || e.Base != "" || e.Variation != nil || e.Imported) {
		return errors.New("模板题只能作为独立首版")
	}
	if len(e.Marks) > 0 {
		if len(e.Marks) > 6 || e.Action != "submit" {
			return errors.New("分项自评只能随作答提交")
		}
		for _, mark := range e.Marks {
			if mark < 1 || mark > 4 {
				return errors.New("分项自评须为 1 至 4 分")
			}
		}
	}
	if e.Previewed && e.Action != "submit" {
		return errors.New("只有作答可以记录发布时的答案披露")
	}
	// 来源只在变式首版声明，后续修订继承原始关系，禁止把既有独立题改挂到新的错题。
	if v := e.Variation; v != nil && (e.Action != "exercise" || e.Base != "" || !v.valid() || v.Origin == e.ID || v.Head == e.ID) {
		return errors.New("请核对变式来源和独立首版参数")
	}
	// 保存、暂停或查看辅助时同时保留未提交的自评，恢复页面不能清除用户标记的不确定状态。
	if e.Raw != "" && NormalizeGrade(e.Raw) != e.Raw {
		return errors.New("未知的自评等级")
	}
	acceptsAnswer := slices.Contains([]string{"draft", "pause", "hint", "reveal", "submit"}, e.Action)
	if (e.Action == "exercise") != (e.Exercise != nil) || (e.Action == "start") != (e.Set != nil) || !acceptsAnswer && (e.Raw != "" || e.Unsure) || e.Action != "cause" && (e.Cause != "" || len(e.More) != 0 || len(e.MergeHeads) != 0) {
		return errors.New("训练操作字段不匹配")
	}
	if (e.Base == "") != (e.Seq == 1) {
		return errors.New("训练序号和上级记录不一致")
	}
	if e.Action != "exercise" && e.Action != "start" && e.Action != "pack" && e.Base == "" {
		return errors.New("缺少上一操作版本")
	}
	switch e.Action {
	case "pack", "pack_hide", "pack_restore":
		if e.Answer != "" {
			return errors.New("导入保护点不能携带作答")
		}
	case "exercise":
		if e.Answer != "" {
			return errors.New("出题不能同时作答")
		}
		return e.Exercise.validate()
	case "start":
		s := e.Set
		if !validLabels(s.Rubric, 6, 40) || utf8.RuneCountInString(s.Requirement) > 300 {
			return errors.New("评价维度或证据要求无效")
		}
		if s.Spot && s.Mode != "strict" {
			return errors.New("随机抽查只使用严格训练模式")
		}
		if s.Mode == "exam" && (s.Minutes < 1 || s.Minutes > 240) || s.Mode != "exam" && s.Minutes != 0 {
			return errors.New("限时考试时长应为 1 至 240 分钟")
		}
		if s.Mode == "retest" && len(s.Retry) != len(s.Items) || s.Mode != "retest" && len(s.Retry) > 0 {
			return errors.New("复测必须逐题关联原始作答")
		}
		for _, id := range s.Retry {
			if len(id) != 36 {
				return errors.New("复测来源标识无效")
			}
		}
		if e.Answer != "" || e.Base != "" || len(s.Items) < 1 || len(s.Items) > 50 || strings.TrimSpace(s.Title) == "" || utf8.RuneCountInString(s.Title) > 100 || len(s.Concept) > 128 || strings.TrimSpace(s.Scene) == "" || s.Scene != strings.TrimSpace(s.Scene) || utf8.RuneCountInString(s.Scene) > 80 || !slices.Contains([]string{"strict", "read", "diagnose", "retest", "exam"}, s.Mode) {
			return errors.New("请检查训练名称、场景、模式及题数（1–50）")
		}
		seen := map[string]bool{}
		for _, v := range s.Items {
			if len(v) != 36 || seen[v] {
				return errors.New("题目版本重复或无效")
			}
			seen[v] = true
		}
	case "submit":
		if NormalizeGrade(e.Raw) != e.Raw || strings.TrimSpace(e.Answer) == "" {
			return errors.New("请先作答并选择自评")
		}
	case "cause":
		if e.Answer != "" || !validKinds(e.Cause, e.More) || !validParents(e.ID, append([]string{e.Base}, e.MergeHeads...)) {
			return errors.New("请选择有效错因")
		}
	case "resume":
		if e.Answer != "" {
			return errors.New("恢复训练不能覆盖已保存的回答")
		}
	case "draft", "pause", "hint", "reveal":
	default:
		return errors.New("未知训练操作")
	}
	return nil
}

// ExerciseVersion 用根标识归集同一道题的版本。只在确认发布时增加版本，不修改运行中训练绑定的内容。
type ExerciseVersion struct {
	Variation *Variation `json:"variation,omitempty"`
	ID        string     `json:"id"`
	Root      string     `json:"root"`
	Version   int        `json:"version"`
	Exercise
}

// DrillState 表示一个可以独立接续的训练分支。用提交标识连接结果，分叉前的作答统计一次。
type DrillState struct {
	Guides       []DrillGuide     `json:"guides,omitempty"`
	GuideChoices []DrillGuide     `json:"guide_choices,omitempty"`
	Deadline     int64            `json:"deadline,omitempty"`
	Raw          string           `json:"raw,omitempty"`
	Unsure       bool             `json:"unsure,omitempty"`
	Session      string           `json:"session"`
	Head         string           `json:"head"`
	Set          *DrillSet        `json:"set"`
	At           int64            `json:"at"`
	Paused       bool             `json:"paused"`
	Answer       string           `json:"answer"`
	Help         int              `json:"help"`
	Current      *ExerciseVersion `json:"current,omitempty"`
	Results      []string         `json:"results"`
}

// Submission 保留自评、有效等级和辅助依据。待评题不假设正确，人工意见通过关联证据另行重放。
type Submission struct {
	// 仅在已交卷的反馈投影中填入。训练事件不保存这份可重建的核对结果。
	Check *ObjectiveCheck `json:"check,omitempty"`
	// 每次作答只展示当时的评价维度，模板后来改名、删项均不改变旧分数的含义。
	Rubric       []string     `json:"rubric,omitempty"`
	Marks        []int        `json:"marks,omitempty"`
	Guides       []DrillGuide `json:"guides,omitempty"`
	Attribution  Attribution  `json:"attribution"`
	CauseHistory []Cause      `json:"cause_history,omitempty"`
	Previewed    bool         `json:"previewed,omitempty"`
	Overtime     bool         `json:"overtime,omitempty"`
	RetryOf      string       `json:"retry_of,omitempty"`
	// 复测依据仅在已交卷的读取副本上生成。原始事件不保存通过结论，撤回或申诉可重新打开错题。
	Resolved   bool            `json:"resolved"`
	Resolution string          `json:"resolution,omitempty"`
	ResolvedAt int64           `json:"resolved_at,omitempty"`
	Diagnostic bool            `json:"diagnostic"`
	ID         string          `json:"id"`
	Session    string          `json:"session"`
	Concept    string          `json:"concept,omitempty"`
	Scene      string          `json:"scene"`
	At         int64           `json:"at"`
	Question   ExerciseVersion `json:"question"`
	Answer     string          `json:"answer"`
	Raw        string          `json:"raw"`
	Grade      string          `json:"grade"`
	Help       int             `json:"help"`
	Unsure     bool            `json:"unsure"`
	Status     string          `json:"status"`
	Retest     bool            `json:"retest"`
	Cause      string          `json:"cause,omitempty"`
	CauseHead  string          `json:"cause_head"`
}

// EvidenceKind 无参数，返回训练产生的记忆或理解证据类别，不授予应用成绩，无异常。
func (s Submission) EvidenceKind() string {
	if s.Question.Subjective() {
		return "retell"
	}
	return "quiz"
}

// score 无参数，从原始选择和全部已知辅助计算等级，无返回值或存储错误。判错优先于自评，提示和答案分别限制上限。
func (s *Submission) score() {
	q := s.Question
	s.Grade = CapGrade(s.Raw, s.Help, s.Help == 2)
	if (s.Unsure || s.Overtime) && (s.Grade == "good" || s.Grade == "easy") {
		s.Grade = "hard"
	}
	s.Status = "pending"
	if !q.Subjective() {
		ok, _ := q.matchAnswer(s.Answer)
		if !ok {
			s.Status = "failed"
			s.Grade = "again"
			return
		}
		s.Status = "passed"
	}
	if s.Help > 0 || s.Unsure || s.Overtime {
		s.Status = "assisted"
	}
}

// CapGrade 接收四档自评、使用提示次数及是否看过答案，返回有效等级。旧值先按既有评分规则规范化，无异常。
func CapGrade(grade string, hints int, revealed bool) string {
	g := NormalizeGrade(grade)
	if revealed {
		return "again"
	}
	if hints > 0 && (g == "good" || g == "easy") {
		return "hard"
	}
	return g
}

// DrillBoard 是只读训练投影。未到达的父操作不阻塞其他会话，恢复归档时必须全部完整。
type DrillBoard struct {
	Packs         []PackHistory          `json:"packs,omitempty"`
	Catalog       []ExerciseVersion      `json:"catalog"`
	Sessions      []DrillState           `json:"sessions"`
	Attempts      map[string]*Submission `json:"attempts"`
	Incomplete    bool                   `json:"incomplete"`
	Events        map[string]DrillEvent  `json:"-"`
	hiddenImports map[string]bool
	heads         map[string]bool
}

// Next 接收预期父项上的操作 cmd 与服务端秒数 at，返回新记录或并发、格式和流程错误。旧页面不允许覆盖已有分支。
func (b DrillBoard) Next(cmd DrillCommand, at int64) (DrillEvent, error) {
	e := DrillEvent{DrillCommand: cmd, At: at, Seq: 1}
	// 撤销只限制新选题。已建立的会话和明确关联旧作答的复测仍须能读取原版本。
	if cmd.Set != nil && cmd.Set.Mode != "retest" && !cmd.Set.Spot {
		for _, id := range cmd.Set.Items {
			if b.hiddenImports[id] {
				return e, errors.New("此题所在的导入批次已撤销，请恢复后再组卷")
			}
		}
	}
	if err := b.checkPackChange(cmd); err != nil {
		return e, err
	}
	if e.Action == "cause" {
		found := false
		// 只有已交卷的正式作答进入错题本，诊断和仍可续作的分支不能提前生成归因记录。
		for _, s := range b.Submitted(at) {
			if !s.Diagnostic && s.CauseHead == e.Base && slices.Equal(s.causeVersions()[1:], e.MergeHeads) {
				found = true
				break
			}
		}
		if !found {
			return e, errors.New("错因已更新，请重新核对")
		}
	}
	if e.Base != "" {
		parent, ok := b.Events[e.Base]
		if !ok || !b.heads[e.Base] && e.Action != "cause" {
			return e, errors.New("此版本已变化，请核对最新进度，原输入仍保留")
		}
		e.Seq = parent.Seq + 1
	}
	if err := e.Validate(); err != nil {
		return e, err
	}
	if cmd.Variation != nil {
		if err := b.CheckVariation(*cmd.Variation, *cmd.Exercise, time.Unix(at, 0)); err != nil {
			return e, err
		}
	}
	// 每端按提交时可见的历史独立判断，披露事实写在事件上，不由客户端传入。
	// 即使另一端稍后补传更早的练习，本端已经标记的首练也不能被升级为独立成绩。
	if cmd.Action == "submit" {
		for _, session := range b.Sessions {
			if session.Head != cmd.Base || session.Current == nil || (session.Current.Variation == nil && !b.Events[session.Current.ID].FromTemplate) || session.Set.Mode == "diagnose" {
				continue
			}
			e.Previewed = true
			for _, a := range b.Attempts {
				if a.Question.ID == session.Current.ID && !a.Diagnostic {
					e.Previewed = false
					break
				}
			}
			break
		}
	}
	all := make([]DrillEvent, 0, len(b.Events)+1)
	for _, v := range b.Events {
		all = append(all, v)
	}
	all = append(all, e)
	if cmd.Set != nil {
		for i, id := range cmd.Set.Retry {
			prior := b.Attempts[id]
			if prior == nil || prior.Question.ID != cmd.Set.Items[i] {
				return e, errors.New("请核对复测题目和原始版本")
			}
		}
		for _, id := range cmd.Set.Items {
			if b.Events[id].Exercise == nil {
				return e, errors.New("缺少选定的题目版本")
			}
		}
	}
	if _, err := ReplayDrills(all); err != nil {
		return e, err
	}
	return e, nil
}

// ReplayDrills 接收无序事件集合，按逻辑次序重建所有分支。返回可显示的最新版本和作答集合，伪造的流程或重复操作号返回错误。
func ReplayDrills(input []DrillEvent) (DrillBoard, error) {
	b := DrillBoard{Catalog: []ExerciseVersion{}, Sessions: []DrillState{}, Attempts: map[string]*Submission{}, Events: map[string]DrillEvent{}, heads: map[string]bool{}}
	items := map[string]ExerciseVersion{}
	states := map[string]DrillState{}
	causes := map[string]string{}
	aids := map[[2]string]int{}
	methods := map[[2]string]map[string]bool{}
	rows := slices.Clone(input)
	// 同序事件按操作号排列，确保云端顺序与本地插入顺序都不会改变分支和归因展示。
	slices.SortFunc(rows, func(a, c DrillEvent) int {
		if (a.Exercise != nil) != (c.Exercise != nil) {
			if a.Exercise != nil {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(a.Seq, c.Seq), cmp.Compare(a.ID, c.ID))
	})
events:
	for _, e := range rows {
		if err := e.Validate(); err != nil {
			return b, err
		}
		if _, ok := b.Events[e.ID]; ok {
			return b, errors.New("重复训练操作")
		}
		if e.Base != "" {
			parent, ok := b.Events[e.Base]
			if !ok {
				b.Incomplete = true
				continue
			}
			if e.Seq != parent.Seq+1 {
				return b, errors.New("训练修订次序错误")
			}
			if e.Action != "cause" {
				delete(b.heads, e.Base)
			}
		} else if e.Seq != 1 {
			return b, errors.New("首版序号错误")
		}
		switch e.Action {
		case "pack", "pack_hide", "pack_restore":
			// 先收齐所有题目修订和批次，再计算可见性，避免乱序到达误删后续版本。
		case "exercise":
			root := e.ID
			variation := e.Variation
			if e.Base != "" {
				q, ok := items[e.Base]
				if !ok {
					return b, errors.New("题目必须从原题修订")
				}
				root, variation = q.Root, q.Variation
			}
			items[e.ID] = ExerciseVersion{ID: e.ID, Root: root, Version: e.Seq, Exercise: *e.Exercise, Variation: variation}
		case "cause":
			id := causes[e.Base]
			if id == "" {
				id = e.Base
			}
			s := b.Attempts[id]
			if s == nil {
				return b, errors.New("请从已提交的训练记录归因")
			}
			// 多端可以并发修订同一作答。合并操作必须引用同一次作答的所有已见分支，乱序缺项先等待下一轮同步。
			for _, other := range e.MergeHeads {
				if _, ok := b.Events[other]; !ok {
					b.Incomplete = true
					continue events
				}
				if causes[other] != id {
					return b, errors.New("不能合并其他作答的错因")
				}
			}
			s.CauseHistory = append(s.CauseHistory, Cause{ID: e.ID, Seq: e.Seq, Kind: e.Cause, More: e.More, Parents: append([]string{e.Base}, e.MergeHeads...)})
			causes[e.ID] = id
		case "start":
			// 先处理题目版本，再检查开场引用。缺题时整条分支暂不参与成绩，其他训练仍可继续。
			for _, id := range e.Set.Items {
				if _, ok := items[id]; !ok {
					b.Incomplete = true
					continue events
				}
			}
			// 限时模式按开始时的绝对秒数计算。暂停、设备切换和服务重启均不能延长截止时刻。
			var deadline int64
			if e.Set.Mode == "exam" {
				deadline = e.At + int64(e.Set.Minutes)*60
			}
			states[e.ID] = DrillState{Deadline: deadline, Session: e.ID, Head: e.ID, Set: e.Set, At: e.At, Results: []string{}}
		default:
			s, ok := states[e.Base]
			if !ok || len(s.Results) == len(s.Set.Items) || s.Paused != (e.Action == "resume") {
				return b, errors.New("请检查训练是否已暂停或已完成")
			}
			version := s.Set.Items[len(s.Results)]
			key := [2]string{s.Session, version}
			if e.Action != "resume" {
				s.Answer, s.Raw, s.Unsure = e.Answer, e.Raw, e.Unsure
			}
			s.Head = e.ID
			s.At = e.At
			s.Paused = e.Action == "pause"
			switch e.Action {
			case "hint", "reveal":
				if s.Set.Mode == "diagnose" || s.Set.Mode == "exam" {
					return b, errors.New("诊断和限时考试不提供辅助")
				}
				if s.Set.Mode != "read" && (!items[version].answerOK(s.Answer) || e.Action == "reveal" && s.Help == 0) {
					return b, errors.New("请先尝试，再查看提示，最后查看答案")
				}
				if e.Action == "hint" {
					// 引导阶段必须沿本分支推进，不能借另一端的提示记录跳过本人尝试。评分仍按同场同题全部分支收紧。
					if e.Guide != "" {
						if err := s.addGuide(e.Guide, items[version]); err != nil {
							return b, err
						}
						if methods[key] == nil {
							methods[key] = map[string]bool{}
						}
						methods[key][e.Guide] = true
					}
					s.Help = max(s.Help, 1)
				} else {
					s.Help = 2
				}
				aids[key] = max(aids[key], s.Help)
			case "submit":
				if len(e.Marks) > 0 && len(e.Marks) != len(s.Set.Rubric) {
					return b, errors.New("自评项与开卷时的评价维度不匹配")
				}
				// 截止后保留原答和参考解析，超时或设备时间倒退不能作为独立完成证据。
				overtime := s.Deadline > 0 && (e.At > s.Deadline || e.At < b.Events[s.Session].At)
				b.Attempts[e.ID] = &Submission{Rubric: s.Set.Rubric, Marks: e.Marks, Overtime: overtime, ID: e.ID, Session: s.Session, Diagnostic: s.Set.Mode == "diagnose", Concept: s.Set.Concept, Scene: s.Set.Scene, At: e.At, Answer: s.Answer, Raw: e.Raw, Unsure: e.Unsure, Help: s.Help, Retest: s.Set.Mode == "retest", CauseHead: e.ID, Question: ExerciseVersion{ID: version}}
				if s.Set.Mode == "retest" {
					b.Attempts[e.ID].RetryOf = s.Set.Retry[len(s.Results)]
				}
				s.Results = append(slices.Clone(s.Results), e.ID)
				s.Answer, s.Raw, s.Unsure = "", "", false
				s.Help = 0
				s.Guides = nil
			}
			states[e.ID] = s
		}
		b.Events[e.ID] = e
		b.heads[e.ID] = true
	}
	// 一台设备看答案，另一台设备仍在同场同题作答时，合入后收紧该题全部分支的独立资格，不能绕过辅助上限。
	for id, s := range b.Attempts {
		q, ok := items[s.Question.ID]
		if !ok {
			delete(b.Attempts, id)
			b.Incomplete = true
			continue
		}
		if !q.answerOK(s.Answer) {
			return b, errors.New("回答不符合题目选项或格式")
		}
		// 所有分支完成后一次性计算，保留旧单选字段供历史页面读取，不用最后到达的分类覆盖并发更正。
		s.Attribution = projectCauses(s.CauseHistory)
		if len(s.Attribution.Heads) == 0 {
			s.Attribution.Heads = []string{id}
		}
		s.CauseHead, s.Cause = s.Attribution.Heads[0], s.Attribution.primary()
		s.Question = q
		key := [2]string{s.Session, q.ID}
		s.Help = max(s.Help, aids[key])
		// 并发分支可能选择了不同方法，按阶段和固定顺序保留并集，重复请求不会多计一次成绩。
		if used := methods[key]; len(used) > 0 {
			for _, group := range guideBank {
				for _, g := range group {
					if used[g.Code] {
						s.Guides = append(s.Guides, guideFor(q.Kind, g))
					}
				}
			}
		}
		if b.Events[id].Previewed {
			if (q.Variation == nil && !b.Events[q.ID].FromTemplate) || s.Diagnostic {
				return b, errors.New("首练披露与题目类型不符")
			}
			s.Previewed = true
			s.Help = 2
		}
		s.score()
	}
	hidden, err := b.projectPacks(rows)
	b.hiddenImports = hidden
	if err != nil {
		return b, err
	}
	for _, e := range rows {
		if !b.heads[e.ID] || hidden[e.ID] {
			continue
		}
		if q, ok := items[e.ID]; ok {
			q.Hint, q.Key, q.Reason = "", "", ""
			b.Catalog = append(b.Catalog, q)
		}
		s, ok := states[e.ID]
		if !ok {
			continue
		}
		// 复测依赖可能在另一个同步批次。只有同一版本的原始作答才能用于解除错题。
		for i, id := range s.Set.Retry {
			prior := b.Attempts[id]
			if prior == nil || prior.Session == s.Session || prior.Question.ID != s.Set.Items[i] {
				b.Incomplete = true
			}
		}
		if len(s.Results) < len(s.Set.Items) {
			q := items[s.Set.Items[len(s.Results)]]
			if s.Help == 0 {
				q.Hint = ""
			}
			if s.Help < 2 {
				q.Key = ""
				q.Reason = ""
			}
			s.Current = &q
			s.GuideChoices = s.guideChoices()
		}
		b.Sessions = append(b.Sessions, s)
	}
	if err := b.checkVariationLinks(items, causes); err != nil {
		return b, err
	}
	// 按最近操作倒序展示，使用头标识打破同秒平局，保证两台设备显示相同列表。
	slices.SortFunc(b.Sessions, func(a, c DrillState) int { return cmp.Or(cmp.Compare(c.At, a.At), cmp.Compare(c.Head, a.Head)) })
	return b, nil
}

// ResolveReviews 接收证据修订 history 和评估时间 now，就地更新作答展示状态，无返回值或外部错误。
// 此操作只用于读取副本。撤回后不保留原先的通过标记，未关联主观题可在日后补交复核。
func (b DrillBoard) ResolveReviews(history []Evidence, now time.Time) {
	// 复核意见、辅助披露和交卷分支都会变化。重复求值时先去掉上次投影，避免撤回后留下过期的通过结论。
	for _, s := range b.Attempts {
		s.Resolved, s.Resolution, s.ResolvedAt = false, "", 0
		if start := b.Events[s.Session].Set; start != nil {
			s.Concept, s.Scene = start.Concept, start.Scene
			s.score()
		}
	}
	facts := TrainingFacts{Drills: b.Attempts}
	verified := map[string]int64{}
	for _, c := range EvidenceCases(history) {
		if (c.Entry.Kind != "quiz" && c.Entry.Kind != "retell") || c.Status == "withdrawn" || !facts.Available(c.Entry) {
			continue
		}
		s := b.Attempts[c.Entry.Ref]
		if s.Concept == "" {
			s.Concept = c.Entry.Concept
			s.Scene = c.Entry.Scene
		}
		if c.Entry.Kind == "retell" {
			result := facts.resolve(c, now.Unix())
			s.Status = result.Status
			verified[s.ID] = result.Verified
		}
	}
	for _, s := range b.Attempts {
		if s.At > now.Unix() {
			s.Status = "future"
		}
	}
	b.resolveRetests(verified, now.Unix())
}

// DrillWeakness 描述同一知识点、场景、试题版本与用户确认错因下的失败。历史只保存标识，避免重复返回回答正文。
type DrillWeakness struct {
	Cause   string   `json:"cause"`
	State   string   `json:"state"`
	First   int64    `json:"first"`
	Last    int64    `json:"last"`
	Sample  string   `json:"sample"`
	History []string `json:"history"`
}

// Weaknesses 无参数，根据已解析量表的投影归集弱项并返回最近优先的列表，无外部错误。
// 复测只关闭实际引用的失败链。同一组有多次独立失败时，不能借另一个分支的通过清除尚未复测的记录。
func (b DrillBoard) Weaknesses() []DrillWeakness {
	finished, active := b.retryProgress()
	groups := map[[4]string][]*Submission{}
	for _, s := range b.Attempts {
		if !finished[s.ID] || s.Diagnostic || s.Status != "failed" && s.Status != "assisted" {
			continue
		}
		// 同次失败按不同教学目标分别检索，历史仍引用同一作答，复测通过后所有相关分类同时刷新。
		for _, kind := range s.causeGroups() {
			k := [4]string{s.Concept, s.Scene, s.Question.ID, kind}
			groups[k] = append(groups[k], s)
		}
	}
	out := []DrillWeakness{}
	for key, rows := range groups {
		// 比较同组失败记录，同秒时以稳定操作号排序，保证不同设备统计和展示一致。
		slices.SortFunc(rows, func(a, c *Submission) int { return cmp.Or(cmp.Compare(c.At, a.At), cmp.Compare(c.ID, a.ID)) })
		w := DrillWeakness{Cause: key[3], State: "已解决", Last: rows[0].At, First: rows[len(rows)-1].At}
		for _, s := range rows {
			w.History = append(w.History, s.ID)
			if s.Resolved || w.Sample != "" {
				continue
			}
			w.Sample = s.ID
			switch {
			case active[s.ID]:
				w.State = "补弱中"
			case w.Cause == "":
				w.State = "待分析"
			default:
				w.State = "待独立复测"
			}
		}
		if w.Sample == "" {
			w.Sample = rows[0].ID
		}
		out = append(out, w)
	}
	// 比较分组最新时间与代表记录标识，消除映射遍历顺序对组卷顺序的影响。
	slices.SortFunc(out, func(a, c DrillWeakness) int {
		return cmp.Or(cmp.Compare(c.Last, a.Last), cmp.Compare(c.Sample, a.Sample), cmp.Compare(a.Cause, c.Cause))
	})
	return out
}
