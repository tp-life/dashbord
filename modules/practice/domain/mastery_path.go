// 掌握度解释只指向本次重放采信的根记录。复核、撤销、迟到作答发生后重新定位，不单独保存历史等级或证据副本。
package domain

// masteryPath 记录各条件最早满足时的原提交号。这里只保存标识和原始时间，避免反转展示列表后指针误指其他证据。
type masteryPath struct {
	activity     string
	explanation  string
	code         string
	firstSlug    string
	firstAt      int64
	variation    string
	fluentAt     int64
	project      string
	earlyProject bool
	notFirst     bool
	sameDay      bool
}

// MasteryStep 表示某一级当前能否成立。未满足时仍可定位已有的前置证据，缺口随新事实实时变化。
type MasteryStep struct {
	Level   int      `json:"level"`
	Earned  bool     `json:"earned"`
	Reason  string   `json:"reason"`
	Roots   []string `json:"roots"`
	Missing []string `json:"missing"`
}

// masteryReasons 是等级摘要和逐级解释共用的判据。L3 允许先取得应用证据，不会自动补齐 L2。
var masteryReasons = [...]string{
	"已有学习活动",
	"独立讲解通过四项人工复核",
	"无辅助完成题目并通过题面用例",
	"跨日独立完成不同题目，首次尝试通过陌生变式",
	"已验证理解，熟练后提交的项目与方案取舍通过六项人工复核",
}

// accept 接收已去重且时间有效的证据 c 和来源索引 facts。按原始发生时间从早到晚调用，无返回值。
// 同题的首次作答只能有一份，因此合格陌生变式之前最早通过的题一定与其不同。只记第一份可复现的配对，避免依赖映射遍历顺序。
func (p *masteryPath) accept(c EvidenceCase, facts TrainingFacts) {
	if p.activity == "" {
		p.activity = c.Entry.ID
	}
	if c.Status != "passed" {
		return
	}
	switch c.Entry.Kind {
	case "explain", "retell":
		if p.explanation == "" {
			p.explanation = c.Entry.ID
		}
	case "code":
		if p.code == "" {
			p.code, p.firstSlug, p.firstAt = c.Entry.ID, c.Slug, c.At
			return
		}
		if !c.Entry.Novel || p.variation != "" {
			return
		}
		switch {
		case facts.First[c.Slug] != c.Entry.Ref || c.Slug == p.firstSlug:
			p.notFirst = true
		case c.At/86400 <= p.firstAt/86400:
			// 使用 UTC 日期而非两台设备的本地日界，避免旅行或修改时区改变等级。
			p.sameDay = true
		default:
			p.variation, p.fluentAt = c.Entry.ID, c.At
		}
	case "project":
		// 提交时间必须严格晚于熟练证据。旧项目晚些时候才复核通过，也不能据此认定在熟练后完成了迁移。
		if p.variation == "" || c.At <= p.fluentAt {
			p.earlyProject = true
		} else if p.project == "" {
			p.project = c.Entry.ID
		}
	}
}

// earned 无参数，返回五个独立条件的判定。复用同一份判断计算最高等级和逐级依据，避免展示层反推低等级，无错误。
func (p masteryPath) earned() [5]bool {
	return [5]bool{p.activity != "", p.explanation != "", p.code != "", p.variation != "", p.variation != "" && p.project != "" && p.explanation != ""}
}

// Steps 无参数，返回当前场景从接触到精通的依据及缺口。仅在查看掌握度详情时展开，不向首页或统计报告复制原文，无外部错误。
func (m Mastery) Steps() []MasteryStep {
	p := m.path
	out := make([]MasteryStep, 5)
	for i, earned := range p.earned() {
		out[i] = MasteryStep{Level: i + 1, Earned: earned, Reason: masteryReasons[i], Roots: []string{}, Missing: []string{}}
	}
	// require 接收等级、已满足的根记录号与缺失时的说明。不得把未通过的例子作为支撑证据。
	require := func(level int, root, gap string) {
		step := &out[level-1]
		if root != "" {
			step.Roots = append(step.Roots, root)
		} else {
			step.Missing = append(step.Missing, gap)
		}
	}
	explain := "独立讲解并通过原理、完整性、边界和表达复核"
	apply := "关联一次未用提示或答案、通过题面用例的独立作答"
	variation := "另一天首次作答不同的陌生变式，独立通过后关联并确认陌生性"
	switch {
	case p.sameDay:
		variation = "已有陌生变式与首次通过在同一 UTC 日，需另一天通过新的陌生变式"
	case p.notFirst:
		variation = "关联的变式已有更早作答，需换一道首次尝试的陌生题"
	}
	project := "达到熟练后提交实际项目及方案取舍，通过六项复核"
	if p.earlyProject {
		project = "已有项目提交时间未晚于熟练证据，需在熟练后提交新的项目实践"
	}
	require(1, p.activity, "记录一次阅读或关联学习活动")
	require(2, p.explanation, explain)
	require(3, p.code, apply)
	for _, level := range []int{4, 5} {
		require(level, p.code, apply)
		require(level, p.variation, variation)
	}
	require(5, p.explanation, explain)
	require(5, p.project, project)
	return out
}
