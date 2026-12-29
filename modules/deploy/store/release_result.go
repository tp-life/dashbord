// 发布执行流水属于本机。仅已确认的远端实例版本与部署时间沿用 projects/deployment 同步和备份。
package deploystore

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"dashbord/modules/deploy/domain/delivery"
)

// requireReleaseWrite 检查条件更新结果 res（sql.Result）和数据库错误 err（error）。
// 返回原始写入错误或失效错误。删除、重复结束和并发改变指向均不能冒充成功。
func requireReleaseWrite(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return errors.New("发布流水或实例已变化，需要重新核实")
	}
	return nil
}

// BindRelease 在目标发生变更前固化 r（Release）中的版本和产物，返回写入或并发冲突错误。
// 单条条件更新已具备原子性，不跨网络操作持有数据库锁。已结束或已绑定的记录不可重新指定。
func (s *Store) BindRelease(r Release) error {
	return requireReleaseWrite(s.db.Exec(`UPDATE releases SET artifact_id=?,version=?,log_output=?
 WHERE id=? AND deployment_id=? AND status='running' AND finished_at IS NULL AND artifact_id='' AND version='' AND log_output=''`,
		r.ArtifactID, r.Version, r.LogOutput, r.ID, r.DeploymentID))
}

// FinishRelease 持久化 r（Release 终态）、dep（Deployment 初始快照）与 runtime（可选 *delivery.Runtime）。
// 返回已提交记录及错误。事务失败返回空记录，提交后同步登记失败同时返回记录和错误，禁止因此重试远端动作。
func (s *Store) FinishRelease(r Release, dep Deployment, runtime *delivery.Runtime) (*Release, error) {
	if r.DeploymentID != dep.ID || r.Status != "success" && r.Status != "failed" && r.Status != "unverified" {
		return nil, errors.New("发布终态或实例不合法")
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 更新先取得 SQLite 写锁，再检查开始时的实例身份与上次确认版本，避免覆盖另一执行器或同步刚写入的指向。
	if err := requireReleaseWrite(tx.Exec(`UPDATE releases SET status=?,log_output=?,finished_at=?
 WHERE id=? AND deployment_id=? AND status='running' AND finished_at IS NULL AND artifact_id=? AND version=?`,
		r.Status, r.LogOutput, now, r.ID, dep.ID, r.ArtifactID, r.Version)); err != nil {
		return nil, err
	}
	if r.Status == "unverified" && runtime == nil {
		// 上一次完整提交可能因为实例写入失败而撤销。仅标记仍指向原版本的实例，避免覆盖并发发布。
		// 若实例行已经改变，允许单独保存本次执行证据，不能因为旧快照失效丢失流水。
		if _, err := tx.Exec(`UPDATE deployments SET runtime_status='unknown',last_status_msg='发布记录异常，实际状态待核实'
   WHERE id=? AND project_id=? AND host_id=? AND remote_dir=? AND current_release=?`, dep.ID, dep.ProjectID, dep.HostID, dep.RemoteDir, dep.CurrentRelease); err != nil {
			return nil, err
		}
	}
	if runtime != nil {
		if err := requireReleaseWrite(tx.Exec(`UPDATE deployments SET current_release=?,runtime_status=?,last_status_msg=?,
  last_deployed_at=CASE WHEN ? THEN ? ELSE last_deployed_at END,updated_at=?
  WHERE id=? AND project_id=? AND host_id=? AND remote_dir=? AND current_release=?`,
			runtime.Version, runtime.Status, runtime.Message, runtime.Deployed, now, now, dep.ID, dep.ProjectID, dep.HostID, dep.RemoteDir, dep.CurrentRelease)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	r.FinishedAt = &now
	// 内核用同一数据库的单连接登记出站，必须等提交释放连接。纯运行状态、日志和本机实例不产生出站。
	if runtime != nil && runtime.Deployed && !IsLocalHostID(dep.HostID) {
		if err := s.wb.RecordSyncChange(SyncModProjects, "deployment", dep.ID, false); err != nil {
			return &r, fmt.Errorf("实例版本已保存，登记同步失败，请勿重复部署: %w", err)
		}
	}
	return &r, nil
}
