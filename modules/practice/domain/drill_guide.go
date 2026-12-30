// 答案揭晓前的引导由训练领域控制。导师只选择一种思考方法，不能直接向答题区写入自由文本、答案、代码或评分。
package domain

import (
	"errors"
	"slices"
	"strings"
)

// DrillGuide 是提示的只读视图。训练事件只保留稳定编号，正文按题型重建，未确认选择时只返回名称。
type DrillGuide struct {
	Code  string `json:"code"`
	Title string `json:"title"`
	Text  string `json:"text,omitempty"`
}

// guideBank 的前一组定位思路，后一组检验推理。顺序固定，作为跨端归并的展示顺序，已有编号不得改作其他用途。
var guideBank = [][]DrillGuide{
	{
		{Code: "conditions", Title: "拆解条件", Text: "把题面分成已知条件和需要推出的结论。你的回答依赖了哪一个题目没有明确给出的条件？"},
		{Code: "trace", Title: "逐步推演", Text: "从初始状态开始，每次只执行一个步骤。记下操作前后的变化，在哪一步第一次出现了不同的可能结果？"},
		{Code: "contrast", Title: "区分概念", Text: "找出最容易混淆的两个概念，各用一句话写明成立条件。题干中哪个词能帮助你区分它们？"},
	},
	{
		{Code: "counterexample", Title: "寻找反例", Text: "暂时假设自己的结论总是成立。只改变一个仍符合题意的条件，能让这个结论失效吗？"},
		{Code: "minimal", Title: "最小验证", Text: "构造仍然满足题意的最小例子。先独立写下预期结果，再逐步核对，找出第一处不一致。"},
		{Code: "reverse", Title: "逆向检查", Text: "从你的答案倒推。它成立前必须发生什么？沿着这条链逐项核实，直到回到题目给出的事实。"},
	},
}

// guideStage 接收可携带的引导编号 code，返回阶段序号。未知编号返回负一，不能以自定义文字绕开限制。
func guideStage(code string) int {
	for i, group := range guideBank {
		for _, g := range group {
			if g.Code == code {
				return i
			}
		}
	}
	return -1
}

// guideFor 接收题型 kind 和已选引导 g，返回带具体动作的引导。仅从公开题型产生文字，不读取标准答案或解析，无异常。
func guideFor(kind string, g DrillGuide) DrillGuide {
	switch kind {
	case "single", "multi":
		g.Text += " 对每个选项单独写下保留或排除的依据。"
	case "judge":
		g.Text += " 检查命题中的范围词，区分「可能」和「必然」。"
	case "blank":
		g.Text += " 把候选值放回原句，核对类型、单位和格式。"
	case "short":
		g.Text += " 用一句结论和一条可以验证的理由重写回答。"
	case "teach":
		g.Text += " 假设听者第一次接触这个概念，用一个例子解释适用条件。"
	}
	return g
}

// nextGuide 无参数，返回当前分支可选择的引导阶段，负一表示不可选。跳过分级引导仍可按原规则直接揭晓。
func (s DrillState) nextGuide() int {
	if s.Paused || s.Set == nil || s.Set.Mode == "exam" || s.Set.Mode == "diagnose" || s.Help != 1 || len(s.Guides) >= len(guideBank) {
		return -1
	}
	return len(s.Guides)
}

// addGuide 接收已选择的编号 code 和题目版本 q，返回越级、重复或尚未尝试错误。复制切片避免不同离线分支共用底层数组。
func (s *DrillState) addGuide(code string, q ExerciseVersion) error {
	stage := s.nextGuide()
	if stage < 0 || guideStage(code) != stage || !q.answerOK(s.Answer) {
		return errors.New("请先尝试并查看基础提示，再依次选择思路和验证方法")
	}
	for _, g := range guideBank[stage] {
		if g.Code == code {
			s.Guides = append(slices.Clone(s.Guides), guideFor(q.Kind, g))
			return nil
		}
	}
	return errors.New("未知的引导方法")
}

// guideChoices 无参数，返回可选择的引导名称。正文只在对应步骤与本次回答一起提交后返回，不提前显示，无错误。
func (s DrillState) guideChoices() []DrillGuide {
	stage := s.nextGuide()
	if stage < 0 {
		return nil
	}
	choices := slices.Clone(guideBank[stage])
	for i := range choices {
		choices[i].Text = ""
	}
	return choices
}

// hintStage 接收导师请求指定的来源种类 kind，返回应当匹配的阶段序号或负一。不能借用已揭晓讲解的授权，无异常。
func hintStage(kind string) int {
	switch kind {
	case "hint_focus":
		return 0
	case "hint_check":
		return 1
	}
	return -1
}

// hintInstruction 无参数，仅根据已选阶段生成导师可选的编号和名称，返回系统指令或混用来源、模式及授权错误。
func (in TutorInput) hintInstruction() (string, error) {
	src := in.Source
	if src == nil || len(src.ID) != 36 || len(src.Heads) != 1 || len(src.Heads[0]) != 36 || in.Goal != "" || in.Mode != "" || in.Access != "" || len(in.Memories) != 0 || in.Previous != "" || in.Quote != "" || hintStage(src.Kind) < 0 {
		return "", errors.New("分级提示只能绑定当前作答，不可附带其他授权或切换讲解方式")
	}
	var choices []string
	for _, g := range guideBank[hintStage(src.Kind)] {
		choices = append(choices, g.Code+"（"+g.Title+"）")
	}
	return "学生正在作答。根据给出的题面、尝试和困惑，选择最有助于学生自行推进的一种方法。仅限" + strings.Join(choices, "、") + "。只返回一个含 guide 字段的 JSON 对象，字段值为一个英文方法编号。不要输出答案、理由、选项、代码或其他字段。", nil
}

// AcceptsGuide 接收模型候选编号 code，返回是否属于本次许可阶段的固定方法。只接受白名单中的完整编号，无异常。
func (in TutorInput) AcceptsGuide(code string) bool {
	stage := guideStage(code)
	return stage >= 0 && in.Purpose == "hint" && in.Source != nil && hintStage(in.Source.Kind) == stage
}
