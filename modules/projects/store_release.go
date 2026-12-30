// 版本计划在 projects 通道按不可变内容同步。回执只用于本机防重与人工核对，不参与同步或备份。
package projects

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"dashbord/modules/projects/domain/release"
)

// decodeReleasePlan 解析 id（string）对应的原始载荷 raw（[]byte），返回 release.Plan 与校验错误。
// 同步、单条读取和快照都验证内容标识，避免已保存的回执被另一份内容继承。
func decodeReleasePlan(id string, raw []byte) (release.Plan, error) {
	var p release.Plan
	if decodePortable(raw, &p) != nil || p.Validate() != nil || p.ID() != id {
		return release.Plan{}, errors.New("版本计划无效或与标识不符")
	}
	return p, nil
}

// insertReleasePlan 使用 db（projectSyncDB，数据库或恢复事务）写入 p（release.Plan），local（bool）仅本地首次提交为真。
// 返回是否首次登记及错误。单条条件插入保证父项目存在，主键解决并发重复，不在此处登记同步。
func insertReleasePlan(db projectSyncDB, p release.Plan, local bool) (bool, error) {
	if err := p.Validate(); err != nil {
		return false, err
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return false, err
	}
	res, err := db.Exec(`INSERT INTO projects_release_plans(id,project_id,payload,needs_outbox)
 SELECT ?,id,?,? FROM projects_items WHERE id=? AND (?=0 OR recycled_at IS NULL) ON CONFLICT(id) DO NOTHING`, p.ID(), string(raw), local, p.ProjectID, local)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 1 {
		return n == 1, err
	}
	existing, err := getReleasePlan(db, p.ID())
	if err != nil {
		return false, err
	}
	if existing != p {
		return false, errors.New("本地版本计划与输入不一致")
	}
	return false, nil
}

// getReleasePlan 从 db（projectSyncDB）按 id（string）读取一条 release.Plan。
// 单次快照读取无需写锁，缺失返回 ErrNotFound，损坏或存储错误原样上报。
func getReleasePlan(db projectSyncDB, id string) (release.Plan, error) {
	var raw []byte
	err := db.QueryRow("SELECT payload FROM projects_release_plans WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return release.Plan{}, ErrNotFound
	}
	if err != nil {
		return release.Plan{}, err
	}
	return decodeReleasePlan(id, raw)
}

// releasePlans 按 project（string，空串表示导出全部）读取 []release.Plan，遇到坏记录或查询失败返回错误。
// 单个有序查询使用一致读，无需额外事务。完整导出不限制数量，也不连接本机执行流水。
func (s *Store) releasePlans(project string) ([]release.Plan, error) {
	return readReleasePlans(s.db, project)
}

// readReleasePlans 接收 db（连接池或恢复事务）和 project（项目标识，空值读取全部），返回确认计划或校验错误。
// 通过传入的查询上下文读取，避免在恢复事务中等待第二个数据库连接。
func readReleasePlans(db projectRows, project string) ([]release.Plan, error) {
	return readProjectPlans(db, project, false)
}

// readProjectPlans 以 db（连接或事务）、project（可选项目标识）及 hidden（包含回收项目）读取计划，返回完整记录或错误。
// 只有核对删除基线时按隐藏项目查询，防止把日常视图中不可见的版本计划当成不存在。
func readProjectPlans(db projectRows, project string, hidden bool) ([]release.Plan, error) {
	query := "SELECT id,project_id,payload FROM projects_release_plans"
	var args []any
	if project != "" {
		query += " WHERE project_id=?"
		if !hidden {
			query += " AND project_id IN (SELECT id FROM projects_live_items)"
		}
		args = append(args, project)
	}
	rows, err := db.Query(query+" ORDER BY rowid DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	plans := []release.Plan{}
	for rows.Next() {
		var id, owner string
		var raw []byte
		if err := rows.Scan(&id, &owner, &raw); err != nil {
			return nil, err
		}
		p, err := decodeReleasePlan(id, raw)
		if err != nil {
			return nil, err
		}
		// 内容摘要只能证明计划本身未变。索引归属损坏时禁止把其他项目正文带入预览或整机导出。
		if p.ProjectID != owner {
			return nil, errors.New("版本计划的项目归属不一致")
		}
		plans = append(plans, p)
	}
	return plans, rows.Err()
}

// releaseReceipt 表示本机对一个项目、目标和版本最后确认的事实。平台请求发出前先占用 pending。
type releaseReceipt struct {
	PlanID        string
	Local, Remote bool
	Platform      string
}

// releaseReceipt 按 key（string，执行目标与版本的摘要）读取本机 releaseReceipt，首次执行返回零值。
// 单条只读操作无须事务。读失败必须中止，不能将未知状态当作首次执行。
func (s *Store) releaseReceipt(key string) (releaseReceipt, error) {
	var r releaseReceipt
	err := s.db.QueryRow("SELECT plan_id,local_tag,remote_tag,platform FROM projects_release_receipts WHERE target_key=?", key).Scan(&r.PlanID, &r.Local, &r.Remote, &r.Platform)
	if errors.Is(err, sql.ErrNoRows) {
		return r, nil
	}
	return r, err
}

// recordReleaseReceipt 按 key（string）将 before、after（releaseReceipt）作条件更新，返回并发冲突或存储错误。
// 单条原子语句在平台调用前提交，不持有跨网络事务。
// 本机成功核实的步骤才推进时间，平台请求占位和拒绝回退保留此前标签的核实时刻。进程退出或响应丢失时保留 pending，禁止直接重发。
func (s *Store) recordReleaseReceipt(key string, before, after releaseReceipt) error {
	var result sql.Result
	var err error
	if before.PlanID == "" {
		result, err = s.db.Exec("INSERT INTO projects_release_receipts(target_key,plan_id,local_tag,remote_tag,platform,verified_at) VALUES(?,?,?,?,?,strftime('%Y-%m-%dT%H:%M:%fZ','now')) ON CONFLICT DO NOTHING", key, after.PlanID, after.Local, after.Remote, after.Platform)
	} else {
		verified := after.Local && (before == after || before.PlanID != after.PlanID || !before.Local || after.Remote && !before.Remote || after.Platform == "done")
		result, err = s.db.Exec(`UPDATE projects_release_receipts SET plan_id=?,local_tag=?,remote_tag=?,platform=?,
  verified_at=CASE WHEN ? THEN strftime('%Y-%m-%dT%H:%M:%fZ','now') ELSE verified_at END
  WHERE target_key=? AND plan_id=? AND local_tag=? AND remote_tag=? AND platform=?`, after.PlanID, after.Local, after.Remote, after.Platform, verified, key, before.PlanID, before.Local, before.Remote, before.Platform)
	}
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("发布回执已变化，请重新核对")
	}
	return nil
}

// syncDeleteReleasePlan 接收 id（远端发布计划标识），返回关联校验与事务错误。
// 与本机删除共用事务边界。重复投递不重复发布事件，也不写入本机待办或出站。
func (s *Store) syncDeleteReleasePlan(id string) error {
	return s.removeOwned("release_plan", id, remoteRemoval)
}

// saveReleasePlan 接收 p（release.Plan），返回本次是否登记了本地变更与错误。
// 内核出站与业务表不能共用事务。首次插入原子设置待登记标记，异常后只在用户再次确认时补登记，
// 绝不因修复同步自动触发发布。远端合入和快照恢复不经过此入口。
func (s *Store) saveReleasePlan(p release.Plan) (bool, error) {
	if err := s.beginProjectWrite(); err != nil {
		return false, err
	}
	defer s.endProjectWrite()
	if _, err := insertReleasePlan(s.db, p, true); err != nil {
		return false, err
	}
	var pending bool
	if err := s.db.QueryRow("SELECT needs_outbox FROM projects_release_plans WHERE id=?", p.ID()).Scan(&pending); err != nil {
		return false, err
	}
	if !pending {
		return false, nil
	}
	if err := s.RecordSyncChange(SyncModProjects, "release_plan", p.ID(), false); err != nil {
		return false, errors.New("已保存计划但未登记同步，未开始发布")
	}
	result, err := s.db.Exec("UPDATE projects_release_plans SET needs_outbox=0 WHERE id=? AND needs_outbox=1", p.ID())
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return false, err
	}
	if n != 1 {
		return false, errors.New("版本计划登记状态已改变，请重新确认")
	}
	return true, nil
}

// updatePlatformReceipt 接收 ctx（请求期限）、project（绑定快照）、p（不可变计划）、before（原回执）和 next（待核对或完成）。
// 返回状态的写入结果。单条条件更新同时检查可见项目、计划原文、标签与旧回执，防止查询期间发生回收、
// 改绑、恢复或并发续办后误写成功。只更新本机历史，无需另取写锁或写同步出站。
func (s *Store) updatePlatformReceipt(ctx context.Context, project *Project, p release.Plan, before releaseReceipt, next string) error {
	// 只有首次创建才能登记未决状态。查询缺失、并发回执已经完成时均禁止再次占用并发送。
	if next != "done" && (next != "pending" || before.Platform != "") {
		return errors.New("不能重复登记平台请求")
	}
	if !p.Create || !before.Local || !before.Remote || before.PlanID != p.ID() || p.ProjectID != project.ID ||
		(before.Platform != "" && before.Platform != "pending" && before.Platform != "done") {
		return errors.New("平台回执与计划不一致，请刷新后核对")
	}
	payload, err := json.Marshal(p)
	if err != nil {
		return err
	}
	key := releaseDigest("projects.release.receipt.v1", p.Target, p.Version)
	res, err := s.db.ExecContext(ctx, `UPDATE projects_release_receipts SET platform=?10,
 verified_at=CASE WHEN ?10='done' THEN strftime('%Y-%m-%dT%H:%M:%fZ','now') ELSE verified_at END
 WHERE target_key=?1 AND plan_id=?2 AND local_tag=1 AND remote_tag=1 AND platform=?3
 AND EXISTS (SELECT 1 FROM projects_release_plans v JOIN projects_live_items pr ON pr.id=v.project_id
 WHERE v.id=?2 AND v.project_id=?4 AND v.payload=?5 AND pr.local_dir=?6 AND pr.git_account_id=?7
 AND pr.repo_remote=?8 AND pr.github_repo=?9)`,
		key, before.PlanID, before.Platform, project.ID, string(payload), project.LocalDir, project.GitAccountID, project.RepoRemote, project.GithubRepo, next)
	if err != nil {
		return errors.New("本机平台回执未写入，请刷新后重新核对")
	}
	if count, err := res.RowsAffected(); err != nil || count != 1 {
		return errors.New("计划、项目绑定或本机回执已变化，请刷新后核对")
	}
	return nil
}
