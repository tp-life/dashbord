// 项目回收用例只拥有项目和计划的可见性。部署、仓库文件、关联笔记与运行进程不在写入范围内。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"dashbord/modules/projects/domain/lifecycle"
	"github.com/google/uuid"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/syncer"
)

// projectScope 保存一次事务快照的身份与行版本。成员清单写入便携批次，版本只用于当前确认。
type projectScope struct {
	ID           string
	Name         string
	NoteID       string
	AccountID    string
	Updated      time.Time
	Batch        *lifecycle.ProjectBatch
	Members      []lifecycle.Member
	Versions     []string
	States       []*lifecycle.State
	Unregistered [][2]string
	Scripts      int
	Archived     bool
}

// decodeProjectBatch 接收 raw（数据库 JSON），返回有效批次或不兼容错误。未回收项目不生成初始版本。
func decodeProjectBatch(raw string) (*lifecycle.ProjectBatch, error) {
	if raw == "" {
		return nil, nil
	}
	var b lifecycle.ProjectBatch
	if json.Unmarshal([]byte(raw), &b) != nil {
		return nil, lifecycle.ErrInvalid
	}
	return &b, b.Validate()
}

// scope 在 tx（*sql.Tx）内读取项目 id（string）与所有关联，ctx 控制取消。返回范围或读取、格式错误。
// 一次只持有一个游标，避免单连接自锁。原表包括独立回收的子项，按类型和稳定标识排序保证复核不受查询计划影响。
func (s *Store) scope(ctx context.Context, tx *sql.Tx, id string) (projectScope, error) {
	scope := projectScope{ID: id}
	var raw, scripts string
	var pending bool
	// 必须在同一快照中取得 updated_at。回收确认以该版本检测预览后发生的并发编辑，不能用生命周期日期替代。
	err := tx.QueryRowContext(ctx, "SELECT name,note_id,git_account_id,updated_at,lifecycle_json,scripts_json,archived,recycle_pending_at IS NOT NULL FROM projects_items WHERE id=?", id).Scan(&scope.Name, &scope.NoteID, &scope.AccountID, &scope.Updated, &raw, &scripts, &scope.Archived, &pending)
	if errors.Is(err, sql.ErrNoRows) {
		return scope, ErrNotFound
	}
	if err != nil {
		return scope, err
	}
	if scope.Batch, err = decodeProjectBatch(raw); err != nil {
		return scope, err
	}
	// 出站登记中断时，内核账本尚无对应行。把本机待登记标志并入统计，不能让预览看上去已同步。
	if pending {
		scope.Unregistered = append(scope.Unregistered, [2]string{"project", id})
	}
	// 脚本配置加密存放，仅获取数量。明文、命令与环境变量都不进入确认摘要或回收关系清单。
	var definitions []json.RawMessage
	if err = s.unmarshalProtectedJSON(scripts, &definitions); err != nil {
		return scope, err
	}
	scope.Scripts = len(definitions)
	rows, err := tx.QueryContext(ctx, `SELECT 'task' kind,id,coalesce(milestone_id,''),coalesce(iteration_id,''),lifecycle_json,CAST(updated_at AS TEXT),recycle_pending_at IS NOT NULL FROM projects_tasks WHERE project_id=?
 UNION ALL SELECT 'milestone',id,'','',lifecycle_json,CAST(updated_at AS TEXT),recycle_pending_at IS NOT NULL FROM projects_milestones WHERE project_id=?
 UNION ALL SELECT 'iteration',id,'','',lifecycle_json,CAST(updated_at AS TEXT),recycle_pending_at IS NOT NULL FROM projects_iterations WHERE project_id=?
 UNION ALL SELECT 'requirement',id,'','',lifecycle_json,CAST(updated_at AS TEXT),recycle_pending_at IS NOT NULL FROM projects_requirements WHERE project_id=?
 UNION ALL SELECT 'release_plan',id,'','','','',needs_outbox FROM projects_release_plans WHERE project_id=?
 UNION ALL SELECT 'run_profile',id,'','','','',needs_outbox FROM projects_run_profiles WHERE project_id=?
 UNION ALL SELECT 'workflow',id,'','','','',needs_outbox FROM projects_workflows WHERE project_id=? ORDER BY kind,id`, id, id, id, id, id, id, id)
	if err != nil {
		return scope, err
	}
	defer rows.Close()
	for rows.Next() {
		var item lifecycle.Member
		// 版本只用于比较同一设备的两次读取。显式转文本避免联合查询丢失时间类型，内容寻址的版本计划由标识判定变化。
		var at string
		if err = rows.Scan(&item.Kind, &item.ID, &item.Milestone, &item.Iteration, &raw, &at, &pending); err != nil {
			return scope, err
		}
		state, err := readLifecycle(raw)
		if err != nil {
			return scope, err
		}
		if state != nil && state.RecycledAt != nil {
			item.Independent = state.Batch
		}
		if pending {
			scope.Unregistered = append(scope.Unregistered, [2]string{item.Kind, item.ID})
		}
		scope.Members = append(scope.Members, item)
		scope.Versions = append(scope.Versions, at)
		scope.States = append(scope.States, state)
	}
	return scope, rows.Err()
}

// deploymentImpact 是由项目端定义的版本化计数。缺席、无权或数据不完整时响应为空，禁止将未知解释为零。
type deploymentImpact struct {
	Version   int `json:"version"`
	Instances int `json:"instances"`
	Running   int `json:"running"`
	Unknown   int `json:"unknown"`
	Jobs      int `json:"jobs"`
}

// deploymentSummary 用 ctx（请求上下文）为 id（项目标识）请求授权摘要，返回计数或 nil。
// 外部端口不在项目事务内调用。两秒后只降级到未核实提示，不自动重试，不发起实例操作。
func (m *Module) deploymentSummary(ctx context.Context, id string) *deploymentImpact {
	if m.Broker == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	raw, err := json.Marshal(map[string]string{"project_id": id})
	if err != nil {
		return nil
	}
	res, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), "deploy.project_impact.v1", json.RawMessage(raw))
	data, ok := res.([]byte)
	d := deploymentImpact{Instances: -1, Running: -1, Unknown: -1, Jobs: -1}
	if err != nil || !ok || !decodeProjectMessage(data, &d) || d.Version != 1 || d.Jobs < 0 || d.Running < 0 || d.Unknown < 0 || d.Running > d.Instances || d.Unknown > d.Instances-d.Running {
		return nil
	}
	return &d
}

// projectImpact 是浏览器可见的只读预检摘要。项目批次仅在恢复时提供，状态与数量均不含凭据或私有路径。
type projectImpact struct {
	ID           string            `json:"id"`
	Name         string            `json:"name"`
	Updated      time.Time         `json:"updated_at"`
	Batch        string            `json:"batch,omitempty"`
	Archived     bool              `json:"archived"`
	Tasks        int               `json:"tasks"`
	Iterations   int               `json:"iterations"`
	Requirements int               `json:"requirements"`
	Milestones   int               `json:"milestones"`
	Workflows    int               `json:"workflows"`
	Profiles     int               `json:"profiles"`
	Plans        int               `json:"plans"`
	Scripts      int               `json:"scripts"`
	Independent  int               `json:"independent"`
	Changed      int               `json:"changed"`
	Pending      int               `json:"pending"`
	Conflicts    int               `json:"conflicts"`
	Active       int               `json:"active"`
	References   projectReferences `json:"references"`
	Deployment   *deploymentImpact `json:"deployment"`
	Token        string            `json:"token"`
}

// scopeLedger 只保存预检需要的计数和摘要，逐项基线及冲突正文不会返回浏览器。
type scopeLedger struct {
	Pending, Conflicts, Unconfirmed int
	Digest                          string
}

// syncImpact 接收 ctx（请求上下文）与 scope（项目事务快照），返回本机修改、未解决冲突、缺失基线及摘要或账本读取错误。
// 出站和脏基线可能同时指向同一对象。只按当前项目拥有的类型与标识去重，不读取其他业务模块私表。
func (s *Store) syncImpact(ctx context.Context, scope projectScope) (scopeLedger, error) {
	owned := map[[2]string]bool{{"project", scope.ID}: true}
	for _, m := range scope.Members {
		owned[[2]string{m.Kind, m.ID}] = true
	}
	return s.ownedLedger(ctx, owned, scope.Unregistered)
}

// ownedLedger 按 ctx（请求上下文）、owned（实体类型与标识的集合）和 unregistered（待登记记录）返回账本统计或读取错误。
// 项目和组沿用相同的冲突、副本和脏记录规则。所有读取在业务事务外进行，避免单连接嵌套访问。
func (s *Store) ownedLedger(ctx context.Context, owned map[[2]string]bool, unregistered [][2]string) (scopeLedger, error) {
	dirty := map[[2]string]bool{}
	for _, key := range unregistered {
		dirty[key] = true
	}
	rows, err := s.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		return scopeLedger{}, err
	}
	for _, r := range rows {
		key := [2]string{r.EntityType, r.EntityID}
		if owned[key] {
			dirty[key] = true
		}
	}
	states, err := s.wb.ListSyncStates(SyncModProjects)
	if err != nil {
		return scopeLedger{}, err
	}
	hashes := map[string]string{}
	for _, r := range states {
		key := [2]string{r.EntityType, r.EntityID}
		if !owned[key] {
			continue
		}
		// 只承认已合入的有效基线。缺失、已删除或未确认的记录不能被本地当前正文替代。
		if !r.Deleted && r.BaseHash != "" && r.BaseHash != "deleted" && r.BaseHLC != "" {
			hashes[r.EntityType+"/"+r.EntityID] = r.BaseHash
		}
		if r.LocalDirty {
			dirty[key] = true
		}
	}
	conflicts, err := s.requiredConflicts(ctx)
	if err != nil {
		return scopeLedger{}, err
	}
	open := 0
	for _, r := range conflicts {
		if owned[[2]string{r.EntityType, r.EntityID}] || owned[[2]string{r.EntityType, r.CopyID}] {
			open++
		}
	}
	digest, err := syncer.CanonicalHash(hashes)
	return scopeLedger{len(dirty), open, len(owned) - len(hashes), digest}, err
}

// activeProjectOps 按 id（项目标识）统计本机 Git、发布、克隆和脚本任务，返回数量，无错误。
// 调用方持有 opMu 保护启动窗口。克隆和脚本分别复制状态，不嵌套持有两个运行器的锁。
func (m *Module) activeProjectOps(id string) int {
	n := 0
	if m.busy[id] != "" {
		n++
	}
	m.clones.mu.Lock()
	if m.clones.activeProjects[id] {
		n++
	}
	m.clones.mu.Unlock()
	for _, r := range m.projectRuns(id) {
		if r.Status == "running" {
			n++
		}
	}
	return n
}

// previewProject 接收 ctx（上下文）、id（项目标识）和 window（本机确认窗口），返回脱敏影响、范围摘要及查询错误。
// 先释放业务连接再读取账本和外部能力。确认时重做全部预检，写事务中再校验原始成员及版本。
func (m *Module) previewProject(ctx context.Context, id string, window confirmationWindow) (projectImpact, string, error) {
	var out projectImpact
	if !window.current(m.st) {
		return out, "", errRemovalConflict
	}
	tx, err := m.st.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return out, "", err
	}
	defer tx.Rollback()
	scope, err := m.st.scope(ctx, tx, id)
	if err != nil {
		return out, "", err
	}
	if err = tx.Commit(); err != nil {
		return out, "", err
	}
	digest, err := syncer.CanonicalHash(scope)
	if err != nil {
		return out, "", err
	}
	out = projectImpact{ID: id, Name: scope.Name, Updated: scope.Updated, Archived: scope.Archived, Scripts: scope.Scripts}
	if scope.Batch != nil && scope.Batch.RecycledAt != nil {
		out.Batch = scope.Batch.Batch
		out.Changed = scope.Batch.Differences(scope.Members)
	}
	for _, r := range scope.Members {
		if r.Independent != "" {
			out.Independent++
			continue
		}
		switch r.Kind {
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
	ledger, err := m.st.syncImpact(ctx, scope)
	if err != nil {
		return out, "", err
	}
	out.Pending, out.Conflicts = ledger.Pending, ledger.Conflicts
	m.opMu.Lock()
	out.Active = m.activeProjectOps(id)
	m.opMu.Unlock()
	out.Deployment = m.deploymentSummary(ctx, id)
	out.References = m.referenceImpact(ctx, scope)
	// 外部能力查询可能跨越一次还原。核对原代次后才签发窗口摘要，业务范围仍由写事务独立比较。
	if !window.current(m.st) {
		return projectImpact{}, "", errRemovalConflict
	}
	version, err := syncer.CanonicalHash(struct {
		Scope  string
		Impact projectImpact
	}{digest, out})
	if err != nil {
		return projectImpact{}, "", err
	}
	out.Token = projectWindowScope("project-recycle/v1", id, window.reader, version)
	return out, digest, nil
}

// changeProject 接收 ctx（上下文）、id（项目标识）、token（已预览摘要）、batch（恢复批次，回收为空）、window（本机确认窗口）。
// 返回版本冲突、运行阻塞、写入或提交后登记错误。只改变父项的生命周期，绝不发布 projects.deleted。
func (m *Module) changeProject(ctx context.Context, id, token, batch string, window confirmationWindow) error {
	if err := m.st.beginProjectWrite(); err != nil {
		return err
	}
	defer m.st.endProjectWrite()
	impact, digest, err := m.previewProject(ctx, id, window)
	if err != nil {
		return err
	}
	if impact.Token != token || impact.Batch != batch {
		return errRemovalConflict
	}
	if batch == "" && (impact.Active != 0 || (impact.Deployment != nil && impact.Deployment.Jobs != 0)) {
		return errProjectBusy
	}
	s := m.st
	s.removalMu.Lock()
	defer s.removalMu.Unlock()
	// 只对本机项目启动与确认提交串行化。部署保持独立，状态变化不会触发停止、解绑或级联删除。
	m.opMu.Lock()
	item, err := m.commitProjectBatch(ctx, id, digest, batch)
	m.opMu.Unlock()
	if err != nil {
		return err
	}
	// 生命周期变更已经落库。立即使本机在途取材和旧确认失效，即使后续同步登记失败或项目马上恢复也不续传。
	s.aiRuns.cancel(id)
	if err = s.flushRecycle(item, nil); err != nil {
		return errors.Join(errRecyclePending, err)
	}
	return nil
}

var errProjectBusy = errors.New("项目仍有操作执行中，请等任务结束后重新预览")

// commitProjectBatch 在 ctx（请求上下文）内核对 id、digest、batch（目标、范围摘要、恢复批次）。
// 返回已提交的本机待登记项或错误。调用方持有操作锁，业务数据和待登记时间同事务提交，写锁竞争时不重试。
func (m *Module) commitProjectBatch(ctx context.Context, id, digest, batch string) (recycleReceipt, error) {
	var item recycleReceipt
	if batch == "" && m.activeProjectOps(id) > 0 {
		return item, errProjectBusy
	}
	tx, err := m.st.db.BeginTx(ctx, nil)
	if err != nil {
		return item, err
	}
	defer tx.Rollback()
	scope, err := m.st.scope(ctx, tx, id)
	if err != nil {
		return item, err
	}
	actual, err := syncer.CanonicalHash(scope)
	if err != nil {
		return item, err
	}
	if actual != digest {
		return item, errRemovalConflict
	}
	now := time.Now().UTC()
	next, err := scope.Batch.Change(batch, uuid.NewString(), now, scope.Members)
	if err != nil {
		return item, err
	}
	raw, err := json.Marshal(next)
	if err != nil {
		return item, err
	}
	res, err := tx.ExecContext(ctx, "UPDATE projects_items SET lifecycle_json=?,updated_at=?,recycle_pending_at=? WHERE id=?", string(raw), now, now, id)
	if err != nil {
		return item, err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return item, errRemovalConflict
	}
	if err = tx.Commit(); err != nil {
		return item, err
	}
	return recycleReceipt{"project", id, string(raw), now}, nil
}

// projectVisible 按 id（项目标识）只读检查能否启动新的本机操作，返回是否可见。查询失败同样拒绝启动。
// 调用方已取得本机启动锁，仅执行主键查询。锁不会跨越后续网络任务。
func (s *Store) projectVisible(id string) bool {
	var found bool
	return s.db.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_live_items WHERE id=?)", id).Scan(&found) == nil && found
}
