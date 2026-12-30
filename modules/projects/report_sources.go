// 复盘的核对区是本机临时投影。来源按各自授权和更新时间读取，不能从缺失记录推断成功、失败、停机或恢复。
package projects

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"time"

	"dashbord/modules/projects/domain/report"
)

// reportSource 仅暴露可跳转的标识、来源标签和安全摘要。无时间表示提示，不允许将提示当作历史事件排序。
type reportSource struct {
	Source string     `json:"source"`
	ID     string     `json:"id,omitempty"`
	Title  string     `json:"title"`
	At     *time.Time `json:"at,omitempty"`
	// 只为可核验的发布回执生成候选，原始流水、路径、工作流和资料标题不能借此进入报告。
	Receipt string `json:"receipt,omitempty"`
}

// reportCI 接收 project（当前项目）、window（自然日区间）、target（可选完整提交）与 targetRepo（目标仓库摘要），返回本机已有运行摘要。
// 观察器锁内只拷贝不可变样本，避免在排序或编码时阻塞轮询。绑定变化、过期和刷新失败时不展示旧账号留下的结果。
func (m *Module) reportCI(project string, window report.Window, target, targetRepo string) []reportSource {
	unavailable := []reportSource{{Source: "ci", Title: "当前仓库没有可核实的近期 CI 缓存"}}
	p, err := m.st.GetProject(project)
	if err != nil || p.GithubRepo == "" {
		return unavailable
	}
	// 单版本复盘无需本机仓库。项目已重绑时，另一个仓库同提交的缓存不能冒充目标版本的 CI 证据。
	if target != "" && (p.RepoRemote == "" || targetRepo != releaseDigest("projects.release.target.v1", p.ID, p.RepoRemote)) {
		return []reportSource{{Source: "ci", Title: "目标版本与当前仓库不一致，无法核实 CI"}}
	}
	now := time.Now()
	m.ci.mu.Lock()
	state := m.ci.by[project]
	if !state.matches(p) || state.err != "" || state.fetched.After(now.Add(time.Minute)) || now.Sub(state.fetched) > 2*ciIdlePoll {
		m.ci.mu.Unlock()
		return unavailable
	}
	runs := append([]WorkflowRun(nil), state.runs...)
	m.ci.mu.Unlock()
	var list []reportSource
	for _, run := range runs {
		if run.ID <= 0 || !window.IncludesRun(run.UpdatedAt, run.HeadSHA, target) {
			continue
		}
		status := report.CIStatus(run.Status, run.Conclusion)
		list = append(list, reportSource{Source: "ci", ID: strconv.FormatInt(run.ID, 10), Title: fmt.Sprintf("运行 #%d · %s", run.RunNumber, status), At: &run.UpdatedAt})
	}
	if len(list) == 0 {
		return []reportSource{{Source: "ci", Title: "近期缓存中未找到符合日期与提交条件的运行"}}
	}
	return list
}

// reportReceipts 接收 ctx（取消上下文）、project（项目标识）、plan（可选计划）及 window（期间），返回核实时间落在区间的本机发布回执。
// 复用发布中心对计划内容、重复回执及目标摘要的核对。仅展示已经读到的执行阶段，不把本地标签当成线上发布。
func (s *Store) reportReceipts(ctx context.Context, project, plan string, window report.Window) []reportSource {
	center, err := s.readReleaseCenter(ctx, project, "")
	if err != nil {
		return []reportSource{{Source: "release", Title: "发布历史暂不可用"}}
	}
	var list []reportSource
	uncertain := center.Unreadable > 0
	for _, entry := range center.Entries {
		if plan != "" && entry.ID != plan {
			continue
		}
		if entry.State == "planned" && !entry.Conflict {
			continue
		}
		at, title, ok := verifiedReceipt(entry)
		if !ok {
			uncertain = true
			continue
		}
		if at.Before(window.From) || !at.Before(window.To) {
			continue
		}
		// 时间反映本机核实快照。即使平台标记已发布，也没有证据可替用户断言线上正在运行或已完成回退。
		receipt := fmt.Sprintf("本机发布回执 · %s %s · 提交 %s · 部署与回退另行核实", title, at.Format(time.RFC3339Nano), entry.Plan.SHA)
		list = append(list, reportSource{Source: "release", ID: entry.ID, Title: title, At: &at, Receipt: receipt})
	}
	if len(list) == 0 {
		list = append(list, reportSource{Source: "release", Title: "期间未找到可核实的发布回执"})
	}
	if uncertain {
		list = append(list, reportSource{Source: "release", Title: "部分版本存在冲突或证据不完整，请到发布中心核对"})
	}
	return list
}

// reportSources 接收 ctx（请求上下文）、project（项目标识）、req（报告选择）、preview（正文范围），返回本机证据及各来源缺失提示。
// 归档资料改由浏览器在独立的检索入口逐页核权，故障与版本读取期间记录。所有来源均为只读，失败不会触发平台拉取、重放或重试。
func (m *Module) reportSources(ctx context.Context, project string, req reportRequest, preview reportPreview) []reportSource {
	window := preview.window
	var list []reportSource
	var sources []string
	switch req.Kind {
	case "month", "iteration":
		// 此处只对与正文同一快照的计划样本排序。另开查询会把刚发生的操作归入已经生成的旧风险统计。
		list = preview.Local
	case "release", "incident":
		list = m.reportCI(project, window, preview.target, preview.targetRepo)
		list = append(list, m.st.reportReceipts(ctx, project, req.Plan, window)...)
		if req.Kind == "incident" {
			list = append(list, m.st.reportPlanActivity(ctx, project, "", window)...)
		}
		sources = []string{"run"}
		// 指定版本时只采用已确认的关联，避免混入同一日期其他分支的扫描提交。
		if req.Plan == "" {
			sources = append(sources, "commit")
		}
	default:
		return nil
	}
	for _, source := range sources {
		query := activityRequest{Scope: "project", Source: source}
		start, end := window.From.UTC(), window.To.UTC()
		query.From, query.To = &start, &end
		hits, err := m.st.localActivity(ctx, project, query)
		if err != nil {
			list = append(list, reportSource{Source: source, Title: "来源暂不可用，请核对权限"})
			continue
		}
		if len(hits) == 0 {
			list = append(list, reportSource{Source: source, Title: "没有可见记录"})
			continue
		}
		if len(hits) > activityPageSize {
			list = append(list, reportSource{Source: source, Title: "仅列最近 20 项，可在项目检索中继续翻页"})
			hits = hits[:activityPageSize]
		}
		for _, item := range hits {
			title := item.Title
			if source == "run" {
				// 检查点可能在查询后更新。只接受时间一致的记录，进程中断后不沿用遗留的运行中状态。
				record, err := m.workflowHistory(project, item.ID)
				if err != nil || item.At == nil || !record.At.Equal(*item.At) {
					list = append(list, reportSource{Source: source, Title: "工作流记录已变化，请重新生成"})
					continue
				}
				title = record.Name + " · " + record.State
			}
			if source == "commit" {
				title = item.ID + " · " + title
			}
			list = append(list, reportSource{Source: source, ID: item.ID, Title: title, At: item.At})
		}
	}
	// 以实际更新时间构成故障时间线。缺失提示靠后，时间相同保留各来源原有顺序。
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i].At, list[j].At
		return a != nil && (b == nil || a.Before(*b))
	})
	return list
}
