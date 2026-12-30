// Package attention 只从明确的本机证据推导关注项，不修改任务、仓库或外部服务。
package attention

import (
	"strconv"
	"time"
)

// Evidence 描述一个可核实的风险。同一项目同类计划合并为一条，工作流按自身身份独立判定。
// Target 仅保存本模块的任务、里程碑或运行标识，调用方不能把它解释为脚本或写操作。
type Evidence struct {
	ProjectID string `json:"project_id"`
	Kind      string `json:"kind"`
	Title     string `json:"title,omitempty"`
	Target    string `json:"target"`
	Count     int    `json:"count"`
	Number    int    `json:"number,omitempty"`
	Workflow  string `json:"workflow,omitempty"`
	// 只向展开的运行明细提供尝试序号和可枚举的失败结论，不返回任务标题、分支名或日志。
	Attempt    int        `json:"attempt,omitempty"`
	Conclusion string     `json:"conclusion,omitempty"`
	ChangedAt  time.Time  `json:"changed_at"`
	DueAt      *time.Time `json:"due_at,omitempty"`
	AllDay     bool       `json:"all_day,omitempty"`
	// Revision 用于区分整组计划或连续失败证据。它不代表授权，读取明细时仍须重新核对项目与可见范围。
	Revision string `json:"revision,omitempty"`
	// Pending 只给出当前可判定的直接前置数量。缺失或成环时不暴露任何目标信息。
	Pending    int  `json:"pending,omitempty"`
	Unverified bool `json:"unverified,omitempty"`
}

// Boundaries 使用项目所在时区的自然日，不能把全天任务解释为截止日零点已经逾期。
type Boundaries struct {
	Today       time.Time
	UpcomingEnd time.Time
	// 只有已连续七个自然日无更新的阻塞或等待才进入长期提醒，避免把刚标注的任务误报为长期风险。
	StaleBefore time.Time
}

// Calendar 接收 now（工作区当地时间），返回今天零点和含今天在内三天的右开边界，无异常。
// 使用日历加法跨越夏令时，避免用固定小时数把后一天的里程碑提前纳入。
func Calendar(now time.Time) Boundaries {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return Boundaries{Today: today, UpcomingEnd: today.AddDate(0, 0, 3), StaleBefore: now.AddDate(0, 0, -7)}
}

// Run 仅保留判断同一工作流是否连续失败需要的事实。输入按平台返回的运行先后倒序排列。
type Run struct {
	ID, Workflow               int64
	Number, Attempt            int
	Branch, Status, Conclusion string
	UpdatedAt                  time.Time
}

// FailureStreak 是一个工作流最近连续失败的已完成运行，按平台的运行顺序排列。
// Runs 只用于本机复核和计算版本。接口须另行构造 Evidence，禁止直接输出分支、原始平台响应等字段。
type FailureStreak struct {
	Summary Evidence
	Runs    []Run
}

// FailureStreaks 接收 project、branch（项目及默认分支）、runs（近期运行）和 uncertain（缓存是否失效）。
// 返回至少两次连续失败的工作流及对应样本，无异常。先按稳定运行标识选择最高尝试，
// 再沿用运行首次出现的顺序。重跑会更新结束时间，按更新时间重排会把老运行错当成新运行。
func FailureStreaks(project, branch string, runs []Run, uncertain bool) []FailureStreak {
	if branch == "" {
		return nil
	}
	latest := make(map[int64]Run, len(runs))
	var ids []int64
	for _, r := range runs {
		if r.ID <= 0 || r.Workflow <= 0 || r.Branch != branch {
			continue
		}
		old, exists := latest[r.ID]
		if !exists {
			ids = append(ids, r.ID)
		} else if r.Attempt < old.Attempt || r.Attempt == old.Attempt && !r.UpdatedAt.After(old.UpdatedAt) {
			continue
		}
		latest[r.ID] = r
	}
	var order []int64
	groups := map[int64][]Run{}
	ended := map[int64]bool{}
	for _, id := range ids {
		r := latest[id]
		if ended[r.Workflow] || r.Status != "completed" {
			continue
		}
		switch r.Conclusion {
		case "failure", "timed_out", "startup_failure":
			if len(groups[r.Workflow]) == 0 {
				order = append(order, r.Workflow)
			}
			groups[r.Workflow] = append(groups[r.Workflow], r)
		default:
			// 成功、取消、跳过及无法识别的结论都不能作为连续失败的证据。
			ended[r.Workflow] = true
		}
	}
	var out []FailureStreak
	for _, workflow := range order {
		series := groups[workflow]
		if len(series) < 2 {
			continue
		}
		first := series[0]
		summary := Evidence{ProjectID: project, Kind: "ci", Target: strconv.FormatInt(first.ID, 10), Workflow: strconv.FormatInt(workflow, 10),
			Number: first.Number, Count: len(series), ChangedAt: first.UpdatedAt, Unverified: uncertain}
		// 缺失时间不能伪装成刚刚失败。任一成员无法核实时只保留待核实摘要。
		for _, member := range series {
			if member.UpdatedAt.IsZero() {
				summary.Unverified = true
				break
			}
		}
		out = append(out, FailureStreak{Summary: summary, Runs: series})
	}
	return out
}

// EvidencePage 接收 after（上一页末项运行标识，首页为空）、limit（最大返回条数）。
// 返回相同版本的失败证据及锚点是否合法，无异常。未知位置不能退回首页，避免重复或串组。
func (s FailureStreak) EvidencePage(after string, limit int) ([]Evidence, bool) {
	if limit <= 0 || s.Summary.Unverified {
		return nil, false
	}
	found := after == ""
	page := []Evidence{}
	for _, member := range s.Runs {
		id := strconv.FormatInt(member.ID, 10)
		if !found {
			found = id == after
			continue
		}
		item := s.Summary
		item.Target, item.Number, item.ChangedAt = id, member.Number, member.UpdatedAt
		item.Attempt, item.Conclusion = member.Attempt, member.Conclusion
		page = append(page, item)
		if len(page) == limit {
			break
		}
	}
	return page, found
}

// Overdue 接收 due（截止时间）、allDay（是否按全天截止）和 now（工作区时间），返回是否已过期，无异常。
// 全天项在工作区跨日后才到期，定时项到达截止时刻即过期。未设日期不能因为零时间而误报。
func Overdue(due time.Time, allDay bool, now time.Time) bool {
	if due.IsZero() {
		return false
	}
	if allDay {
		return due.Before(Calendar(now).Today)
	}
	return !due.After(now)
}
