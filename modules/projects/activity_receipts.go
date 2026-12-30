// 发布回执属于本机核对证据。时间线和复盘共享已验证的状态解释，不持久化派生事件或复制平台说明。
package projects

import (
	"context"
	"database/sql"
	"strings"
	"time"
)

// verifiedReceipt 接收 entry（发布中心已核对的本机记录），返回核实时刻、显示标题和是否足以列入历史。
// 平台占位不会推进核实时间，只能证明此前的标签阶段。没有时间或同版本不同提交时不推算先后。
func verifiedReceipt(entry releaseEntry) (time.Time, string, bool) {
	if entry.Conflict || !entry.Local {
		return time.Time{}, "", false
	}
	label := ""
	switch entry.State {
	case "local":
		label = "本地标签"
	case "remote":
		label = "远端标签"
	case "pending":
		label = "远端标签已核实，平台待确认"
	case "draft":
		label = "平台草稿"
	case "prerelease":
		label = "预发布"
	case "published":
		label = "已发布"
	default:
		return time.Time{}, "", false
	}
	at, err := time.Parse(time.RFC3339Nano, entry.Verified)
	if err != nil || at.IsZero() {
		return time.Time{}, "", false
	}
	return at.UTC(), entry.Plan.Version + " · " + label + "（核实时间）", true
}

// receiptActivity 接收 ctx（取消上下文）、id（入口项目）和 req（所在范围与查询），返回一页及可选探测项或错误。
// 项目范围和回执在同一只读事务内确定，不取写锁。先按有回执的项目缩小范围，再核实该项目所有计划，
// 不提前按关键词或日期过滤单个计划，否则会漏掉同版本的异提交。跨项目只保留最早应展示的 21 个位置。
func (s *Store) receiptActivity(ctx context.Context, id string, req activityRequest) ([]activityItem, error) {
	pos, err := req.position(id)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	filter, arg, err := activityFilter(tx, id, req.Scope)
	if err != nil {
		return nil, err
	}
	filter += ` AND p.id IN (SELECT v.project_id FROM projects_release_receipts r JOIN projects_release_plans v ON v.id=r.plan_id)`
	query := strings.ToLower(req.Query)
	out := make([]activityItem, 0, activityPageSize+2)
	// 回调按项目接收标识、名称和已核对的计划。仅收集可导航的摘要，不缓存说明、路径、账号或任务输出。
	err = scanReleaseCenters(ctx, tx, filter, arg, "", func(owner, name string, center releaseCenter) {
		for _, entry := range center.Entries {
			at, title, ok := verifiedReceipt(entry)
			if !ok || req.From != nil && at.Before(*req.From) || req.To != nil && !at.Before(*req.To) {
				continue
			}
			if query != "" && !strings.Contains(strings.ToLower(title), query) && !strings.Contains(entry.Plan.SHA, query) {
				continue
			}
			item := activityItem{Project: owner, Name: name, ID: entry.ID, Title: title, At: &at}
			out = insertTimedActivity(out, pos, item)
		}
	})
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return out, nil
}
