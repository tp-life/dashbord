// 任务交付只由用户发起。预览与确认均依据本机已配置的目标分支，任何观察、扫描、重放和同步都不能调用确认流程。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/board"
	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// deliveryPreview 绑定一次预览的任务、项目版本、目标分支头、来源对象和目的列。工作区只在本次请求中使用。
type deliveryPreview struct {
	TaskID         string         `json:"task_id"`
	ProjectID      string         `json:"project_id"`
	TaskVersion    time.Time      `json:"task_version"`
	ProjectVersion time.Time      `json:"project_version"`
	SHA            string         `json:"sha"`
	Head           string         `json:"head"`
	Choice         board.Delivery `json:"choice"`
	Column         board.Column   `json:"column"`
}

// same 接收 other（客户端看到的预览），返回两次读取的业务上下文是否一致，无错误。时间按绝对时刻比较。
func (d deliveryPreview) same(other deliveryPreview) bool {
	return d.TaskID == other.TaskID && d.ProjectID == other.ProjectID && d.TaskVersion.Equal(other.TaskVersion) && d.ProjectVersion.Equal(other.ProjectVersion) && d.SHA == other.SHA && d.Head == other.Head && d.Choice == other.Choice && d.Column == other.Column
}

// inspectDelivery 接收 ctx（限时上下文）、p（项目绑定）、t（公开任务快照）、layout（列配置）和 sha（已关联提交）。
// 返回本次交付预览或身份、可达性、语义与推进错误。只读本机，绝不抓取、检出或写任务。
func inspectDelivery(ctx context.Context, p *Project, t *Task, layout board.Layout, sha string) (deliveryPreview, error) {
	var out deliveryPreview
	if t.ProjectID != p.ID || !t.details().CanReviewCommit(sha) || t.Status == TaskDone {
		return out, errors.New("请在未完成任务中关联未处理的完整提交")
	}
	if t.Gate != nil && !t.Gate.Clear() {
		return out, board.ErrBlocked
	}
	if p.DefaultBranch == "" {
		return out, errors.New("请先设置项目的目标分支")
	}
	ws, err := readTaskWorkspace(ctx, p, t)
	if err != nil {
		return out, err
	}
	head := ws.Branches[p.DefaultBranch]
	if head == "" || validSHA(head) != nil {
		return out, errors.New("本机缺少项目的目标分支，请先核对仓库")
	}
	// 锚定预览时的目标提交，避免将检出分支当作目标。禁用本机替换对象，按原始提交内容核对动作、时刻和任务号。
	data, err := runGit(ctx, ws.Base.Root, "--no-replace-objects", "show", "-s", "--no-notes", "--format=%H%x00%ct%x00%B", sha, "--")
	if err != nil {
		return out, errors.New("本机没有可读取的关联提交")
	}
	fields := strings.SplitN(string(data), "\x00", 3)
	if len(fields) != 3 || fields[0] != sha {
		return out, errors.New("无法确认原始提交身份")
	}
	at, err := strconv.ParseInt(fields[1], 10, 64)
	if err != nil || time.Unix(at, 0).Before(t.CreatedAt.Add(-time.Minute)) {
		return out, errors.New("提交早于任务创建，请手动核对历史归属")
	}
	verb := repository.DeliveryIntent(fields[2], t.Number)
	if verb == "" {
		return out, errors.New("未找到唯一对应本任务的 fixes 或 closes 请求，保留普通关联")
	}
	if _, err = runGit(ctx, ws.Base.Root, "--no-replace-objects", "merge-base", "--is-ancestor", sha, head); err != nil {
		return out, errors.New("无法证明关联提交已进入本机目标分支，请核对历史完整性和分支进度")
	}
	// 可达性读取期间外部工具也能移动分支。最后重读完整本地引用，失效时丢弃本次结论，不能误用同名标签。
	final, err := runGit(ctx, ws.Base.Root, "rev-parse", "--verify", "refs/heads/"+p.DefaultBranch)
	if err != nil || strings.TrimSpace(string(final)) != head {
		return out, errors.New("目标分支已变化，请重新核实")
	}
	choice := board.Delivery{Intent: verb, Branch: p.DefaultBranch}
	column, err := t.details().DeliveryTarget(layout, t.Location, t.Status, sha, choice)
	if err != nil {
		return out, err
	}
	return deliveryPreview{TaskID: t.ID, ProjectID: p.ID, TaskVersion: t.UpdatedAt, ProjectVersion: p.UpdatedAt, SHA: sha, Head: head, Choice: choice, Column: column}, nil
}

// applyDelivery 接收 tx（任务更新事务）、layout（同一快照的列定义）、t（用于保存的副本）、old（旧任务）和 proof（复核后的请求）。
// 返回目标列标识或项目、任务、依赖变化错误。检查与任务版本、历史和变更登记一起提交，不在事务内调用 Git。
func applyDelivery(tx *sql.Tx, layout board.Layout, t, old *Task, proof deliveryPreview) (string, error) {
	var version time.Time
	var branch string
	if err := tx.QueryRow("SELECT updated_at,default_branch FROM projects_live_items WHERE id=? AND archived=0", old.ProjectID).Scan(&version, &branch); err != nil {
		return "", err
	}
	if old.ID != proof.TaskID || old.ProjectID != proof.ProjectID || !old.UpdatedAt.Equal(proof.TaskVersion) || !version.Equal(proof.ProjectVersion) || branch != proof.Choice.Branch {
		return "", errTaskConflict
	}
	work := old.details()
	column, err := work.DeliveryTarget(layout, old.Location, old.Status, proof.SHA, proof.Choice)
	if err != nil {
		return "", err
	}
	if column != proof.Column || t.Status != column.Status() {
		return "", errTaskConflict
	}
	// 同属进行中状态的列变动也要检查依赖，不能沿用上次的越过理由。
	graph, err := readDependencyGraph(tx, []Task{*old})
	if err != nil {
		return "", err
	}
	if !graph.Evaluate(work.Constraints, graph.Unknown()).Clear() {
		return "", board.ErrBlocked
	}
	work.Deliveries = work.Deliveries.Merge(board.Deliveries{proof.SHA: proof.Choice})
	t.Work = &work
	return column.ID, nil
}

// handleTaskDelivery 接收 w（响应流）、r（项目、任务、版本、完整提交与可选确认对象），无返回值。
// 首次仅返回预览。确认请求在项目操作锁内重新读取分支和任务，超时或漂移必须重新预览，不在后台重试。
func (m *Module) handleTaskDelivery(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	var in struct {
		SHA      string           `json:"sha"`
		Version  time.Time        `json:"version"`
		Confirm  *deliveryPreview `json:"confirm"`
		Accepted bool             `json:"accepted"`
	}
	if !decode(w, r, &in) {
		return
	}
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	if in.Confirm != nil {
		release, ok := m.acquireProjectOp(w, p, "核实任务交付")
		if !ok {
			return
		}
		defer release()
		current, err := m.st.GetProject(p.ID)
		if err != nil {
			storeErr(w, err)
			return
		}
		p = current
	}
	t, err := m.st.GetTask(chi.URLParam(r, "tid"))
	if err != nil {
		storeErr(w, err)
		return
	}
	if t.ProjectID != p.ID || !t.UpdatedAt.Equal(in.Version) {
		writeErr(w, http.StatusConflict, errTaskConflict)
		return
	}
	layout, err := readBoard(m.st.db, p.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	proof, err := inspectDelivery(ctx, p, t, layout, in.SHA)
	if err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	if in.Confirm == nil {
		writeJSON(w, http.StatusOK, proof)
		return
	}
	if !proof.same(*in.Confirm) || ctx.Err() != nil {
		writeErr(w, http.StatusConflict, errTaskConflict)
		return
	}
	if proof.Choice.Intent == "closes" && !in.Accepted {
		writeErr(w, http.StatusBadRequest, errors.New("请核对验收结果并明确确认通过"))
		return
	}
	t.Status = proof.Column.Status()
	saved, err := m.st.updateTaskWithDelivery(t.ID, *t, &in.Version, &proof)
	if err != nil {
		storeErr(w, err)
		return
	}
	m.planChanged(fmt.Sprintf("已确认任务 #%d 的交付请求", saved.Number))
	writeJSON(w, http.StatusOK, saved)
}
