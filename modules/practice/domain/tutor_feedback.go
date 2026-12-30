// 错因与主观点评是本次交流的候选意见。模型没有修改正式分类、评分或掌握度的权限。
package domain

import (
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

// TutorSource 是本人选中的原作答、证据、资料定位、路线步骤或复盘薄弱项。只在本机核对，标识和分支头不会附加到模型提示。
type TutorSource struct {
	// GoalNode 指向当前目标版本中单个步骤的稳定编号，不能据此扩展到其他步骤或历史记录。
	GoalNode string `json:"goal_node,omitempty"`
	// SelfTopic 表示本人明确选择手填薄弱项。即便无模型生成标签也可复盘，不能用未选择的零序号默认为自填。
	SelfTopic bool `json:"self_topic,omitempty"`
	// WeakPoint 是已完成复盘的标签序号，仅用于本次核对。其他用途不得携带。
	WeakPoint int           `json:"weak_point,omitempty"`
	Reading   *ReadingLines `json:"reading,omitempty"`
	Kind      string        `json:"kind"`
	ID        string        `json:"id"`
	Heads     []string      `json:"heads"`
}

// BoundCoach 无参数，返回是否按本人选中的单个不可变记录限定辅导范围，无外部错误。
func (s TutorSource) BoundCoach() bool {
	return s.Kind == "lab" || s.Kind == "english"
}

// TutorFeedback 将建议与正式量表分开，不接受复核人、确认标记和写入命令。错因可提供多个独立假设。
type TutorFeedback struct {
	Causes []string     `json:"causes,omitempty"`
	Basis  string       `json:"basis"`
	Doubt  string       `json:"doubt"`
	Next   string       `json:"next"`
	Points []TutorPoint `json:"points,omitempty"`
}

// TutorPoint 按固定维度列出参考结论及五项反馈。结论使用文字枚举，避免缺失字段被当作零分。
type TutorPoint struct {
	Feedback
	Dimension string `json:"dimension"`
	Verdict   string `json:"verdict"`
}

var tutorDimensions = []string{"原理", "完整性", "边界", "表达", "性能", "可行性"}

// feedbackInstruction 接收已选用途和本次请求，返回受限的输出格式或来源不匹配错误。单项点评不能混用记忆、目标或上轮引文。
func (in TutorInput) feedbackInstruction() (string, error) {
	src := in.Source
	if src == nil || len(src.ID) != 36 || len(src.Heads) > 64 || in.Mode != "" || in.Goal != "" || in.Previous != "" || in.Access != "" || len(in.Memories) != 0 {
		return "", errors.New("请单独选择一次作答或一份证据")
	}
	common := "仅依据学生选中的文字给出待核对意见。basis 必须逐字引用输入中连续的一小段，doubt 必须指出不确定性和缺失信息，材料不足时建议补充验证，不能编造实际行为。"
	if in.Purpose == "cause" && (src.Kind == "algorithm" || src.Kind == "drill") {
		return common + `输出 {"causes":["边界"],"basis":"原文","doubt":"可能原因及局限","next":"可独立验证的复测方法"}。列出零至三个互不重复的可能错因，限概念、遗忘、思路、边界、实现、性能、粗心、表达。不能确定时给空列表。`, nil
	}
	if in.Purpose == "critique" && slices.Contains([]string{"short", "teach", "retell", "explain"}, src.Kind) || in.Purpose == "project_review" && src.Kind == "project" {
		return common + "按顺序逐项评价" + strings.Join(tutorDimensions[:rubricSize(src.Kind)], "、") + `。verdict 只能为遗漏、部分正确、通过、材料不足。输出 {"basis":"原文","doubt":"局限","next":"复核步骤","points":[{"dimension":"原理","verdict":"材料不足","strength":"正确处","gap":"遗漏或限制","question":"追问","answer":"参考回答","next":"下一步"}]}，每项均需填写。不能冒充人工复核。`, nil
	}
	return "", errors.New("该资料与点评用途不匹配")
}

// Valid 接收用途和实际发送的资料，返回建议是否可以展示，无错误。只有原文能作为引用，维度缺失、顺序错误或夹带其他用途的结果整体丢弃。
func (v TutorFeedback) Valid(purpose, text string) bool {
	// complete 接收若干反馈字段，返回是否均非空且长度适合核对，无副作用。
	complete := func(fields ...string) bool {
		for _, s := range fields {
			if strings.TrimSpace(s) == "" || utf8.RuneCountInString(s) > 500 {
				return false
			}
		}
		return true
	}
	if !complete(v.Basis, v.Doubt, v.Next) || !strings.Contains(text, v.Basis) {
		return false
	}
	if purpose == "cause" {
		if v.Causes == nil || len(v.Causes) > 3 || v.Points != nil {
			return false
		}
		for i, c := range v.Causes {
			if !slices.Contains(causeKinds, c) || slices.Contains(v.Causes[:i], c) {
				return false
			}
		}
		return true
	}
	count := 4
	if purpose == "project_review" {
		count = 6
	} else if purpose != "critique" {
		return false
	}
	if len(v.Points) != count || v.Causes != nil {
		return false
	}
	for i, p := range v.Points {
		if p.Dimension != tutorDimensions[i] || !slices.Contains([]string{"遗漏", "部分正确", "通过", "材料不足"}, p.Verdict) || !complete(p.Strength, p.Gap, p.Question, p.Answer, p.Next) {
			return false
		}
	}
	return true
}

// Check 接收当前时刻、训练分支、证据历史与可选算法作答事实，返回来源缺失、分支过期或考试限制错误。
// 本机编号仅用于绑定预览的来源，模型只接收用户在本轮明确选择的文字，不能借机调阅答案或项目全文。
func (src TutorSource) Check(now time.Time, board DrillBoard, events []Evidence, algorithm *AttemptFact) error {
	stale := errors.New("点评来源已变化、撤回或暂不可用，请刷新后核对")
	if board.Incomplete {
		return stale
	}
	if (AdviceContext{Now: now, Drills: board}).Examining() {
		return errors.New("限时考试中，请交卷后再请求点评")
	}
	switch src.Kind {
	case "hint_focus", "hint_check":
		// 同一训练的其他分支不能借用预览。暂停、换题、查看答案或申请下一层提示都会改变可用范围。
		for _, branch := range board.Sessions {
			if branch.Session == src.ID && len(src.Heads) == 1 && branch.Head == src.Heads[0] && branch.Current != nil && branch.Current.answerOK(branch.Answer) && branch.nextGuide() == hintStage(src.Kind) {
				return nil
			}
		}
		return errors.New("请保存本题尝试并查看基础提示，或刷新后核对当前引导阶段")
	case "revealed":
		// 必须在该分支上已经写入揭晓事件。不会因为用户取消、模型拒绝或改用另一种教学法而重置辅助记录。
		for _, branch := range board.Sessions {
			if branch.Session == src.ID && len(src.Heads) == 1 && branch.Head == src.Heads[0] &&
				branch.Current != nil && branch.Help == 2 && !branch.Paused && branch.Set.Mode != "exam" && branch.Set.Mode != "diagnose" {
				return nil
			}
		}
		return errors.New("请先按训练规则查看本题答案，再申请讲解")
	case "algorithm":
		if algorithm == nil || algorithm.ID != src.ID || algorithm.At > now.Unix() {
			return stale
		}
		// 授权绑定全部并发归因。另一端新增分支，即使主因未变也需要重新预览。
		heads := algorithm.Assessment.CurrentCauses().Heads
		if slices.Equal(heads, src.Heads) {
			return nil
		}
	case "drill", "short", "teach", "variation":
		s := board.Attempts[src.ID]
		if s == nil || s.Diagnostic || s.At > now.Unix() || !slices.Equal(src.Heads, s.causeVersions()) {
			return stale
		}
		if src.Kind != "drill" && src.Kind != "variation" && s.Question.Kind != src.Kind {
			return stale
		}
		// 同一个训练分支必须已经交卷。避免对仍在作答的题目提供变相提示。
		for _, branch := range board.Sessions {
			if branch.Current == nil && slices.Contains(branch.Results, src.ID) {
				return nil
			}
		}
	case "explain", "project", "retell":
		// 讲解复核经原作答申请时同样检查交卷边界，避免借掌握度入口提前获得点评。
		facts := TrainingFacts{}
		if src.Kind == "retell" {
			facts.Drills = board.Submitted(now.Unix())
		}
		for _, c := range EvidenceCases(events) {
			if c.Entry.ID == src.ID && c.Entry.Kind == src.Kind && c.At <= now.Unix() && c.Status != "withdrawn" && c.Status != "incomplete" && slices.Equal(c.Heads, src.Heads) && facts.Available(c.Entry) {
				return nil
			}
		}
	}
	return stale
}
