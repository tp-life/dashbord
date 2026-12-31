// 报告的阻塞与等待核对只读取项目自己的本机活动表和当前可见任务。证据版本与分页位置不持久化，不进入同步或备份。
package projects

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/report"
	"github.com/go-chi/chi/v5"
)

// reportRiskSelection 是一次核对请求。迭代边界从仓储重读，客户端只能选择迭代，不能指定任意起止时间。
type reportRiskSelection struct {
	Kind      string `json:"kind"`
	Zone      string `json:"zone"`
	Day       string `json:"day,omitempty"`
	Iteration string `json:"iteration,omitempty"`
	Revision  string `json:"revision"`
	Filter    string `json:"filter,omitempty"`
	After     string `json:"after,omitempty"`
}

// reportRiskPage 的总数和可采纳文字始终覆盖原期间，Matched 只统计当前分类。页面仅保存必要的任务导航与变化事实。
type reportRiskPage struct {
	Revision  string                `json:"revision"`
	Totals    report.RiskTotals     `json:"totals"`
	Candidate string                `json:"candidate,omitempty"`
	Items     []report.RiskMovement `json:"items"`
	Matched   int                   `json:"matched"`
	Next      string                `json:"next,omitempty"`
}

// valid 无参数，返回筛选、期间和版本是否符合翻页协议，无异常。首屏来自报告预览，之后即使回到第一页也必须带原版本。
func (q reportRiskSelection) valid() bool {
	if len(q.Revision) != 64 || len(q.After) > 256 || len(q.Iteration) > 256 || len(q.Zone) > 128 {
		return false
	}
	if _, err := hex.DecodeString(q.Revision); err != nil {
		return false
	}
	switch q.Filter {
	case "", "active", "closed", "repeated", "unmarked":
	default:
		return false
	}
	return q.Kind == "month" && q.Day != "" && q.Iteration == "" || q.Kind == "iteration" && q.Iteration != "" && q.Day == ""
}

// readReportRisks 接收 ctx（限时上下文）、tx（报告只读快照）、project（当前项目）、window（报告期间）与 q（范围、可选过滤及锚点）。
// 返回整期计数与单页明细。历史按前后迭代归属取并集，按稳定任务标识归并后再核对可见性。查询及版本错误不返回部分证据。
// 只在查询期间持有只读事务，不加写锁，不调用外部模块。工作区仅保留本页与滚动摘要，避免复制全部历史到内存。
func readReportRisks(ctx context.Context, tx *sql.Tx, project string, window report.Window, q reportRiskSelection) (*reportRiskPage, error) {
	rows, err := tx.QueryContext(ctx, `WITH changes AS (
 SELECT task_id,COUNT(CASE WHEN risk_delta=1 THEN 1 END) AS entered,
 COUNT(CASE WHEN risk_delta=-1 THEN 1 END) AS exited
 FROM projects_plan_activity
 WHERE project_id=?1 AND at>=?2 AND at<?3 AND task_id IS NOT NULL AND risk_delta<>0
 AND (?4='' OR previous_iteration=?4 OR current_iteration=?4)
 GROUP BY task_id
)
 SELECT t.id,t.number,t.title,t.status,
 COALESCE(json_extract(t.work_json,'$.blocked'),0),COALESCE(json_extract(t.work_json,'$.waiting'),0),
 c.entered,c.exited
 FROM changes c JOIN projects_live_tasks t ON t.id=c.task_id AND t.project_id=?1
 ORDER BY t.number,t.id`, project, window.From.UTC(), window.To.UTC(), q.Iteration)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// 对可见条目按稳定顺序逐条编码。末页成员、当前标志或次数变化时，不能沿用同数量、同首项的旧页面。
	// 筛选条件与翻页位置不参与版本，确保用户切换分类时仍在核对同一份统计。
	digest := sha256.New()
	encoder := json.NewEncoder(digest)
	if err := encoder.Encode([]any{"report-risk/v1", project, q.Kind, q.Zone, q.Iteration, window.From.UTC(), window.To.UTC()}); err != nil {
		return nil, err
	}
	page := &reportRiskPage{Items: []report.RiskMovement{}}
	found := q.After == ""
	for rows.Next() {
		var task report.Task
		var entered, exited int
		if err := rows.Scan(&task.ID, &task.Number, &task.Title, &task.Status, &task.Blocked, &task.Waiting, &entered, &exited); err != nil {
			return nil, err
		}
		item, ok := task.Movement(entered, exited)
		if !ok {
			return nil, errRiskChanged
		}
		if err := encoder.Encode(item); err != nil {
			return nil, err
		}
		page.Totals.Include(item)
		if !item.Matches(q.Filter) {
			continue
		}
		page.Matched++
		// 先应用分类再核对锚点。被回收、改为其他状态或不在当前范围的任务不能作为新页起点。
		if !found {
			found = item.ID == q.After
			continue
		}
		if len(page.Items) < riskPageSize {
			page.Items = append(page.Items, item)
		} else if page.Next == "" {
			page.Next = page.Items[len(page.Items)-1].ID
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	page.Revision = hex.EncodeToString(digest.Sum(nil))
	if !found || q.After != "" && len(page.Items) == 0 || q.Revision != "" && q.Revision != page.Revision {
		return nil, errRiskChanged
	}
	page.Candidate = page.Totals.Candidate(window)
	return page, nil
}

// reportRiskDetails 接收 ctx（请求上下文）、project（项目标识）和 q（有效查询），返回当前授权下的页面或读取错误。
// 每次重新获取项目可见性及当前迭代日期，和明细共用同一 SQLite 快照。回收、改期或查询失败时不能返回缓存标题。
func (s *Store) reportRiskDetails(ctx context.Context, project string, q reportRiskSelection) (*reportRiskPage, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	first, last := q.Day, ""
	if q.Kind == "iteration" {
		err = tx.QueryRowContext(ctx, `SELECT i.start_date,i.end_date FROM projects_iterations i
 JOIN projects_live_items p ON p.id=i.project_id
 WHERE i.project_id=? AND i.id=? AND i.recycled_at IS NULL`, project, q.Iteration).Scan(&first, &last)
	} else {
		var visible int
		err = tx.QueryRowContext(ctx, "SELECT 1 FROM projects_live_items WHERE id=?", project).Scan(&visible)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errRiskChanged
	}
	if err != nil {
		return nil, err
	}
	window, err := report.Period(q.Kind, first, last, q.Zone)
	if err != nil {
		return nil, errRiskChanged
	}
	page, err := readReportRisks(ctx, tx, project, window, q)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return page, nil
}

// handleReportRisks 接收 w（HTTP 响应）和 r（报告筛选请求），无返回值。
// 非法参数、证据漂移与暂时不可用分别返回 400、409 和 503。三秒到期后由用户决定重试，不在后台重放。
func (m *Module) handleReportRisks(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	access := m.platformWindow(r)
	var q reportRiskSelection
	if !decodeProjectRequest(w, r, &q) {
		return
	}
	if !q.valid() {
		writeErr(w, 400, errors.New("请核对报告期间、版本与风险分类"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	if !access.current(m, r) {
		writeErr(w, 409, errors.New("请重新核对报告访问身份"))
		return
	}
	// 仓储按可见数据重建原始版本，外层才知道当前身份。只在签名核对通过后返回本页，避免跨窗口复用旧游标。
	id := chi.URLParam(r, "id")
	expected := q.Revision
	q.Revision = ""
	page, err := m.st.reportRiskDetails(ctx, id, q)
	if errors.Is(err, errRiskChanged) || !access.current(m, r) || ctx.Err() != nil {
		writeErr(w, 409, errors.New("期间或风险记录已变化，请重新生成报告"))
		return
	}
	if err != nil {
		writeErr(w, 503, errors.New("暂时无法读取风险变化"))
		return
	}
	page.Revision = access.reportVersion(id, "risk", page.Revision)
	if page.Revision != expected {
		writeErr(w, 409, errors.New("报告来源或窗口已变化，请重新生成报告"))
		return
	}
	writeJSON(w, 200, page)
}
