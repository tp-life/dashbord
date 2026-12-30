// 客观题判分与历史复核共用原题版本。判据仅在读取已交卷的练习时生成，避免把答案副本写入同步事件或复习排期。
package domain

import "strings"

// ObjectiveCheck 记录答案对照和独立资格限制。选项用题内字母，填空用原答案行号，均不复制题面或作答正文。
type ObjectiveCheck struct {
	Rule     string   `json:"rule"`
	Matched  bool     `json:"matched"`
	Expected string   `json:"expected,omitempty"`
	Extra    string   `json:"extra,omitempty"`
	Accepted int      `json:"accepted,omitempty"`
	Total    int      `json:"total,omitempty"`
	Limits   []string `json:"limits,omitempty"`
	Grade    string   `json:"grade"`
	Raw      string   `json:"raw"`
}

// matchAnswer 接收已通过题型校验的回答 answer，返回是否匹配及匹配行号（填空从 1 起算，其余为 0），不访问外部数据。
// 选择题入库前已约束为递增且无重复的字母序列。填空只去除首尾空白，保留大小写和内部空格的区别。
func (q Exercise) matchAnswer(answer string) (bool, int) {
	if q.Kind != "blank" {
		return answer == q.Key, 0
	}
	input := strings.TrimSpace(answer)
	for i, v := range strings.Split(q.Key, "\n") {
		if strings.TrimSpace(v) == input {
			return true, i + 1
		}
	}
	return false, 0
}

// objectiveCheck 无参数，按固定题目版本返回核对依据。主观题、缺失答案及未来作答暂不提供客观结论，无外部错误。
// 正误与独立资格必须分开解释。例如揭晓答案后选对选项仍需重练，选错时优先按未通过处理。
func (s Submission) objectiveCheck() *ObjectiveCheck {
	q := s.Question
	if q.Subjective() || q.Key == "" || s.Status == "future" {
		return nil
	}
	check := &ObjectiveCheck{Grade: s.Grade, Raw: s.Raw}
	check.Matched, check.Accepted = q.matchAnswer(s.Answer)
	switch q.Kind {
	case "single", "multi":
		check.Rule = "选项须与标准答案完全一致，漏选或多选均不计分"
		// 两个字符串均已通过选项范围和顺序验证，按固定题序列出差集，跨设备显示顺序一致。
		for _, letter := range q.Key {
			if !strings.ContainsRune(s.Answer, letter) {
				check.Expected += string(letter)
			}
		}
		for _, letter := range s.Answer {
			if !strings.ContainsRune(q.Key, letter) {
				check.Extra += string(letter)
			}
		}
	case "judge":
		check.Rule = "判断结果须与该版本的对错结论一致"
	case "blank":
		check.Rule = "去除首尾空白后逐行匹配，区分大小写并保留内部空格"
		check.Total = strings.Count(q.Key, "\n") + 1
	default:
		return nil
	}
	if !check.Matched {
		check.Limits = append(check.Limits, "与参考答案不符，按没想起来记录")
	}
	switch {
	case s.Previewed:
		check.Limits = append(check.Limits, "首练前已核对答案，按没想起来记录")
	case s.Help >= 2:
		check.Limits = append(check.Limits, "同场同题曾揭晓答案，按没想起来记录")
	case s.Help == 1:
		check.Limits = append(check.Limits, "同场同题曾使用提示，最高记为困难")
	}
	if s.Unsure {
		check.Limits = append(check.Limits, "自报不确定或使用外部辅助，最高记为困难")
	}
	if s.Overtime {
		check.Limits = append(check.Limits, "超时或设备时间异常，最高记为困难")
	}
	return check
}

// PrepareFeedback 无参数，返回可供核对的已交卷作答号集合，并为当前读取副本附加判据。不写入事实，无外部错误。
// 在复核和跨分支辅助已重放后调用。未交卷或同步缺失时不通过新的核对入口提前透露判定。
func (b DrillBoard) PrepareFeedback() map[string]bool {
	if b.Incomplete {
		return nil
	}
	finished, _ := b.retryProgress()
	for id := range finished {
		if s := b.Attempts[id]; s != nil {
			s.Check = s.objectiveCheck()
		}
	}
	return finished
}

// AttachFeedback 接收已解析复核和复测链的训练副本 board，给本场景的有效证据附加判据与复测入口，无返回值或外部错误。
// 只有开卷时就绑定知识点的提交与证据共用操作号。自由练习事后关联另有操作号，不能静默改变它的原始组卷范围。
func (m *Mastery) AttachFeedback(board DrillBoard) {
	finished := board.PrepareFeedback()
	for i := range m.Cases {
		c := &m.Cases[i]
		e := c.Entry
		if (e.Kind != "quiz" && e.Kind != "retell") || !finished[e.Ref] || c.Version == "" || c.Status == "duplicate" || c.Status == "future" {
			continue
		}
		s := board.Attempts[e.Ref]
		if s == nil || s.Diagnostic || s.Concept != e.Concept || s.Scene != e.Scene {
			continue
		}
		c.Check = s.Check
		c.Resolved = s.Resolved
		c.RetryOriginal = e.ID == e.Ref && !s.Resolved && (s.Status == "failed" || s.Status == "assisted")
	}
}
