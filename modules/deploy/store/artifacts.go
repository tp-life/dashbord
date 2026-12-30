// 本机归档仓储按部署流水重算保护范围。归档、摘要及引用计数都不进入同步或异机恢复。
package deploystore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
)

// CreateArtifact 接收 a（Artifact，已封存的本机归档），返回新记录或写入错误。只插入一次，主键冲突不得改写旧内容。
func (s *Store) CreateArtifact(a Artifact) (*Artifact, error) {
	if a.ID == "" {
		a.ID = uuid.NewString()
	}
	a.CreatedAt = time.Now().UTC()
	if a.Manifest == nil {
		a.Manifest = map[string]string{}
	}
	manifestJSON, _ := json.Marshal(a.Manifest)
	_, err := s.db.Exec(`
		INSERT INTO artifacts (
			id, project_id, version, arch, source_type, file_path, size_bytes,
			sha256, manifest_json, git_commit, notes, pinned, created_at, build_digest
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, a.ID, a.ProjectID, a.Version, a.Arch, a.SourceType, a.FilePath, a.SizeBytes,
		a.SHA256, string(manifestJSON), a.GitCommit, a.Notes, boolToInt(a.Pinned), a.CreatedAt, a.BuildDigest)
	if err != nil {
		return nil, err
	}
	return s.GetArtifact(a.ID)
}

// artifactProtection 在同一语句的快照内决定保护原因。版本目录按实例解释，回滚流水可能没有产物号，
// 因此先找上一次实际使用过的不同版本，再用该目录对应的原始发布记录找回产物。结果未核实时保留现场。
const artifactProtection = `CASE
 WHEN a.pinned<>0 THEN '已钉选'
 WHEN EXISTS (SELECT 1 FROM artifacts other WHERE other.file_path=a.file_path AND other.id<>a.id) THEN '多个归档共用文件'
 WHEN EXISTS (SELECT 1 FROM releases r WHERE r.artifact_id=a.id AND r.status IN ('running','unverified')) THEN '正在发布或结果待核实'
 WHEN EXISTS (SELECT 1 FROM releases r JOIN releases h ON h.deployment_id=r.deployment_id AND h.version=r.version
   WHERE r.artifact_id=a.id AND r.version<>'' AND h.status IN ('running','unverified')) THEN '版本正在切换或待核实'
 WHEN a.sha256<>'' AND EXISTS (SELECT 1 FROM deployments d WHERE d.project_id=a.project_id AND d.current_artifact_sha256=a.sha256) THEN '实例当前内容'
 WHEN EXISTS (SELECT 1 FROM releases r JOIN deployments d ON d.id=r.deployment_id
   WHERE r.artifact_id=a.id AND r.version<>'' AND d.current_release=r.version) THEN '实例当前版本'
 WHEN EXISTS (SELECT 1 FROM releases r JOIN deployments d ON d.id=r.deployment_id
   WHERE r.artifact_id=a.id AND r.version<>'' AND r.version=(
     SELECT h.version FROM releases h WHERE h.deployment_id=d.id AND h.status='success'
     AND h.version<>'' AND h.version<>d.current_release AND h.action IN ('deploy','rollback')
     ORDER BY h.started_at DESC,h.id DESC LIMIT 1
   )) THEN '实例回退候选'
 ELSE '' END`

// 列表与单项使用相同投影。历史引用留作清理提示，不将所有成功过的版本永久钉住。
const artifactSelect = `SELECT a.id,a.project_id,a.version,a.arch,a.source_type,a.file_path,a.size_bytes,
 a.sha256,a.manifest_json,a.git_commit,a.notes,a.pinned,a.created_at,a.build_digest,
 (SELECT count(*) FROM releases r WHERE r.artifact_id=a.id),` + artifactProtection + ` FROM artifacts a`

// GetArtifact 接收 id（string，产物标识），返回带引用的单项快照或读取错误。单次只读不持写锁。
func (s *Store) GetArtifact(id string) (*Artifact, error) {
	return scanArtifact(s.db.QueryRow(artifactSelect+" WHERE a.id=?", id))
}

// ListArtifacts 接收 projectID（string，项目标识），返回钉选优先的列表或读取错误。单次查询不嵌套申请连接。
func (s *Store) ListArtifacts(projectID string) ([]Artifact, error) {
	rows, err := s.db.Query(artifactSelect+" WHERE a.project_id=? ORDER BY a.pinned DESC,a.created_at DESC,a.id DESC", projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := make([]Artifact, 0)
	for rows.Next() {
		a, err := scanArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *a)
	}
	return out, rows.Err()
}

// UpdateArtifactMeta 接收 id、notes（字符串）和 pinned（是否钉选），返回更新后记录或错误。单语句只更新标签，不能替换文件或摘要。
func (s *Store) UpdateArtifactMeta(id string, pinned bool, notes string) (*Artifact, error) {
	_, err := s.db.Exec(`UPDATE artifacts SET pinned=?, notes=? WHERE id=?`, boolToInt(pinned), notes, id)
	if err != nil {
		return nil, err
	}
	return s.GetArtifact(id)
}

// DeleteArtifact 接收 id（string，用户选择的归档），返回已移除的文件记录或保护错误。
// 在一个事务中读取并删除相同对象。并发钉选或发布导致锁升级失败时保留文件，由用户重新预览。
func (s *Store) DeleteArtifact(id string) (*Artifact, error) {
	tx, err := s.db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	a, err := scanArtifact(tx.QueryRow(artifactSelect+" WHERE a.id=?", id))
	if err != nil {
		return nil, err
	}
	if a.Protection != "" {
		return nil, errors.New("无法清理归档，" + a.Protection)
	}
	result, err := tx.Exec("DELETE FROM artifacts WHERE id=?", id)
	if err != nil {
		return nil, err
	}
	if count, err := result.RowsAffected(); err != nil || count != 1 {
		return nil, ErrNotFound
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return a, nil
}

// scanArtifact 接收 sc（单行或游标），返回归档快照或扫描错误。旧版空清单保持可读，缺失标识映射为未找到。
func scanArtifact(sc scanner) (*Artifact, error) {
	var a Artifact
	var manifestJSON string
	var pinned int
	err := sc.Scan(
		&a.ID, &a.ProjectID, &a.Version, &a.Arch, &a.SourceType, &a.FilePath, &a.SizeBytes,
		&a.SHA256, &manifestJSON, &a.GitCommit, &a.Notes, &pinned, &a.CreatedAt, &a.BuildDigest, &a.References, &a.Protection,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	a.Pinned = pinned == 1
	// 解析失败可能只填入半份清单。保留记录用于人工核对与清理，执行器拒绝缺失清单，不能把它当成空项目复用。
	if err := json.Unmarshal([]byte(manifestJSON), &a.Manifest); err != nil {
		a.Manifest = nil
	}
	return &a, nil
}

// DeleteExpiredArtifact 复核候选产物 a（Artifact）和保留数量 keep（int），返回是否删除及数据库错误。
// 单条条件写入与用户钉选串行，无需跨文件系统持有事务。并发删除、同路径复用或部署占用时跳过。
func (s *Store) DeleteExpiredArtifact(a Artifact, keep int) (bool, error) {
	if keep <= 0 {
		return false, nil
	}
	result, err := s.db.Exec(`DELETE FROM artifacts AS a
 WHERE a.id=? AND a.project_id=? AND a.file_path=? AND a.sha256=? AND (`+artifactProtection+`)=''
 AND a.id IN (SELECT id FROM artifacts WHERE project_id=? AND pinned=0 ORDER BY created_at DESC,id DESC LIMIT -1 OFFSET ?)`,
		a.ID, a.ProjectID, a.FilePath, a.SHA256, a.ProjectID, keep)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count == 1, err
}

// ReleaseCommit 接收 deploymentID、version（string，实例和发布目录），返回可追溯的提交、未知来源空串或查询错误。
// 单条只读查询取同一快照，不锁定发布、读取日志或展开文件清单。异机只有版本标识时不能猜测提交来源。
func (s *Store) ReleaseCommit(deploymentID, version string) (string, error) {
	if version == "" {
		return "", nil
	}
	var commit string
	err := s.db.QueryRow(`SELECT a.git_commit FROM releases r
 JOIN deployments d ON d.id=r.deployment_id JOIN artifacts a ON a.id=r.artifact_id AND a.project_id=d.project_id
 WHERE r.deployment_id=? AND r.version=? AND r.status='success'
 ORDER BY r.started_at DESC,r.id DESC LIMIT 1`, deploymentID, version).Scan(&commit)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return commit, err
}
