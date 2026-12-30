// 回收站预检、单项与整批清理。查询只读，手动提交重新核对项目范围、设备证据和阻塞规则。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// cleanupTarget 固定用户选中的项目、类型、原始标识和当前回收批次。同名对象和同标识的下一批次均不可复用。
type cleanupTarget struct {
	project, kind, id, batch string
}

// validRoute 接收 groupID（组路由的路径参数），返回目标是否属于当前入口，无错误。
// 组没有所属项目。强制核对路径和请求中的稳定标识，禁止把项目路径解释成同名组。
func (t cleanupTarget) validRoute(groupID string) bool {
	if t.id == "" || t.batch == "" {
		return false
	}
	if groupID != "" {
		return t.kind == "group" && t.id == groupID && t.project == ""
	}
	return t.project != "" && (t.kind == "iteration" || t.kind == "requirement" || t.kind == "task" || t.kind == "milestone" || (t.kind == "project" && t.id == t.project))
}

// cleanupSummary 只返回可解释的计数和阻塞原因，确认摘要绑定整个预检范围，不公开设备身份、基线或脚本。
type cleanupSummary struct {
	lifecycle.Assessment
	Confirmation string `json:"confirmation,omitempty"`
	// 仅供本次服务端提交复核，不进入响应、历史、出站或整机备份。
	epoch           uint64
	scopeHash       string
	groupScope      *groupCleanupScope
	owned           projectScope
	ledgerHash      string
	deletion        lifecycle.PlanDeletion
	projectDeletion *lifecycle.ProjectDeletion
	Tasks           int                `json:"tasks"`
	Iterations      int                `json:"iterations"`
	Requirements    int                `json:"requirements"`
	Milestones      int                `json:"milestones"`
	Workflows       int                `json:"workflows"`
	Profiles        int                `json:"profiles"`
	Plans           int                `json:"plans"`
	Scripts         int                `json:"scripts"`
	Peers           lifecycle.Peers    `json:"peers"`
	Expires         time.Time          `json:"expires_at"`
	Affected        int                `json:"affected"`
	Detach          int                `json:"detach"`
	Independent     int                `json:"independent"`
	Changed         int                `json:"changed"`
	Pending         int                `json:"pending"`
	Conflicts       int                `json:"conflicts"`
	Unconfirmed     int                `json:"unconfirmed"`
	Active          int                `json:"active"`
	References      *projectReferences `json:"references,omitempty"`
	Deployment      *deploymentImpact  `json:"deployment,omitempty"`
}

// cleanupScope 接收 ctx（请求上下文）和 target（本次选择），返回项目快照、目标状态、异常关联标记或查询与版本错误。
// 同一个读事务核对两侧关联。先结束事务再读取设备信息，不把对象服务响应时间加入数据库锁定时间。
func (s *Store) cleanupScope(ctx context.Context, target cleanupTarget) (projectScope, *lifecycle.State, bool, error) {
	var empty projectScope
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return empty, nil, false, err
	}
	defer tx.Rollback()
	scope, err := s.scope(ctx, tx, target.project)
	if err != nil {
		return empty, nil, false, err
	}
	var state *lifecycle.State
	if target.kind == "project" {
		if target.id == scope.ID && scope.Batch != nil {
			state = &scope.Batch.State
		}
	} else if scope.Batch == nil || scope.Batch.RecycledAt == nil {
		// 隐藏项目的独立子项只能在先恢复项目后处理，防止旧看板绕过父批次。
		for i, item := range scope.Members {
			if item.Kind == target.kind && item.ID == target.id {
				state = scope.States[i]
				break
			}
		}
	}
	if state == nil || state.RecycledAt == nil || state.Batch != target.batch {
		return empty, nil, false, lifecycle.ErrChanged
	}
	var invalid bool
	// 旧库可能存在悬空或跨项目的里程碑引用。任何一侧异常都不能依赖外键的隐式解绑。
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM projects_tasks t LEFT JOIN projects_milestones m ON m.id=t.milestone_id
 WHERE t.project_id=?1 AND coalesce(t.milestone_id,'')<>'' AND (m.id IS NULL OR m.project_id<>?1))
 OR EXISTS(SELECT 1 FROM projects_milestones m JOIN projects_tasks t ON t.milestone_id=m.id
 WHERE m.project_id=?1 AND t.project_id<>?1)`, scope.ID).Scan(&invalid)
	if err != nil {
		return empty, nil, false, err
	}
	return scope, state, invalid, tx.Commit()
}

// cleanupPreview 接收 ctx（上下文）及 target（选中回收项），返回只读清单或读取、版本冲突错误。
// 设备核对前后重读项目和账本，不能把查询期间发生的恢复、改绑或新建误报成可用的旧结论。
func (m *Module) cleanupPreview(ctx context.Context, target cleanupTarget) (cleanupSummary, error) {
	if target.kind == "group" {
		return m.groupCleanupPreview(ctx, target)
	}
	var out cleanupSummary
	s := m.st
	scope, state, invalid, err := s.cleanupScope(ctx, target)
	if err != nil {
		return out, err
	}
	digest, err := syncer.CanonicalHash(scope)
	if err != nil {
		return out, err
	}
	ledger, err := s.syncImpact(ctx, scope)
	if err != nil {
		return out, err
	}
	port := s.peerPort()
	restoring := s.restoring.Load()
	out.Expires = *state.ExpiresAt
	out.Affected = 1
	if target.kind == "project" {
		out.Affected += len(scope.Members)
		out.Scripts = scope.Scripts
		for _, member := range scope.Members {
			switch member.Kind {
			case "task":
				out.Tasks++
			case "iteration":
				out.Iterations++
			case "requirement":
				out.Requirements++
			case "milestone":
				out.Milestones++
			case "workflow":
				out.Workflows++
			case "run_profile":
				out.Profiles++
			case "release_plan":
				out.Plans++
			}
		}
		out.Changed = scope.Batch.Differences(scope.Members)
		out.Deployment = m.deploymentSummary(ctx, scope.ID)
		// 本机服务持有独立的运行配置，清理时只会收到解绑通知。它与依赖项目配置的部署分别展示。
		refs := m.referenceImpact(ctx, scope)
		out.References = &refs
	}
	// scope 按类型和稳定标识排序，与写事务中的解绑查询次序相同。固定成员集合，不能只比较数量。
	var linked []string
	for _, item := range scope.Members {
		if target.kind == "project" && item.Independent != "" {
			out.Independent++
		}
		if target.kind == "milestone" && item.Kind == "task" && item.Milestone == target.id {
			linked = append(linked, item.ID)
			out.Detach++
			out.Affected++
		}
	}
	out.Peers = port.peerEvidence(ctx, scope.ID, ledger.Digest, target.kind)
	current, _, foreign, err := s.cleanupScope(ctx, target)
	if err != nil {
		return out, err
	}
	nowDigest, err := syncer.CanonicalHash(current)
	if err != nil {
		return out, err
	}
	latest, err := s.syncImpact(ctx, current)
	if err != nil {
		return out, err
	}
	if digest != nowDigest || latest != ledger || invalid != foreign {
		return out, lifecycle.ErrChanged
	}
	out.Pending, out.Conflicts, out.Unconfirmed = ledger.Pending, ledger.Conflicts, ledger.Unconfirmed
	m.opMu.Lock()
	out.Active = m.activeProjectOps(scope.ID)
	m.opMu.Unlock()
	// 进程重启会清空内存标志。清理预检还必须核对项目事务内登记的中断，状态不可读时不能给出放行结论。
	_, checkpoint, err := s.pendingRestore(ctx)
	if err != nil {
		return out, err
	}
	facts := lifecycle.CleanupFacts{
		Kind: target.kind, State: state, Batch: target.batch, InvalidLink: invalid,
		Recovering: checkpoint != "" || restoring || s.restoring.Load(), SyncPaused: m.syncPaused || port.ready == nil || port.ready() != nil,
		Changed: out.Changed, Independent: out.Independent, Active: out.Active,
		Pending: out.Pending, Conflicts: out.Conflicts, Unconfirmed: out.Unconfirmed, Peers: out.Peers,
	}
	if d := out.Deployment; d != nil {
		facts.DeploymentKnown = true
		facts.Instances = d.Instances
		facts.Jobs = d.Jobs
	}
	out.Assessment, err = facts.Assess(time.Now().UTC())
	if err != nil || len(out.Blockers) > 0 {
		return out, err
	}
	// 保留本次核对过的完整身份集合，单项清理也会影响里程碑归属。范围只在服务端当前请求中使用。
	out.owned = projectScope{ID: scope.ID, Members: scope.Members}
	out.ledgerHash = ledger.Digest
	// 设备摘要来自已确认账本。必须另外核对当前便携正文，防止本机尚未完成出站登记时使用上次摘要。
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, err
	}
	if target.kind == "project" {
		defer tx.Rollback()
		d, err := s.prepareProjectDeletion(tx, scope, ledger.Digest)
		switch {
		case errors.Is(err, errProjectBaselineSize):
			out.Blockers = append(out.Blockers, "baseline_size")
			return out, nil
		case errors.Is(err, lifecycle.ErrDeletionConflict):
			out.Unconfirmed++
			out.Blockers = append(out.Blockers, "baseline")
			return out, nil
		case err != nil:
			return out, err
		}
		out.scopeHash = digest
		out.projectDeletion = &d
		out.Confirmation, err = syncer.CanonicalHash([]any{digest, ledger.Digest, out.Peers, d, out.References})
		return out, err
	}
	item, err := localPlan(tx, target.kind, target.id)
	tx.Rollback()
	if err != nil {
		return out, err
	}
	if item == nil {
		return out, lifecycle.ErrChanged
	}
	row, err := item.record(item.life)
	if err != nil {
		return out, err
	}
	base, err := s.wb.GetSyncState(SyncModProjects, target.kind, target.id)
	if err != nil {
		return out, err
	}
	if base == nil || base.LocalDirty || base.Deleted || base.BaseHash != row.Hash {
		out.Unconfirmed++
		out.Blockers = append(out.Blockers, "baseline")
		return out, nil
	}
	out.scopeHash = digest
	out.deletion = lifecycle.PlanDeletion{Version: 1, Project: scope.ID, Kind: target.kind, ID: target.id, Batch: target.batch, Revision: state.Revision, Hash: row.Hash}
	if target.kind == "task" {
		out.deletion.TaskNumbers = item.task.PreviousNumbers.Merge([]int{item.task.Number})
	}
	if target.kind == "milestone" {
		out.deletion.Links, err = syncer.CanonicalHash(linked)
		if err != nil {
			return out, err
		}
	}
	if err := out.deletion.Matches(item.project, item.kind, item.id, item.life, row.Hash); err != nil {
		return out, lifecycle.ErrChanged
	}
	out.Confirmation, err = syncer.CanonicalHash([]any{digest, ledger.Digest, out.Peers, out.deletion})
	return out, err
}

// checkedCleanup 接收 r（本次 HTTP 请求）和 target（所选回收项），返回绑定身份的清理预览或过期、查询错误。
// 项目、项目组与计划项共用入口。阻断时必须保留空确认号，不能因增加窗口校验而让按钮可用。
func (m *Module) checkedCleanup(r *http.Request, target cleanupTarget) (cleanupSummary, error) {
	window := m.confirmationFor(r)
	if window.reader == "" {
		return cleanupSummary{}, lifecycle.ErrChanged
	}
	out, err := m.cleanupPreview(r.Context(), target)
	if err != nil {
		return cleanupSummary{}, err
	}
	// 恢复进行中仍需说明设备、账本和关联阻断原因。只有不含确认号的只读报告允许返回，
	// 并且身份和代次必须始终一致，不能跨越恢复提交点展示原数据集的检查结果。
	if window != m.confirmationFor(r) || !window.current(m.st) && (len(out.Blockers) == 0 || out.Confirmation != "") {
		return cleanupSummary{}, lifecycle.ErrChanged
	}
	out.epoch = window.epoch
	if out.Confirmation != "" {
		out.Confirmation = projectWindowScope("cleanup/v1/"+target.kind, target.id, window.reader, out.Confirmation)
	}
	return out, nil
}

// handleCleanupPreview 接收 w（响应写入器）及 r（项目、目标和原批次），无返回值。查询不缓存，故障时不返回半份清单。
func (m *Module) handleCleanupPreview(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	q := r.URL.Query()
	target := cleanupTarget{chi.URLParam(r, "id"), q.Get("kind"), q.Get("id"), q.Get("batch")}
	if !target.validRoute(chi.URLParam(r, "groupID")) {
		writeErr(w, http.StatusBadRequest, errors.New("请从回收站重新选择检查对象"))
		return
	}
	out, err := m.checkedCleanup(r, target)
	switch {
	case errors.Is(err, errConflictIndexIncomplete):
		writeErr(w, http.StatusConflict, errConflictIndexIncomplete)
	case errors.Is(err, lifecycle.ErrChanged), errors.Is(err, ErrNotFound):
		writeErr(w, http.StatusConflict, errors.New("项目或回收批次已变化，请刷新回收站"))
	case err != nil:
		writeErr(w, http.StatusInternalServerError, errors.New("清理范围未能完整核对，请检查项目和同步数据"))
	default:
		writeJSON(w, http.StatusOK, out)
	}
}

// handleCleanupPlan 接收 w（响应写入器）和 r（含项目或计划项、回收批次与确认摘要的请求），无返回值。
// 项目只能按原始批次整批提交。确认值仅用于检测过期，所有设备、项目和生命周期条件均在服务端重新检查。
func (m *Module) handleCleanupPlan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Kind         string `json:"kind"`
		ID           string `json:"id"`
		Batch        string `json:"batch"`
		Confirmation string `json:"confirmation"`
	}
	if !decodeProjectRequest(w, r, &input) {
		return
	}
	target := cleanupTarget{chi.URLParam(r, "id"), input.Kind, input.ID, input.Batch}
	if !target.validRoute(chi.URLParam(r, "groupID")) || input.Confirmation == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请先检查并确认要永久清理的记录"))
		return
	}
	report, err := m.checkedCleanup(r, target)
	// 用户确认后仍要重读冲突索引。宿主只能提供部分记录时保留明确的升级提示，不能把缺失证据当成确认过期。
	if errors.Is(err, errConflictIndexIncomplete) {
		writeErr(w, http.StatusConflict, errConflictIndexIncomplete)
		return
	}
	if err != nil || len(report.Blockers) != 0 || input.Confirmation != report.Confirmation {
		writeErr(w, http.StatusConflict, errors.New("清理条件已变化，请重新检查清理范围和同步设备"))
		return
	}
	err = m.commitPlanCleanup(r.Context(), report)
	var warning string
	switch {
	case errors.Is(err, errRemovalPending):
		warning = errRemovalPending.Error()
	case errors.Is(err, errConflictIndexIncomplete):
		writeErr(w, http.StatusConflict, errConflictIndexIncomplete)
		return
	case errors.Is(err, lifecycle.ErrChanged), errors.Is(err, lifecycle.ErrDeletionConflict), errors.Is(err, errProjectRestoring), errors.Is(err, errProjectCleaning):
		writeErr(w, http.StatusConflict, errors.New("清理对象已变化，请重新检查"))
		return
	case err != nil:
		writeErr(w, http.StatusInternalServerError, errors.New("清理未完成，请刷新回收站并检查同步状态"))
		return
	}
	m.changed("永久清理了回收站中的记录")
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "warning": warning})
}

// commitPlanCleanup 接收 ctx（请求上下文）与 report（刚重新核对的服务端预检），返回并发冲突、写入或登记错误。
// 网络核对已经结束。与项目回收统一按删除登记、项目操作顺序加锁，正文、基线和重启补登记在一个事务内提交，避免断电丢墓碑。
func (m *Module) commitPlanCleanup(ctx context.Context, report cleanupSummary) error {
	s := m.st
	if err := s.beginCleanupWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	// 预览完成到取得清理独占权之间仍可能恢复快照。此处只比对原子代次，不在锁内请求外部身份。
	if report.epoch != s.restoreEpoch.Load() {
		return lifecycle.ErrChanged
	}
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	// 与同步启动时读取基线使用同一把锁。若同步已经开始则重新预检，否则下一轮会读到本次提交的基线。
	port := s.peerPort()
	if port.idle == nil || !port.idle(ctx) || port.ready == nil || port.ready() != nil {
		return lifecycle.ErrChanged
	}
	if report.deletion.Kind == "group" {
		return s.commitGroupCleanup(ctx, report)
	}
	id := report.deletion.Project
	if d := report.projectDeletion; d != nil {
		id = d.Project
		// 部署端会拒绝回收项目的新关联，已开始的创建也会使此次查询失败。调用时不持项目事务或操作锁。
		impact := m.deploymentSummary(ctx, id)
		if impact == nil || impact.Instances != 0 || impact.Jobs != 0 {
			return lifecycle.ErrChanged
		}
	}
	// 即使只清理任务，预览到获得独占窗口之间也可能新增冲突或未推送修改。
	// 在外部能力返回后重读完整账本，再进入项目事务校验实际成员，避免单连接在事务内嵌套查账本。
	if report.owned.ID != id || report.ledgerHash == "" {
		return lifecycle.ErrChanged
	}
	ledger, err := s.syncImpact(ctx, report.owned)
	if err != nil {
		return err
	}
	if ledger.Digest != report.ledgerHash || ledger.Pending != 0 || ledger.Conflicts != 0 || ledger.Unconfirmed != 0 {
		return lifecycle.ErrChanged
	}
	m.opMu.Lock()
	defer m.opMu.Unlock()
	if m.activeProjectOps(id) != 0 {
		return lifecycle.ErrChanged
	}
	if _, pending, err := s.pendingRestore(ctx); err != nil || pending != "" {
		return errProjectRestoring
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	scope, err := s.scope(ctx, tx, id)
	if err != nil {
		return err
	}
	hash, err := syncer.CanonicalHash(scope)
	if err != nil {
		return err
	}
	if hash != report.scopeHash {
		return lifecycle.ErrChanged
	}
	var changes []removalChange
	expected := report.Detach + 1
	if d := report.projectDeletion; d != nil {
		expected = report.Affected
		changes, err = s.consumeProjectDeletion(ctx, tx, *d, true, nil)
	} else {
		changes, err = consumeDeletion(tx, report.deletion, true, nil)
	}
	if err != nil {
		return err
	}
	if len(changes) != expected {
		return lifecycle.ErrChanged
	}
	if err = stageDeletionBatch(tx, changes); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	// 提交后即使请求断开也要登记。失败时待办留给启动恢复，不能让用户重复执行永久清理。
	if err = s.flushRemovals(changes, nil); err != nil {
		return errors.Join(errRemovalPending, err)
	}
	return nil
}
