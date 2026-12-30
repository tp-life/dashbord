// 配置版本只从本机成功发布流水产生。加密现场不加入同步、整机模块备份或通用发布日志接口。
package deploystore

import (
	"errors"
	"reflect"
	"slices"
	"strings"
	"time"

	"dashbord/modules/deploy/records"
	"dashbord/modules/hostkit/sealjson"
)

// BindReleaseConfiguration 接收 r（目标已解析的发布）和 config（本次只读配置），返回加密或条件写入错误。
// 先加密再短时获取写锁；密文同时绑定回执与实例，防止将其他流水的内容解释成本次版本。
func (s *Store) BindReleaseConfiguration(r Release, config records.ReleaseConfiguration) error {
	if r.ID == "" || config.ReleaseID != r.ID || config.DeploymentID != r.DeploymentID || config.ProjectID == "" || config.HostID == "" {
		return errors.New("配置快照与发布目标不匹配")
	}
	sealed, err := sealjson.Marshal(s.cipher, config)
	if err != nil {
		return errors.New("无法加密本次发布配置")
	}
	return s.bindRelease(r, sealed)
}

// ConfigurationVersions 接收 deploymentID（实例）、offset 与 limit（分页参数），返回按生效时间倒序的索引或读取错误。
// 单次只读语句使用一致快照，不加载配置密文或日志。代码回滚未重写共享配置，不能将当时草稿记为生效版本。
func (s *Store) ConfigurationVersions(deploymentID string, offset, limit int) ([]records.ConfigurationVersion, error) {
	if deploymentID == "" || offset < 0 || limit < 1 || limit > 51 {
		return nil, errors.New("配置历史查询范围无效")
	}
	rows, err := s.db.Query(`SELECT id,version,action,finished_at,config_snapshot_enc<>''
 FROM releases WHERE deployment_id=? AND status='success' AND action IN ('deploy','config_sync') AND finished_at IS NOT NULL
 ORDER BY finished_at DESC,id DESC LIMIT ? OFFSET ?`, deploymentID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]records.ConfigurationVersion, 0, limit)
	for rows.Next() {
		var item records.ConfigurationVersion
		if err := rows.Scan(&item.ID, &item.Version, &item.Action, &item.AppliedAt, &item.Available); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// ReadConfiguration 接收 deploymentID（实例键）及 releaseID（回执键），返回已校验的历史配置或不可用错误。
// 读取仅需一个查询，无需写锁。只接受本机密文，严禁将缺失、损坏或旧版空记录当作空配置覆盖草稿。
func (s *Store) ReadConfiguration(deploymentID, releaseID string) (records.ReleaseConfiguration, error) {
	cfg, _, err := s.readConfiguration(deploymentID, releaseID)
	return cfg, err
}

// readConfiguration 接收 deploymentID、releaseID（实例与回执标识字符串），返回已验证配置、原密文或读取错误。
// 密文仅用于仓储内部的条件更新，不向调用者或前端暴露凭据指纹。单次查询结束即释放连接。
func (s *Store) readConfiguration(deploymentID, releaseID string) (records.ReleaseConfiguration, string, error) {
	var stored string
	err := s.db.QueryRow(`SELECT config_snapshot_enc FROM releases WHERE deployment_id=? AND id=? AND status='success'
 AND action IN ('deploy','config_sync') AND finished_at IS NOT NULL`, deploymentID, releaseID).Scan(&stored)
	var cfg records.ReleaseConfiguration
	if err != nil || !strings.HasPrefix(stored, sealjson.Prefix) || !sealjson.UnmarshalChecked(s.cipher, stored, &cfg) || cfg.ReleaseID != releaseID || cfg.DeploymentID != deploymentID {
		return records.ReleaseConfiguration{}, "", errors.New("无法核实此实例的本机配置版本")
	}
	return cfg, stored, nil
}

// CopyConfigurationDraft 接收 d（当前草稿）与 previous（同一实例的历史配置），返回新的实例版本或并发冲突。
// 只替换两列密文，避免完整实例更新顺带改写服务和本机绑定。单条条件更新同时标记待同步，不跨出站登记持锁。
func (s *Store) CopyConfigurationDraft(d Deployment, previous records.ReleaseConfiguration) (*Deployment, error) {
	done, err := s.BeginDeploymentOperation()
	if err != nil {
		return nil, err
	}
	defer done()
	if previous.ReleaseID == "" || !previous.Matches(&d) {
		return nil, ErrDeploymentChanged
	}
	// 不能仅凭回执号接受外层传来的明文。重新解密并核实全部字段，随后在同一条更新中比对原密文，
	// 使并发清理、替换或损坏快照都不能把过时的变量和文件写入草稿。加密期间无需占用数据库写锁。
	verified, sealed, err := s.readConfiguration(d.ID, previous.ReleaseID)
	if err != nil || !reflect.DeepEqual(previous, verified) {
		return nil, ErrDeploymentChanged
	}
	// 离线合并和备份恢复可能保留相同的 updated_at。先核对实际草稿内容，再用读到的两列原文约束最终写入。
	// 不在解密期间占用事务。数组按原顺序比较，兼容旧库的空值和实例投影归一化后的空切片。
	var envStored, filesStored string
	var currentEnv []EnvVar
	var currentFiles []ConfigFile
	err = s.db.QueryRow(`SELECT env_vars_json,config_files_json FROM deployments WHERE id=? AND updated_at=?`,
		d.ID, d.UpdatedAt).Scan(&envStored, &filesStored)
	if err != nil || !sealjson.ReadLegacy(s.cipher, envStored, &currentEnv) || !sealjson.ReadLegacy(s.cipher, filesStored, &currentFiles) ||
		!slices.Equal(currentEnv, d.EnvVars) || !slices.Equal(currentFiles, d.ConfigFiles) {
		return nil, ErrDeploymentChanged
	}
	env, err := sealjson.Marshal(s.cipher, verified.Overrides)
	if err != nil {
		return nil, errors.New("无法加密草稿变量")
	}
	files, err := sealjson.Marshal(s.cipher, verified.Files)
	if err != nil {
		return nil, errors.New("无法加密草稿文件")
	}
	now := time.Now().UTC()
	res, err := s.db.Exec(`UPDATE deployments SET env_vars_json=?,config_files_json=?,updated_at=?,
 sync_pending_at=CASE WHEN trim(host_id)=? THEN NULL ELSE ? END
 WHERE id=? AND project_id=? AND host_id=? AND updated_at=? AND remote_dir=? AND COALESCE(environment_id,'')=?
 AND env_vars_json=? AND config_files_json=?
 AND (trim(host_id)=? OR EXISTS(SELECT 1 FROM hosts WHERE id=deployments.host_id))
 AND EXISTS(SELECT 1 FROM releases WHERE id=? AND deployment_id=deployments.id AND status='success'
 AND action IN ('deploy','config_sync') AND finished_at IS NOT NULL AND config_snapshot_enc=?)`,
		env, files, now, LocalHostID, now, d.ID, d.ProjectID, d.HostID, d.UpdatedAt, d.RemoteDir, d.EnvironmentID, envStored, filesStored, LocalHostID, verified.ReleaseID, sealed)
	if err != nil {
		return nil, errors.New("无法保存配置草稿")
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return nil, ErrDeploymentChanged
	}
	return s.committedDeployment(d.ID, d.ProjectID, d.HostID, now)
}
