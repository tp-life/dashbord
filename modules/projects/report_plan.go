// 月报和迭代报告只拼装项目自己的便携事实。当前计划、关闭决议和里程碑状态在同一只读事务内核对，避免混读不同版本。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/modules/projects/domain/report"
)

// reportPlanLink 仅供当前预览定位原任务或里程碑。正文独立生成，设备导航标识不写入笔记或下载文件。
type reportPlanLink struct {
	Group string `json:"group"`
	Ref   string `json:"ref"`
	Label string `json:"label"`
}

// planLine 接收 doc（报告正文）、group（栏目）、ref（可见来源导航标识）、label（未转义单行文字）。
// 无返回值或错误。原文字段由界面按纯文本渲染，写 Markdown 时另做转义，避免原始标题注入下一个段落。
func (p *reportPreview) planLine(doc *strings.Builder, group, ref, label string) {
	label = strings.Join(strings.Fields(label), " ")
	p.PlanLinks = append(p.PlanLinks, reportPlanLink{Group: group, Ref: ref, Label: label})
	fmt.Fprintf(doc, "\n- %s", reportText(label))
}

// writeComparison 接收 doc（当前报告）、label（目标类别）与 group（按目标统计的明细）。无返回值或错误。
// 分类包含缺失交付日期与非交付关闭，输出顺序固定，保存前重新读取时不会受映射遍历顺序影响。
func (p *reportPreview) writeComparison(doc *strings.Builder, label string, group report.DeliveryGroup) {
	fmt.Fprintf(doc, "\n### %s（%d）\n", label, len(group.Rows))
	if len(group.Rows) == 0 {
		return
	}
	fmt.Fprintf(doc, "\n按期交付 %d 项，超期交付 %d 项，仍未完成 %d 项，非交付关闭 %d 项，交付时间缺失 %d 项。\n",
		group.Counts[report.OnTime], group.Counts[report.Late], group.Counts[report.Outstanding], group.Counts[report.Withdrawn], group.Counts[report.UnknownDate])
	for _, row := range group.Rows {
		outcome := string(row.State)
		if row.Completed != "" {
			outcome += " " + row.Completed
		}
		p.planLine(doc, label, "task:"+row.Task.ID, fmt.Sprintf("#%d %s · %s · %s", row.Task.Number, row.Task.Title, row.Target, outcome))
	}
	doc.WriteString("\n")
}

// writeDeliveries 接收 doc（当前正文）和 tasks（可见的期间任务快照），无返回值和外部错误。
// 计划结束和到期各自筛选，不拿甘特图区间推算投入，也不把未计划交付断言为临时加项。
func (p *reportPreview) writeDeliveries(doc *strings.Builder, tasks []report.Task) {
	comparison := p.window.Compare(tasks)
	doc.WriteString("\n## 计划与交付对照\n\n按当前保存的目标比较，未提供期初计划基线。按目标日在本期的任务分别统计，交付可早于或晚于本期。两个栏目可能重叠，不能相加。全天截止包含当日。\n")
	p.writeComparison(doc, "计划本期结束", comparison.Planned)
	p.writeComparison(doc, "本期到期", comparison.Due)
	const other = "本期交付且计划结束日不在本期或未设计划"
	fmt.Fprintf(doc, "\n### %s（%d）\n", other, len(comparison.Outside))
	for _, task := range comparison.Outside {
		plan := task.PlanEnd
		if plan == "" {
			plan = "未设计划"
		}
		p.planLine(doc, other, "task:"+task.ID, fmt.Sprintf("#%d %s · %s · 交付 %s", task.Number, task.Title, plan, task.Done.In(p.window.From.Location()).Format(time.DateOnly)))
	}
	doc.WriteString("\n")
}

// writeClosures 接收 ctx（取消上下文）、tx（报告只读事务）、doc（正文）、project（当前项目）与 selected（可选迭代）。
// 返回查询或无效关闭决议错误。只显示仍可见且归属本项目的任务，已改派的任务仍按当时决定列出。
// 月报按迭代末日选取，不能把本机更新时间当成关闭时间。同一任务跨两期结转时保留两次独立决定。
func (p *reportPreview) writeClosures(ctx context.Context, tx *sql.Tx, doc *strings.Builder, project, selected string) error {
	// 迭代关闭可能晚于迭代末日。此处只读原决定，不能按任务当前的迭代或创建时间裁掉真实的结转。
	rows, err := tx.QueryContext(ctx, `SELECT i.title,i.end_date,t.id,t.number,t.title,d.value
 FROM projects_iterations i JOIN json_each(i.ending_json,'$.decisions') d
 JOIN projects_live_tasks t ON t.id=d.key AND t.project_id=i.project_id
 WHERE i.project_id=?1 AND i.recycled_at IS NULL AND i.ending_json IS NOT NULL
 AND ((?2<>'' AND i.id=?2) OR (?2='' AND i.end_date>=?3 AND i.end_date<?4))
 ORDER BY i.end_date,i.id,t.number,t.id`, project, selected, p.window.From.Format(time.DateOnly), p.window.To.Format(time.DateOnly))
	if err != nil {
		return err
	}
	defer rows.Close()
	const label = "迭代关闭决定"
	fmt.Fprintf(doc, "\n## %s\n\n", label)
	if selected == "" {
		doc.WriteString("按末日在本月的已关闭迭代列出。")
	}
	doc.WriteString("只统计当前可见的任务，去向以关闭时的选择为准，标题为当前值。\n")
	var moved, backlog, kept int
	for rows.Next() {
		var iterationTitle, end, id, title, choice string
		var number int
		if err = rows.Scan(&iterationTitle, &end, &id, &number, &title, &choice); err != nil {
			return err
		}
		var outcome string
		switch choice {
		case "next":
			moved++
			outcome = "结转到下一期"
		case "backlog":
			backlog++
			outcome = "退回待规划"
		case "keep":
			kept++
			outcome = "保留在原迭代"
		default:
			return errors.New("迭代关闭决定无效")
		}
		p.planLine(doc, label, "task:"+id, fmt.Sprintf("%s · %s · #%d %s · %s", end, iterationTitle, number, title, outcome))
	}
	if err = rows.Err(); err != nil {
		return err
	}
	fmt.Fprintf(doc, "\n\n按关闭决议结转 %d 项，退回待规划 %d 项，保留在原迭代 %d 项。按决定次数计。\n", moved, backlog, kept)
	return nil
}

// writeMilestones 接收 ctx（请求上下文）、tx（报告的只读事务）、doc（正文）和 project（当前项目）。
// 返回期间里程碑及关联任务计数的查询错误。一次聚合查询只使用可见任务，避免逐目标取数与并发编辑造成不一致。
// 里程碑独立于迭代，同项目跨迭代任务也参与核对。已标完成不能替代人工验收说明。
func (p *reportPreview) writeMilestones(ctx context.Context, tx *sql.Tx, doc *strings.Builder, project string) error {
	rows, err := tx.QueryContext(ctx, `SELECT m.id,m.title,m.due_at,m.done,COUNT(t.id),
 COUNT(CASE WHEN t.status!='done' THEN 1 END),
 COUNT(CASE WHEN t.status='done' AND t.end_reason='' THEN 1 END)
 FROM projects_live_milestones m LEFT JOIN projects_live_tasks t
 ON t.milestone_id=m.id AND t.project_id=m.project_id
 WHERE m.project_id=? AND m.due_at>=? AND m.due_at<?
 GROUP BY m.id ORDER BY m.due_at,m.id`, project, p.window.From.UTC(), p.window.To.UTC())
	if err != nil {
		return err
	}
	defer rows.Close()
	const label = "里程碑核对"
	fmt.Fprintf(doc, "\n## %s\n\n列出整个项目本期到期的里程碑。状态和关联任务按当前记录统计，验收结论由人工填写。\n", label)
	var total, done int
	for rows.Next() {
		var id, title string
		var due time.Time
		var marked bool
		var associated, open, delivered int
		if err = rows.Scan(&id, &title, &due, &marked, &associated, &open, &delivered); err != nil {
			return err
		}
		total++
		state := "未标完成"
		if marked {
			done++
			state = "已标完成"
			if open > 0 {
				state += "，仍有关联任务未完成"
			}
		}
		p.planLine(doc, label, "milestone:"+id, fmt.Sprintf("%s · %s · %s · 关联 %d 项，已交付 %d 项，未完成 %d 项，非交付关闭 %d 项", due.In(p.window.From.Location()).Format(time.DateOnly), title, state, associated, delivered, open, associated-open-delivered))
	}
	if err = rows.Err(); err != nil {
		return err
	}
	fmt.Fprintf(doc, "\n\n项目期间到期的里程碑共 %d 项，目前已标完成 %d 项。\n", total, done)
	return nil
}
