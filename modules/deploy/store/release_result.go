// 发布执行流水属于本机。仅已确认的远端实例版本与部署时间沿用 projects/deployment 同步和备份。
package deploystore

import (
	"database/sql"
	"encoding/json"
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
	return s.bindRelease(r, "")
}

// bindRelease 接收 r（已解析目标）与 snapshot（密文或旧版空值），返回写入或并发冲突错误。
// 同一条条件更新绑定版本、归档和配置，网络操作不占用数据库连接。旧版没有版本号的配置更新也只能绑定一次。
func (s *Store) bindRelease(r Release, snapshot string) error {
	return requireReleaseWrite(s.db.Exec(`UPDATE releases SET artifact_id=?,version=?,log_output=?,config_snapshot_enc=?
 WHERE id=? AND deployment_id=? AND status='running' AND finished_at IS NULL AND artifact_id='' AND version='' AND log_output='' AND config_snapshot_enc=''`,
		r.ArtifactID, r.Version, r.LogOutput, snapshot, r.ID, r.DeploymentID))
}

// FinishRelease 持久化 r（Release 终态）、dep（Deployment 初始快照）与 runtime（可选 *delivery.Runtime）。
// 返回已提交记录及错误。事务失败返回空记录，提交后同步登记失败同时返回记录和错误，禁止因此重试远端动作。
func (s *Store) FinishRelease(r Release, dep Deployment, runtime *delivery.Runtime) (*Release, error) {
	finishOperation, windowErr := s.BeginDeploymentOperation()
	if windowErr != nil {
		return nil, windowErr
	}
	defer finishOperation()
	if r.DeploymentID != dep.ID || r.Status != "success" && r.Status != "failed" && r.Status != "unverified" {
		return nil, errors.New("发布终态或实例不合法")
	}
	// 先在事务外限制报告内容，绝不把错误正文当作恢复说明落盘。终态和证据必须同时可见。
	report := ""
	if r.Recovery != nil {
		if !r.Recovery.Valid() {
			return nil, errors.New("恢复报告状态不合法")
		}
		raw, err := json.Marshal(r.Recovery)
		if err != nil {
			return nil, err
		}
		report = string(raw)
	}
	now := time.Now().UTC()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	// 更新先取得 SQLite 写锁，再检查开始时的实例身份与上次确认版本，避免覆盖另一执行器或同步刚写入的指向。
	if err := requireReleaseWrite(tx.Exec(`UPDATE releases SET status=?,log_output=?,finished_at=?,recovery_report=?,
 config_snapshot_enc=CASE WHEN ?='success' THEN config_snapshot_enc ELSE '' END
 WHERE id=? AND deployment_id=? AND status='running' AND finished_at IS NULL AND artifact_id=? AND version=?`,
		r.Status, r.LogOutput, now, report, r.Status, r.ID, dep.ID, r.ArtifactID, r.Version)); err != nil {
		return nil, err
	}
	if r.Status == "unverified" && runtime == nil {
		// 上一次完整提交可能因为实例写入失败而撤销。仅标记版本与配置都未变化的实例，避免覆盖并发发布或编辑。
		// 若实例行已经改变，允许单独保存本次执行证据，不能因为旧快照失效丢失流水。
		if _, err := tx.Exec(`UPDATE deployments SET runtime_status='unknown',last_status_msg='发布记录异常，实际状态待核实'
   WHERE id=? AND project_id=? AND host_id=? AND remote_dir=? AND current_release=? AND updated_at=?`, dep.ID, dep.ProjectID, dep.HostID, dep.RemoteDir, dep.CurrentRelease, dep.UpdatedAt); err != nil {
			return nil, err
		}
	}
	// 已确认的发布或版本切换需要补登。仅更新运行情况时保留前一笔待办，不改配置版本。
	versionChanged := runtime != nil && (runtime.Deployed || runtime.Version != dep.CurrentRelease)
	portable := versionChanged && !IsLocalHostID(dep.HostID)
	if runtime != nil {
		// 只从本实例、同项目、已成功交付的目录找回摘要。回滚流水没有本机包号时沿原目录回查。
		// 相同版本纯配置更新保留旧摘要。版本变化而无可信归档时清空，不能让上个包为新版本背书。
		digest := dep.CurrentArtifactSHA256
		if runtime.Version != dep.CurrentRelease {
			digest = ""
			if runtime.Version != "" {
				if err := tx.QueryRow(`SELECT a.sha256 FROM releases r JOIN artifacts a ON a.id=r.artifact_id
     WHERE r.deployment_id=? AND r.version=? AND r.status='success' AND a.project_id=?
     ORDER BY r.started_at DESC,r.id DESC LIMIT 1`, dep.ID, runtime.Version, dep.ProjectID).Scan(&digest); err != nil && !errors.Is(err, sql.ErrNoRows) {
					return nil, err
				}
				if !validCurrentDigest(runtime.Version, digest) {
					digest = ""
				}
			}
		}
		// 探活期间仍允许用户编辑草稿。用同一事务内的条件更新保护新版本，冲突时整笔回滚，
		// 调用方只补记待核实流水，不能让旧任务覆盖新配置的运行状态或同步待办。
		if err := requireReleaseWrite(tx.Exec(`UPDATE deployments SET current_artifact_sha256=?,current_release=?,runtime_status=?,last_status_msg=?,
  last_deployed_at=CASE WHEN ? THEN ? ELSE last_deployed_at END,
  updated_at=CASE WHEN ? THEN ? ELSE updated_at END,
  sync_pending_at=CASE WHEN ? THEN ? ELSE sync_pending_at END
  WHERE id=? AND project_id=? AND host_id=? AND remote_dir=? AND current_release=? AND updated_at=?`,
			digest, runtime.Version, runtime.Status, runtime.Message, runtime.Deployed, now, versionChanged, now, portable, now, dep.ID, dep.ProjectID, dep.HostID, dep.RemoteDir, dep.CurrentRelease, dep.UpdatedAt)); err != nil {
			return nil, err
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	r.FinishedAt = &now
	// 内核用同一数据库的单连接登记出站，必须等提交释放连接。纯运行状态、日志和本机实例不产生出站。
	if portable {
		if err := s.registerDeployment(dep.ID, now); err != nil {
			return &r, fmt.Errorf("请勿重复部署，%w", err)
		}
	}
	return &r, nil
}
