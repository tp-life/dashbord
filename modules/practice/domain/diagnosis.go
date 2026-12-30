// 起点诊断是已交卷测试的只读摘要，按场次和分支保留观察范围。它不创建证据，也不根据一次测试推断项目经验。
package domain

import "time"

// StartingPoint 只含核对建议所需的标题、场景、时间和样本统计。不会把原题、个人回答或参考答案带入目标草稿。
type StartingPoint struct {
	Head       string `json:"head"`
	Title      string `json:"title"`
	Scene      string `json:"scene"`
	At         int64  `json:"at"`
	Correct    int    `json:"correct"`
	Missed     int    `json:"missed"`
	Subjective int    `json:"subjective"`
	Excluded   int    `json:"excluded"`
	Suggestion string `json:"suggestion,omitempty"`
	Reason     string `json:"reason"`
}

// StartingPoints 接收当前时刻 now，按训练列表的稳定顺序返回诊断摘要。未交卷场次不进入结果，信息不足时仅给说明，无外部错误。
func (b DrillBoard) StartingPoints(now time.Time) []StartingPoint {
	out := []StartingPoint{}
	// 分叉前的作答可能属于多条进度，不能合并成多次独立测试。展示各分支供核对，存在竞争进度时暂不推荐起点。
	branches := map[string]int{}
	for _, session := range b.Sessions {
		if session.Set.Mode == "diagnose" {
			branches[session.Session]++
		}
	}
	for _, session := range b.Sessions {
		if session.Set.Mode != "diagnose" || session.Current != nil {
			continue
		}
		row := StartingPoint{Head: session.Head, At: session.At, Title: session.Set.Title, Scene: session.Set.Scene}
		incomplete := len(session.Results) != len(session.Set.Items)
		future := session.At > now.Unix()
		for _, id := range session.Results {
			s := b.Attempts[id]
			// 诊断不允许透过缺失来源、提示或不确定作答推断能力。主观自评单列，避免把未复核解释算成选择题。
			switch {
			case s == nil || !s.Diagnostic || s.Session != session.Session:
				incomplete = true
				row.Excluded++
			case s.At > now.Unix():
				future = true
				row.Excluded++
			case s.Question.Subjective():
				row.Subjective++
			case s.Help > 0 || s.Unsure || s.Overtime:
				row.Excluded++
			case s.Status == "passed":
				row.Correct++
			case s.Status == "failed":
				row.Missed++
			default:
				row.Excluded++
			}
		}
		switch {
		case incomplete || b.Incomplete:
			row.Reason = "记录尚未同步完整，请稍后重新核对"
		case future:
			row.Reason = "作答时间在未来，请先核对设备时间"
		case branches[session.Session] > 1:
			row.Reason = "同一场诊断有多个进度分支，请分别核对后自行选择起点"
		case row.Correct+row.Missed == 0:
			row.Reason = "没有可独立核对的客观题，暂不建议起点"
		case row.Missed > 0:
			row.Suggestion, row.Reason = "beginner", "独立作答中仍有错题，建议先回顾相关基础"
		case row.Excluded > 0:
			row.Reason = "部分作答无法独立核对，建议补测后再选择起点"
		default:
			row.Suggestion, row.Reason = "familiar", "本场客观题均独立答对，可从讲解与应用练习开始"
		}
		out = append(out, row)
	}
	return out
}
