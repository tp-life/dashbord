// 今日补弱建议来自同一份掌握度投影，避免在首页另设评级规则。建议不写入任务，也不改变排期。
package domain

// Attention 描述当前场景最值得处理的一件事。优先级只用于页面排序，不单独持久化。
type Attention struct {
	// 同一秒可产生多项证据。保留实际胜出的作答与版本，避免用时间反查时误选另一条失败。
	Attempt  string `json:"-"`
	Question string `json:"-"`
	Reason   string `json:"reason"`
	Priority int    `json:"priority"`
	At       int64  `json:"at"`
}

// Attention 无参数，返回当前场景的一条可解释建议，零值表示没有待处理项，无错误。
// 申诉必须显式解决。其余失败按维度只看最近结果，后续通过可解除旧提醒，但历史仍保留。
func (m Mastery) Attention() Attention {
	var best Attention
	seen := map[string]bool{}
	for _, c := range m.Cases {
		switch c.Status {
		case "conflict", "appeal":
			return Attention{Reason: c.Reason, Priority: 1, At: c.At}
		case "pending":
			if best.Priority == 0 && (c.Entry.Kind == "retell" || c.Entry.Kind == "explain" || c.Entry.Kind == "project") {
				best = Attention{Reason: "有提交等待人工复核", Priority: 3, At: c.At}
			}
		case "passed", "assisted", "failed":
			kind := c.Entry.Kind
			if kind == "project" {
				kind = "code"
			}
			if seen[kind] {
				continue
			}
			seen[kind] = true
			if c.Status != "passed" && best.Priority != 2 {
				reason := c.Reason
				if c.Mismatch && kind != "quiz" {
					reason = "自评较高但用例未通过，建议复测"
				}
				best = Attention{Reason: reason, Priority: 2, At: c.At}
				if kind == "quiz" || kind == "retell" {
					best.Attempt, best.Question = c.Entry.Ref, c.Version
				}
			}
		}
	}
	if best.Priority == 0 && m.Stale {
		best = Attention{Reason: "已有 30 天未独立应用，建议复测", Priority: 4, At: m.Last}
	}
	return best
}
