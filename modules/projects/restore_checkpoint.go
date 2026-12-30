// 项目恢复按所有者分阶段提交。持久标记与项目修改原子写入，所有者和同步账本给出完整回执后才能解除暂停。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"dashbord/modules/projects/domain/recovery"
	"github.com/tp-life/workbench/syncer"
)

var errRestorePending = errors.New("项目恢复尚未完成，已暂停项目同步，请重新核对来源或本机安全副本")

// PendingRestoreV1 接收 ctx（查询上下文），返回首次中断前的副本编号、当前恢复编号及读取错误。
// 单条只读查询不持有额外写锁。连续恢复失败时仍可从最早的完整现场开始核对。
func (a *ProjectsAdapter) PendingRestoreV1(ctx context.Context) (string, string, error) {
	return a.st.pendingRestore(ctx)
}

// pendingRestore 接收 ctx（操作上下文），在同一只读快照返回原件编号、最近尝试编号或读取错误。
// 前者供重试定位，后者每次写入都会变化，用来使旧页面的确认失效。
func (s *Store) pendingRestore(ctx context.Context) (string, string, error) {
	var id, checkpoint string
	err := s.db.QueryRowContext(ctx, "SELECT original_guard,checkpoint FROM projects_restore_pending WHERE singleton=1").Scan(&id, &checkpoint)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", nil
	}
	if err != nil || id == "" || checkpoint == "" {
		return "", "", errRestorePending
	}
	return id, checkpoint, nil
}

// requireRestoreComplete 接收 ctx（操作上下文），无中断时返回 nil。标记存在或无法查询时拒绝同步与普通归档。
func (a *ProjectsAdapter) requireRestoreComplete(ctx context.Context) error {
	id, _, err := a.PendingRestoreV1(ctx)
	if err != nil || id != "" {
		return errRestorePending
	}
	return nil
}

// ArmRestoreV1 接收 ctx（请求上下文）、id（已验证的本机副本编号）、reviewed（是否核对过来源摘要）、read（重读原件的函数）与 beforeReset（可选的远端账本复核函数），返回绑定错误或 nil。
// 此处仅写入本次请求，正式的持久暂停在项目写事务内登记。项目校验失败不应使整个模块无故暂停。
func (a *ProjectsAdapter) ArmRestoreV1(ctx context.Context, id string, reviewed bool, read func(context.Context) ([]syncer.ChangeRecord, error), beforeReset func(context.Context) error) error {
	s, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if s == nil || s.owned == nil || s.checkpoint != "" || id == "" || read == nil {
		return errors.New("本机恢复保护范围未就绪")
	}
	s.checkpoint = id
	s.reviewed = reviewed
	s.readGuard = read
	s.beforeReset = beforeReset
	return nil
}

const pendingScopeSQL = "SELECT affected_json,ledger_pending FROM projects_restore_pending WHERE singleton=1"

// restoreScope 读取 row（单行查询结果），按 plan（可选的局部范围）核对中断记录，返回原身份集合、旧账本是否待核实和读取或范围错误。
// 预览用只读查询，写入时在项目事务中重复核对。上次补齐的父项可复用，但不能顺带确认其他记录或清除账本暂停。
func restoreScope(row *sql.Row, plan *recovery.Selection) ([]recovery.Key, bool, error) {
	var raw string
	var uncertain bool
	var keys []recovery.Key
	err := row.Scan(&raw, &uncertain)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil || (plan != nil && uncertain) || json.Unmarshal([]byte(raw), &keys) != nil {
		return nil, false, errRestorePending
	}
	if plan != nil {
		for _, key := range keys {
			if !plan.Write[key] && !plan.Reuse[key] {
				return nil, false, errors.New("上次中断还涉及其他记录，请先重新核对原范围或完整副本")
			}
		}
	}
	return keys, uncertain, nil
}

// stageRestore 接收 tx（项目写事务）和 rows（本次来源记录），返回读取或登记错误。
// 保留上次中断涉及的标识，重试时即使正文相同也能补发未完成的本机登记。记录标识不代表删除授权。
func (s *restoreSession) stageRestore(tx *sql.Tx, rows []syncer.ChangeRecord) error {
	s.previous = map[recovery.Key]bool{}
	keys, uncertain, err := restoreScope(tx.QueryRow(pendingScopeSQL), s.selection)
	if err != nil {
		return err
	}
	s.priorLedgerPending = uncertain
	for _, key := range keys {
		s.previous[key] = true
	}
	for _, row := range rows {
		if row.Deleted || row.EntityType == "git_account" {
			continue
		}
		k := recovery.Key{Kind: row.EntityType, ID: row.EntityID}
		if !s.previous[k] {
			keys = append(keys, k)
		}
	}
	raw, err := json.Marshal(keys)
	if err != nil {
		return err
	}
	// 冲突更新保留第一次的原件编号。完成回执只允许移除本次编号，过期调用不能解除后续失败的暂停。
	_, err = tx.Exec(`INSERT INTO projects_restore_pending(singleton,checkpoint,original_guard,affected_json) VALUES(1,?,?,?)
 ON CONFLICT(singleton) DO UPDATE SET checkpoint=excluded.checkpoint,affected_json=excluded.affected_json`, s.checkpoint, s.checkpoint, string(raw))
	if err != nil {
		return errRestorePending
	}
	s.source = rows
	return nil
}

// RestoreLedgerRolledBackV1 接收 ctx（原恢复请求），返回回滚回执写入或请求失效错误。
// 宿主明确确认账本事务回滚时，仅撤销此次新增的待核实标记。保留首次现场和暂停，等待用户选择恢复方式。
// 之前已有未核实提交时，本次回滚无法证明旧账本是否完整，必须继续等待远端恢复成功。
func (a *ProjectsAdapter) RestoreLedgerRolledBackV1(ctx context.Context) error {
	s, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if s == nil || !s.applied || s.beforeReset == nil || s.checkpoint == "" {
		return errRestorePending
	}
	s.applied = false
	if s.priorLedgerPending {
		return errRestorePending
	}
	// 单条条件更新自带事务。旧尝试的回滚回执不能覆盖另一请求已经提交的中断现场。
	res, err := a.st.db.ExecContext(ctx, "UPDATE projects_restore_pending SET ledger_pending=0 WHERE singleton=1 AND checkpoint=? AND ledger_pending=1", s.checkpoint)
	if err != nil {
		return errRestorePending
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return errRestorePending
	}
	return nil
}

// FinishRestoreV1 接收 ctx（原恢复上下文）和 local（是否按本机修改登记），返回核对、登记或条件删除错误。
// 远端恢复由宿主检查既有基线重设。本机副本及选择性恢复按当前内容登记修改，不对远端合入重新发出事件。
func (a *ProjectsAdapter) FinishRestoreV1(ctx context.Context, local bool) error {
	s, _ := ctx.Value(projectRestorePolicy{a}).(*restoreSession)
	if s == nil || !s.applied || s.checkpoint == "" || local != (s.beforeReset == nil) {
		return errRestorePending
	}
	if local {
		if err := a.recordLocalRestore(ctx, s); err != nil {
			return err
		}
	}
	// 仅清除本请求持有的暂停标记。任一失败都留待用户重新预览，绝不按固定时间自动放行。
	res, err := a.st.db.ExecContext(ctx, "DELETE FROM projects_restore_pending WHERE singleton=1 AND checkpoint=? AND (ledger_pending=0 OR ?=0)", s.checkpoint, boolToInt(local))
	if err != nil {
		return errRestorePending
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		// 本机副本只含业务记录，不能证明上一次远端恢复的游标已完整提交。必须由下一次远端恢复回执解除暂停。
		if local && err == nil && n == 0 {
			return errors.New("本机内容已恢复，项目同步仍暂停。请重新核对并完成远端恢复，确认同步进度")
		}
		return errRestorePending
	}
	s.applied = false
	return nil
}

// confirmRestore 接收 ctx（恢复上下文）与 s（可选会话），返回内容或账本核对错误。
// 经确认的远端来源需要在返回宿主之前完成核对，防止错误回执触发基线重置。本机恢复另在登记出站之前复核。
func (a *ProjectsAdapter) confirmRestore(ctx context.Context, s *restoreSession) error {
	if s == nil {
		return nil
	}
	if s.beforeReset != nil {
		if s.reviewed {
			if _, _, err := a.verifyRestored(ctx, s); err != nil {
				return err
			}
		}
		// 接下来宿主将独立提交同步账本。先持久记录尚未确认的状态，进程重启或本机副本重试不能误解除暂停。
		// 条件更新只匹配当前尝试，单条语句无需另开事务。先检查队列，避免已知并发写入时进入重置阶段。
		if err := s.beforeReset(ctx); err != nil {
			return err
		}
		res, err := a.st.db.ExecContext(ctx, "UPDATE projects_restore_pending SET ledger_pending=1 WHERE singleton=1 AND checkpoint=?", s.checkpoint)
		if err != nil {
			return errRestorePending
		}
		if n, err := res.RowsAffected(); err != nil || n != 1 {
			return errRestorePending
		}
	}
	s.applied = true
	return nil
}

// verifyRestored 接收 ctx（上下文）和 s（已写入的恢复请求），返回来源、实际可导出的记录及核对错误。
// 沿用预览的凭据权限和归属规则。禁止用提交数量代替内容回读，本机独有项可保留，来源中的有效项必须已存在且相同。
func (a *ProjectsAdapter) verifyRestored(ctx context.Context, s *restoreSession) ([]recovery.Item, []recovery.Item, error) {
	current, err := a.ExportAll(ctx, syncer.ExportOpts{IncludeCredentials: true})
	if err != nil {
		return nil, nil, errRestorePending
	}
	source, err := a.restoreItems(ctx, s.source)
	if err != nil {
		return nil, nil, errRestorePending
	}
	actual, err := a.restoreItems(ctx, current)
	if err != nil {
		return nil, nil, errRestorePending
	}
	compare := recovery.Compare
	if s.selection != nil {
		compare = recovery.CompareSelection
	}
	report, err := compare(source, actual, s.allowed)
	if err != nil || len(report.Blockers) > 0 {
		return nil, nil, errRestorePending
	}
	for _, r := range report.Rows {
		if r.Add != 0 || r.Replace != 0 {
			return nil, nil, errors.New("恢复后的项目内容与副本不一致，已暂停同步，请重新核对")
		}
	}
	return source, actual, nil
}

// registeredChanges 接收 s（项目仓储），返回已完整登记的现存记录集合或账本读取错误。
// 重试时出站和脏标记可能只成功了一项。仅在最后一次登记不是删除且逻辑时钟一致时才可复用。
// 两次读取不持有业务锁，若读到并发变动则宁可重新登记，也不能把半次登记当成成功。
func (s *Store) registeredChanges() (map[recovery.Key]bool, error) {
	rows, err := s.wb.ListSyncOutbox(SyncModProjects)
	if err != nil {
		return nil, errRestorePending
	}
	last := map[recovery.Key]string{}
	for _, row := range rows {
		k := recovery.Key{Kind: row.EntityType, ID: row.EntityID}
		if row.Deleted {
			delete(last, k)
		} else {
			last[k] = row.HLC
		}
	}
	states, err := s.wb.ListSyncStates(SyncModProjects)
	if err != nil {
		return nil, errRestorePending
	}
	registered := map[recovery.Key]bool{}
	for _, st := range states {
		k := recovery.Key{Kind: st.EntityType, ID: st.EntityID}
		if st.LocalDirty && !st.Deleted && st.LocalHLC != "" && st.LocalHLC == last[k] {
			registered[k] = true
		}
	}
	return registered, nil
}

// recordLocalRestore 接收 ctx（上下文）和 s（已提交的本机恢复请求），返回核验、查询或出站登记错误。
// 按稳定身份登记有变化的行和前次中断涉及的现存行。仅本机存在的其他记录保持原状，缺项不生成墓碑。
func (a *ProjectsAdapter) recordLocalRestore(ctx context.Context, s *restoreSession) error {
	source, actual, err := a.verifyRestored(ctx, s)
	if err != nil {
		return err
	}
	var registered map[recovery.Key]bool
	if len(s.previous) > 0 {
		registered, err = a.st.registeredChanges()
		if err != nil {
			return err
		}
	}
	requested := map[recovery.Key]bool{}
	for _, item := range source {
		if !item.Skip {
			requested[item.Key] = true
		}
	}
	for _, item := range actual {
		// 恢复的永久清理基线由下次设备同步独立交换，不能生成一条普通任务修改。
		if isPlanDeletion(item.Kind) {
			continue
		}
		before := s.owned[item.Key]
		if item.Kind == "deployment" || item.Kind == "deploy_environment" {
			before = s.deployments[item.ID]
		}
		// 新变化需要新的逻辑时钟。上一轮已登记且本次未改变的内容无需再追加同一行。
		changed := requested[item.Key] && before != item.Full
		if !changed && (!s.previous[item.Key] || registered[item.Key]) {
			continue
		}
		if ctx.Err() != nil {
			return errRestorePending
		}
		if err := a.st.RecordSyncChange(SyncModProjects, item.Kind, item.ID, false); err != nil {
			return errRestorePending
		}
	}
	return nil
}
