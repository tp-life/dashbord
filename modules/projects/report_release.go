// 版本复盘从不可变的发布意图确定边界。只有经任务确认的关联能进入正文，原始提交消息、凭据和设备回执不会自动导出。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"dashbord/modules/projects/domain/release"
)

// reportRange 只在一次报告读取内有效。保留提交身份用于匹配当前任务，不把 Git 作者、正文或本机路径传给客户端。
type reportRange struct {
	base, end release.Plan
	commits   []Commit
	directory string
}

// reportPlan 接收 ctx（取消上下文）、db（数据库或只读事务）、project 和 plan（项目与版本标识）。
// 返回属于当前可见项目且摘要正确的计划或读取错误。单条查询同时核对行与载荷归属，不依赖前端选项或写锁。
func reportPlan(ctx context.Context, db interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}, project, plan string) (release.Plan, error) {
	var raw []byte
	if err := db.QueryRowContext(ctx, `SELECT p.payload FROM projects_release_plans p JOIN projects_live_items i ON i.id=p.project_id WHERE p.project_id=? AND p.id=?`, project, plan).Scan(&raw); err != nil {
		return release.Plan{}, err
	}
	value, err := decodeReleasePlan(plan, raw)
	if err != nil || value.ProjectID != project {
		return release.Plan{}, ErrNotFound
	}
	return value, nil
}

// prepareReportRange 接收 ctx（限时请求）、project（项目标识）、req（报告选择），返回已解析的提交范围或校验错误。
// 单版本只核对固定提交，无需绑定目录。选择两个版本时先检查同一目标，再在数据库事务之外读取有上限的 Git 历史。
func (s *Store) prepareReportRange(ctx context.Context, project string, req reportRequest) (reportRange, error) {
	var out reportRange
	if req.Plan == "" && req.Base == "" {
		return out, nil
	}
	if req.Kind != "release" || req.Plan == "" || req.Plan == req.Base {
		return out, errors.New("请核对版本选择")
	}
	var err error
	out.end, err = reportPlan(ctx, s.db, project, req.Plan)
	if err != nil {
		return out, err
	}
	if req.Base == "" {
		out.commits = []Commit{{SHA: out.end.SHA}}
		return out, nil
	}
	out.base, err = reportPlan(ctx, s.db, project, req.Base)
	if err != nil || out.base.Target != out.end.Target || out.base.SHA == out.end.SHA {
		return out, errors.New("版本目标不同或范围为空")
	}
	p, err := s.GetProject(project)
	if err != nil || p.LocalDir == "" {
		return out, ErrNotFound
	}
	out.directory = p.LocalDir
	dir := expandHome(p.LocalDir)
	info, err := gitRepoInfo(ctx, dir)
	// 只校验目标摘要。读取计划间历史不需要解析账号、网络请求或推送权限。
	if err != nil || releaseTarget(ctx, dir, p, info, ResolvedRemote{}).target != out.end.Target {
		return out, errors.New("本机仓库与计划不一致")
	}
	out.commits, err = releaseCommits(ctx, dir, out.base.SHA, out.end.SHA)
	return out, err
}

// writeReportRange 接收 ctx（请求上下文）、tx（正文只读快照）、doc（正文缓冲）和 project（项目标识），返回读取或来源变化错误。
// Git 读取后在同一短事务中重查计划、当前目录及有效关系。只写入用户已确认的交付和有效手工引用，排除已移除的需求边。
func (r reportRange) writeReportRange(ctx context.Context, tx *sql.Tx, doc *strings.Builder, project string) error {
	if r.end.SHA == "" {
		doc.WriteString("\n## 版本范围\n\n未选择固定版本。期间扫描记录仅供本机核对。\n")
		return nil
	}
	for _, p := range []release.Plan{r.end, r.base} {
		if p.SHA == "" {
			continue
		}
		if _, err := reportPlan(ctx, tx, project, p.ID()); err != nil {
			return err
		}
	}
	doc.WriteString("\n## 版本范围与当前关联\n\n")
	if r.base.SHA != "" {
		var dir string
		if err := tx.QueryRowContext(ctx, "SELECT local_dir FROM projects_live_items WHERE id=?", project).Scan(&dir); err != nil || dir != r.directory {
			return ErrNotFound
		}
		fmt.Fprintf(doc, "从 %s（%s，不含）到 %s（%s，含），共 %d 条提交。此范围独立于上方任务统计日期。\n", r.base.Version, r.base.SHA, r.end.Version, r.end.SHA, len(r.commits))
	} else {
		fmt.Fprintf(doc, "%s · %s。仅核对目标提交，未选择起始版本。\n", r.end.Version, r.end.SHA)
	}
	tasks, err := readTasks(tx, TaskFilter{ProjectID: project}, false)
	if err != nil {
		return err
	}
	hints := releaseHints(tasks, r.commits)
	matched := map[string]bool{}
	fmt.Fprintf(doc, "\n已关联任务（%d）\n", len(hints))
	for _, task := range hints {
		matched[task.ID] = true
		fmt.Fprintf(doc, "\n- #%d %s", task.Number, reportText(task.Title))
	}
	requirements, err := readRequirements(tx, project, false)
	if err != nil {
		return err
	}
	var titles []string
	for _, item := range requirements {
		for id, v := range item.Links {
			if v%2 == 1 && matched[id] {
				titles = append(titles, reportText(item.Title))
				break
			}
		}
	}
	fmt.Fprintf(doc, "\n\n已关联需求（%d）\n", len(titles))
	for _, title := range titles {
		fmt.Fprintf(doc, "\n- %s", title)
	}
	doc.WriteString("\n")
	return nil
}
