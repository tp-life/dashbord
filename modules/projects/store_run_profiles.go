// 运行配置仓储只保存便携定义和不可变版本。本机工具路径、密钥明文、运行批准及回执不属于同步内容。
package projects

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"

	"dashbord/modules/projects/domain/script"
)

// revisionTable 接收 kind（项目模块定义类型），返回固定表名与归属列，不拼接外部输入，不产生错误。
func revisionTable(kind string) (string, string) {
	if kind == "workflow" {
		return "projects_workflows", "workflow_id"
	}
	return "projects_run_profiles", "profile_id"
}

// decodeRunProfile 接收 kind（预期协议类型）、id（版本标识）与 raw（同步或数据库载荷），返回已验证版本或格式错误。
// 拒绝未知字段和内容错位，防止旧端按不完整的命令或前置条件重新保存。
func decodeRunProfile(kind, id string, raw []byte) (script.Revision, error) {
	var v script.Revision
	if decodePortable(raw, &v) != nil || v.Validate() != nil || v.Kind() != kind || v.ID() != id {
		return script.Revision{}, errors.New("运行配置版本无效或内容已变化")
	}
	return v, nil
}

// getRunProfile 按 db（连接或事务）、kind（协议类型）与 id（版本标识）读取单个版本和错误，缺失返回 ErrNotFound。
// 单次主键读取使用 SQLite 快照，无需额外锁。
func getRunProfile(db projectSyncDB, kind, id string) (script.Revision, error) {
	var raw []byte
	table, _ := revisionTable(kind)
	err := db.QueryRow("SELECT payload FROM "+table+" WHERE id=?", id).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return script.Revision{}, ErrNotFound
	}
	if err != nil {
		return script.Revision{}, err
	}
	return decodeRunProfile(kind, id, raw)
}

// readRunProfiles 接收 db（连接或事务）、project 与 profile（可选筛选），返回版本列表或读取错误。
// 包括项目回收期间的记录，日常入口需先验证项目可见。事务内复用原连接以避免重复获取写锁。
func readRunProfiles(db projectRows, project, profile string) ([]script.Revision, error) {
	return readRevisions(db, project, profile, "run_profile")
}

// readRevisions 按 db（连接或事务）、project、profile（可选归属）和 kind（定义类型）返回版本或读取错误。
// 表名仅来自固定映射，同步与恢复均复用调用方快照，不在读循环内获取第二个连接。
func readRevisions(db projectRows, project, profile, kind string) ([]script.Revision, error) {
	table, key := revisionTable(kind)
	query := "SELECT id,payload FROM " + table + " WHERE 1=1"
	var args []any
	if project != "" {
		query += " AND project_id=?"
		args = append(args, project)
	}
	if profile != "" {
		query += " AND " + key + "=?"
		args = append(args, profile)
	}
	rows, err := db.Query(query+" ORDER BY project_id,"+key+",id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []script.Revision{}
	for rows.Next() {
		var id string
		var raw []byte
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		v, err := decodeRunProfile(kind, id, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// insertRunProfile 接收 db（连接或恢复事务）、v（定义版本）和 local（本机写入标记），返回写入错误。
// 依靠条件插入与内容主键保证幂等。父项目晚到时返回 ErrNotFound 供同步延后，合入与快照不产生本地出站。
func insertRunProfile(db projectSyncDB, v script.Revision, local bool) error {
	if err := v.Validate(); err != nil {
		return err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	table, key := revisionTable(v.Kind())
	result, err := db.Exec(`INSERT INTO `+table+`(id,project_id,`+key+`,payload,needs_outbox)
 SELECT ?,id,?,?,? FROM projects_items WHERE id=? AND (?=0 OR recycled_at IS NULL)
 ON CONFLICT(id) DO NOTHING`, v.ID(), v.Key(), string(raw), local, v.ProjectID, local)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return err
	}
	_, err = getRunProfile(db, v.Kind(), v.ID())
	return err
}

// saveRunProfile 接收 v（本机确认的配置和完整父版本集合），返回写入、版本冲突或待补登错误。
// 读取当前头版本与写入共用事务。不同窗口不可越过过期检查，同一请求重放仅补登出站，不能复活旧定义。
func (s *Store) saveRunProfile(v script.Revision) error {
	if err := v.Validate(); err != nil {
		return err
	}
	if err := s.beginProjectWrite(); err != nil {
		return err
	}
	defer s.endProjectWrite()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := readRevisions(tx, v.ProjectID, v.Key(), v.Kind())
	if err != nil {
		return err
	}
	heads := script.Heads(rows)
	if !slices.Equal(heads, v.Parents) && !(len(heads) == 1 && heads[0] == v.ID()) {
		return errScriptChanged
	}
	if err := insertRunProfile(tx, v, true); err != nil {
		return err
	}
	// 校验和新增版本处于同一事务，避免项目回收后旧窗口再次写入。
	var visible bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM projects_live_items WHERE id=?)", v.ProjectID).Scan(&visible); err != nil {
		return err
	}
	if !visible {
		return ErrNotFound
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	return s.flushDefinitionReceipts(v.Kind(), v.ProjectID, v.Key())
}

// flushDefinitionReceipts 接收 kind（定义类型）、project（所属项目）、id（定义身份），返回扫描或同步登记错误。
// 启动时空筛选补齐全部本地未登记版本。远端写入始终为零。调用者持有项目写入许可，先释放游标再写独立账本。
// 标识与导出一致，即使账本写入后、标记清除前异常退出，重启重放也只会标记同一内容版本。
func (s *Store) flushDefinitionReceipts(kind, project, id string) error {
	table, key := revisionTable(kind)
	query := "SELECT id FROM " + table + " WHERE needs_outbox=1"
	var args []any
	if project != "" {
		query += " AND project_id=? AND " + key + "=?"
		args = append(args, project, id)
	}
	pending, err := s.db.Query(query+" ORDER BY rowid", args...)
	if err != nil {
		return err
	}
	var ids []string
	for pending.Next() {
		var revision string
		if err := pending.Scan(&revision); err != nil {
			pending.Close()
			return err
		}
		ids = append(ids, revision)
	}
	if err := pending.Err(); err != nil {
		pending.Close()
		return err
	}
	if err := pending.Close(); err != nil {
		return err
	}
	for _, revision := range ids {
		if err := s.RecordSyncChange(SyncModProjects, kind, revision, false); err != nil {
			return errors.New("定义已保存，请再次保存相同内容补登同步")
		}
		if _, err := s.db.Exec("UPDATE "+table+" SET needs_outbox=0 WHERE id=? AND needs_outbox=1", revision); err != nil {
			return err
		}
	}
	return nil
}
