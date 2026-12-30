// 专项交卷是复盘、申诉和独立复测的共同边界。所有状态均由原事件与评价记录重算，不同步派生结论。
package domain

// completedAt 接收截止秒 through，返回各作答第一次随完整分支交卷的时间，无外部错误。
// 交卷前的答题仍留在训练树中供续作。多个设备从同一前缀分叉时，已交卷分支可证明公共题已交，
// 未交卷分支的独有回答不能进入复盘。时间相同的交卷无需区分设备。
func (b DrillBoard) completedAt(through int64) map[string]int64 {
	finished := map[string]int64{}
	for _, session := range b.Sessions {
		if session.Current != nil || session.At > through {
			continue
		}
		for _, id := range session.Results {
			s := b.Attempts[id]
			if s == nil || s.At > through {
				continue
			}
			at := max(session.At, s.At)
			if earlier, ok := finished[id]; !ok || at < earlier {
				finished[id] = at
			}
		}
	}
	return finished
}

// Submitted 接收报告截止秒 through，返回该时点可用于反馈的作答索引，无错误。只复制索引，调用方不得改写原作答。
func (b DrillBoard) Submitted(through int64) map[string]*Submission {
	out := map[string]*Submission{}
	for id := range b.completedAt(through) {
		out[id] = b.Attempts[id]
	}
	return out
}

// resolveRetests 接收人工评价的核定秒数 verified 和投影截止秒 now，标记每次失败的实际解决依据，无返回值或存储错误。
// 只承认独立、已交卷、可核对原题的复测。不同设备可能独立复测同一条困难，取最早完成的凭据，同秒按稳定标识选取。
func (b DrillBoard) resolveRetests(verified map[string]int64, now int64) {
	closed := b.completedAt(now)
	for id, at := range closed {
		pass := b.Attempts[id]
		if pass.RetryOf == "" || !pass.Retest || pass.Diagnostic || pass.Status != "passed" || pass.Help != 0 || pass.Unsure || pass.Overtime || pass.Previewed {
			continue
		}
		if pass.Question.Subjective() && verified[id] == 0 {
			continue
		}
		at = max(at, verified[id])
		// 只沿原作答引用追溯，不按题名或作答先后推断。缺失、跨场景、换版或循环时在该处截断，其他分支仍可独立核验。
		seen := map[string]bool{id: true}
		for parent := pass.RetryOf; parent != "" && !seen[parent]; {
			prior := b.Attempts[parent]
			originalAt, ok := closed[parent]
			if !ok || prior.Diagnostic || prior.Session == pass.Session || prior.Question.ID != pass.Question.ID ||
				prior.Scene != pass.Scene || pass.Concept != "" && prior.Concept != pass.Concept {
				break
			}
			seen[parent] = true
			// 原始失败可能因申诉暂缓认定；通过的旁支也不能改变其他作答的判定。
			if prior.Status == "failed" || prior.Status == "assisted" {
				resolvedAt := max(at, originalAt)
				if !prior.Resolved || resolvedAt < prior.ResolvedAt || resolvedAt == prior.ResolvedAt && id < prior.Resolution {
					prior.Resolved, prior.Resolution, prior.ResolvedAt = true, id, resolvedAt
				}
			}
			parent = prior.RetryOf
		}
	}
}

// FeedbackAttempts 无参数，返回面向训练页面的作答索引，无外部错误。考试、抽查与复测交卷前只提供续作位置与已用辅助。
// 已确认的成绩和加密离线队列各自保留原内容，裁剪只作用于本次响应，不改变同步、归档和后续评分。
func (b DrillBoard) FeedbackAttempts() map[string]*Submission {
	out := b.Submitted(1 << 62)
	// 保留普通练习、轻松学习和起点诊断原有的逐题反馈。尚未交卷时，只能查看已答题，不参与错题推荐或能力结算。
	for _, s := range b.Sessions {
		if s.Current == nil || s.Set == nil || s.Set.Mode == "retest" || s.Set.Mode == "exam" || s.Set.Spot {
			continue
		}
		for _, id := range s.Results {
			if a := b.Attempts[id]; a != nil {
				out[id] = a
			}
		}
	}
	for id, a := range b.Attempts {
		if out[id] != nil {
			continue
		}
		out[id] = &Submission{ID: id, Session: a.Session, At: a.At, Question: ExerciseVersion{ID: a.Question.ID},
			Help: a.Help, Unsure: a.Unsure, Status: "pending", Diagnostic: a.Diagnostic}
	}
	return out
}
