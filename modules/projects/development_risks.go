// 研发概览的本机风险投影。独立于首屏限量任务，不执行仓库扫描、平台访问或服务操作。
package projects

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/attention"
)

// riskReport 中的采样时间只代表这次本机读取。平台状态使用实际运行时间，缓存过期单独标注。
type riskReport struct {
	ObservedAt   time.Time            `json:"observed_at"`
	Items        []attention.Evidence `json:"items"`
	UnverifiedCI []string             `json:"unverified_ci"`
}

// planRisks 接收 ctx（请求上下文）和 now（工作区时间），返回每个活动项目每类风险的首项及总数，失败返回读取错误。
// 汇总和展开共用范围和排序，避免概览与明细分别解释相同的计划。
func (s *Store) planRisks(ctx context.Context, now time.Time) ([]attention.Evidence, error) {
	return s.readPlanRisks(ctx, now, riskSelection{})
}

// readPlanRisks 接收 ctx（请求上下文）、now（工作区时间）与 selection（空值为汇总，否则为单个项目类别）。
// 返回汇总或定位后的明细，关系、权限范围和任务状态来自同一只读事务。取消或读取失败时不返回残缺的解除证据。
func (s *Store) readPlanRisks(ctx context.Context, now time.Time, selection riskSelection) ([]attention.Evidence, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	dependencies := "[]"
	// 展开非依赖类时不查前置，减少大项目翻页重复工作。汇总必须统一评估，不能漏掉待核实项。
	switch selection.Kind {
	case "", "dependency", "override", "unresolved":
		dependencies, err = dependencyRisks(ctx, tx, selection.Project, now)
		if err != nil {
			return nil, err
		}
	}
	bounds := attention.Calendar(now)
	// 先按可见项目和本次类别筛选，再按发生依据与稳定标识排序。明细根据锚点在本次快照中的位置继续。
	// 条件已解除或锚点离开当前范围时返回空页，不能从头重放或切换项目。查询参数全部绑定，不接受自定义 SQL。
	tail := " WHERE r.rank=1 ORDER BY r.project_id,r.kind"
	args := []any{now.UTC(), bounds.Today.UTC(), bounds.StaleBefore.UTC(), bounds.UpcomingEnd.UTC(), selection.Project, selection.Kind, dependencies}
	if selection.Kind != "" {
		// 读后续页时带回首行，只用于核对整组版本。它不会占用页面名额，也不允许冒充下一页第一项。
		if selection.After != "" {
			tail = " WHERE r.rank=1 OR r.rank>(SELECT rank FROM ranked WHERE id=?8) ORDER BY r.rank LIMIT ?9"
			args = append(args, selection.After, riskPageSize+2)
		} else {
			tail = " ORDER BY r.rank LIMIT ?8"
			args = append(args, riskPageSize+1)
		}
	}
	// 对稳定顺序下的全部成员计算版本，只选取标识、时间、编号和依赖变化，不将标题、说明或查询时间拼入版本。
	// 摘要原料每组仅在首行传回一次，避免明细页按行重复传输整个组。汇总与翻页在各自的快照内遵守相同顺序。
	rows, err := tx.QueryContext(ctx, `WITH candidates AS (
  SELECT t.project_id,'task' AS kind,t.id,t.title,t.number,t.due_at,t.all_day,t.updated_at,0 AS pending,'' AS edges
  FROM projects_live_tasks t JOIN projects_live_items p ON p.id=t.project_id
  WHERE p.archived=0 AND (?5='' OR p.id=?5) AND t.status!='done' AND t.due_at<=?1 AND (t.all_day=0 OR t.due_at<?2)
  UNION ALL
  -- 只有临期前置用截止日排序。越过和待核实项可能没有日期，采用最后修改时间，不把它当成风险起点。
  SELECT t.project_id,json_extract(d.value,'$.kind'),t.id,t.title,t.number,
    CASE WHEN json_extract(d.value,'$.kind')='dependency' THEN t.due_at ELSE t.updated_at END,
    t.all_day,t.updated_at,json_extract(d.value,'$.pending'),coalesce(json_extract(d.value,'$.edges'),'')
  FROM json_each(?7) d JOIN projects_live_tasks t ON t.id=json_extract(d.value,'$.id')
  WHERE (?5='' OR t.project_id=?5)
  UNION ALL
  -- 用最后编辑时间作保守下界，不能把操作时间当作实际阻塞开始时间。
  SELECT t.project_id,'stalled',t.id,t.title,t.number,t.updated_at,0,t.updated_at,0,''
  FROM projects_live_tasks t JOIN projects_live_items p ON p.id=t.project_id
  WHERE p.archived=0 AND (?5='' OR p.id=?5) AND t.status!='done' AND t.updated_at<=?3
  AND (json_extract(t.work_json,'$.blocked')=1 OR json_extract(t.work_json,'$.waiting')=1)
  UNION ALL
  SELECT m.project_id,CASE WHEN m.due_at<?2 THEN 'milestone' ELSE 'upcoming' END,m.id,m.title,0,m.due_at,1,m.updated_at,0,''
  FROM projects_live_milestones m JOIN projects_live_items p ON p.id=m.project_id
  WHERE p.archived=0 AND (?5='' OR p.id=?5) AND m.done=0 AND m.due_at<?4
 ), ranked AS (
  SELECT *,count(*) OVER (PARTITION BY project_id,kind) AS n,
   row_number() OVER (PARTITION BY project_id,kind ORDER BY due_at,id) AS rank
  FROM candidates WHERE (?6='' OR kind=?6)
 ), versions AS (
  SELECT project_id,kind,json_array(project_id,kind,
    json_group_array(json_array(id,number,due_at,all_day,updated_at,pending,edges) ORDER BY rank)) AS members
  FROM ranked GROUP BY project_id,kind
 )
 SELECT r.project_id,r.kind,r.id,r.title,r.number,r.due_at,r.all_day,r.updated_at,r.n,r.pending,r.rank,
    CASE WHEN r.rank=1 THEN v.members ELSE '' END
 FROM ranked r JOIN versions v ON v.project_id=r.project_id AND v.kind=r.kind`+tail, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []attention.Evidence{}
	var revision string
	for rows.Next() {
		var item attention.Evidence
		var due time.Time
		var rank int
		var members []byte
		if err = rows.Scan(&item.ProjectID, &item.Kind, &item.Target, &item.Title, &item.Number, &due, &item.AllDay, &item.ChangedAt, &item.Count, &item.Pending, &rank, &members); err != nil {
			return nil, err
		}
		if rank == 1 {
			digest := sha256.Sum256(members)
			revision = hex.EncodeToString(digest[:])
			if selection.Revision != "" && selection.Revision != revision {
				return nil, errRiskChanged
			}
			if selection.After != "" {
				continue
			}
		}
		item.Revision = revision
		switch item.Kind {
		case "unresolved", "override", "stalled":
			item.Unverified = item.Kind == "unresolved"
			item.AllDay = false
		default:
			// 全天任务按工作区日期显示，不能让另一时区把它平移到前一天。
			local := due.In(now.Location())
			item.DueAt = &local
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	// 项目已归档或最后一条风险已解除，也必须使携带旧版本的翻页失效。
	if selection.Revision != "" && revision == "" {
		return nil, errRiskChanged
	}
	return out, tx.Commit()
}

// handleDevelopmentRisks 接收 w（响应）与 r（请求），返回本机证据，无函数返回值。任一查询失败都报告读取错误，避免把残缺结果当成风险解除。
func (m *Module) handleDevelopmentRisks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	owner := m.windowReader(r)
	if owner == "" {
		writeErr(w, http.StatusConflict, errRiskChanged)
		return
	}
	now := time.Now().In(m.Loc)
	items, err := m.st.planRisks(r.Context(), now)
	if err != nil {
		storeErr(w, err)
		return
	}
	failures, unknown, err := m.cachedFailures(r.Context(), now)
	if errors.Is(err, errRiskChanged) || r.Context().Err() != nil || owner != m.windowReader(r) {
		writeErr(w, http.StatusConflict, errRiskChanged)
		return
	}
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, riskReport{ObservedAt: now, Items: append(items, failures...), UnverifiedCI: unknown})
}
