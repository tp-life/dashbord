// 部署环境定义由部署模块独占。按项目生成的四个默认值不建种子行，新增或更名才成为需要同步的用户资料。
package deploystore

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"github.com/google/uuid"
)

const environmentKind = "deploy_environment"

var errEnvironmentChanged = errors.New("环境或实例已变化，请刷新后重新选择")
var errEnvironmentPending = errors.New("环境已保存，本机同步登记待补办，请检查存储后重启")

// environmentDefaults 接收 project（项目标识），返回四个跨端一致的默认定义，无错误。
// 版本化命名空间固定到项目和内置风险。用户改名、换机或离线独立分配都不改变引用。
func environmentDefaults(project string) []delivery.Environment {
	rows := delivery.DefaultEnvironments(project)
	for i := range rows {
		rows[i].ID = "env:" + uuid.NewSHA1(uuid.NameSpaceURL, []byte("deploy.environment.v1\x00"+project+"\x00"+rows[i].Builtin)).String()
	}
	return rows
}

// validEnvironmentID 接收 id（环境标识），返回是否属于部署环境的规范键空间，无异常。独立前缀避免与历史实例共享恢复基线时重名。
func validEnvironmentID(id string) bool {
	raw, ok := strings.CutPrefix(id, "env:")
	u, err := uuid.Parse(raw)
	return ok && err == nil && u.String() == raw && (u.Version() == 4 || u.Version() == 5)
}

// validateEnvironment 接收 e（环境定义），返回领域或存储身份错误。远端不能伪造内置标识或改变既有风险。
func validateEnvironment(e delivery.Environment) error {
	if err := e.Validate(); err != nil {
		return err
	}
	if !validEnvironmentID(e.ID) {
		return errEnvironmentChanged
	}
	for _, def := range environmentDefaults(e.ProjectID) {
		if def.ID == e.ID && def.Builtin == e.Builtin {
			return nil
		}
	}
	u, _ := uuid.Parse(strings.TrimPrefix(e.ID, "env:"))
	if e.Builtin != "" || u.Version() != 4 {
		return errEnvironmentChanged
	}
	return nil
}

// readEnvironments 接收 db（连接池或事务）、project（项目过滤）及 id（单一键），返回用户落盘的环境或读取错误。
// 两个过滤条件均可为空。游标只扫描部署自己的配置，不在锁内查询项目能力或同步账本。
func readEnvironments(db deploymentRows, project, id string) ([]delivery.Environment, error) {
	q := "SELECT id,project_id,name,risk,builtin FROM deploy_environments WHERE 1=1"
	var args []any
	if project != "" {
		q += " AND project_id=?"
		args = append(args, project)
	}
	if id != "" {
		q += " AND id=?"
		args = append(args, id)
	}
	rows, err := db.Query(q+" ORDER BY id", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []delivery.Environment
	for rows.Next() {
		var row delivery.Environment
		if err = rows.Scan(&row.ID, &row.ProjectID, &row.Name, &row.Risk, &row.Builtin); err != nil {
			return nil, err
		}
		if err = validateEnvironment(row); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// environmentList 接收 db（连接池或当前写事务）及 project（项目标识），返回默认项、覆盖名和自定义项或查询错误。
// 离线同名环境仍按不同稳定键保留，合并时不能仅凭名称把已有实例换到另一个风险级别。
func environmentList(db deploymentRows, project string) ([]delivery.Environment, error) {
	if project == "" {
		return nil, ErrNotFound
	}
	stored, err := readEnvironments(db, project, "")
	if err != nil {
		return nil, err
	}
	result := environmentDefaults(project)
	for _, row := range stored {
		if row.Builtin == "" {
			result = append(result, row)
			continue
		}
		for i := range result {
			if result[i].ID == row.ID {
				result[i] = row
				break
			}
		}
	}
	return result, nil
}

// ListEnvironments 接收 project（项目标识），返回当前项目可用环境或错误。只读快照不加写锁，调用方通过公开能力核对项目可见性。
func (s *Store) ListEnvironments(project string) ([]delivery.Environment, error) {
	return environmentList(s.db, project)
}

// putEnvironment 接收 tx（部署事务）、e（已验证定义）、pending（本地变更时间或空值），返回写入错误。
// 只允许更新同一归属与风险的名称。同步或恢复传空时间，不会产生新的出站记录。
func putEnvironment(tx *sql.Tx, e delivery.Environment, pending *time.Time) error {
	if err := validateEnvironment(e); err != nil {
		return err
	}
	result, err := tx.Exec(`INSERT INTO deploy_environments(id,project_id,name,risk,builtin,sync_pending_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name,sync_pending_at=excluded.sync_pending_at
 WHERE project_id=excluded.project_id AND risk=excluded.risk AND builtin=excluded.builtin`, e.ID, e.ProjectID, e.Name, e.Risk, e.Builtin, pending)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return errEnvironmentChanged
	}
	return nil
}

// SaveEnvironment 接收 ctx（请求上下文）、e（项目及用户输入）和 previous（编辑开始时的名称），返回保存结果或冲突。
// 新增由服务端分配身份。改名时从事务内快照获取原风险和内置类型，禁止旧弹窗覆盖其他设备改名。
func (s *Store) SaveEnvironment(ctx context.Context, e delivery.Environment, previous string) (delivery.Environment, error) {
	finish, err := s.BeginDeploymentOperation()
	if err != nil {
		return e, err
	}
	defer finish()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return e, err
	}
	defer tx.Rollback()
	rows, err := environmentList(tx, e.ProjectID)
	if err != nil {
		return e, err
	}
	e.Name = strings.TrimSpace(e.Name)
	fresh := e.ID == ""
	found := false
	for _, row := range rows {
		if row.ID == e.ID {
			if previous != row.Name || row.Risk != e.Risk {
				return e, errEnvironmentChanged
			}
			if row.Name == e.Name {
				return row, nil
			}
			e.Builtin = row.Builtin
			found = true
		} else if strings.EqualFold(row.Name, e.Name) {
			return e, errors.New("项目中已有同名环境")
		}
	}
	if fresh && previous == "" {
		e.ID = "env:" + uuid.NewString()
		e.Builtin = ""
	} else if !found {
		return e, errEnvironmentChanged
	}
	at := time.Now().UTC()
	if err = putEnvironment(tx, e, &at); err != nil {
		return e, err
	}
	if err = tx.Commit(); err != nil {
		return e, err
	}
	return e, s.registerEnvironment(e.ID, at)
}

// AssignEnvironment 接收 ctx（请求上下文）、d（用户核对的实例版本）和 e（所选环境，空标识表示解除），返回最新实例或错误。
// 同一事务中复核名称、级别和实例版本，避免用户确认后改绑到另一个项目。仅远端实例走原部署出站，本机实例分配留在设备。
func (s *Store) AssignEnvironment(ctx context.Context, d Deployment, e delivery.Environment) (*Deployment, error) {
	finish, err := s.BeginDeploymentOperation()
	if err != nil {
		return nil, err
	}
	defer finish()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if d.EnvironmentID == e.ID || (e.ID == "" && e != (delivery.Environment{})) {
		return nil, errEnvironmentChanged
	}
	rows, err := environmentList(tx, d.ProjectID)
	if err != nil {
		return nil, err
	}
	// 原定义可能独立更名、消失或刚刚从远端到达。在更新实例的同一事务中读取两端，防止页面核对后发生变更。
	// 旧悬空引用仍可人工替换或解除，只有它在两次读取时均未解析为具体名称及风险才允许继续。
	var previous delivery.Environment
	found := e.ID == ""
	for _, row := range rows {
		if row.ID == d.EnvironmentID {
			previous = row
		}
		if row == e {
			found = true
		}
	}
	if !found || previous.Name != d.EnvironmentName || previous.Risk != d.EnvironmentRisk {
		return nil, errEnvironmentChanged
	}
	at := time.Now().UTC()
	result, err := tx.ExecContext(ctx, `UPDATE deployments SET environment_id=?,updated_at=?,
 sync_pending_at=CASE WHEN trim(host_id)=? THEN NULL ELSE ? END
 WHERE id=? AND project_id=? AND host_id=? AND updated_at=? AND COALESCE(environment_id,'')=?`,
		e.ID, at, LocalHostID, at, d.ID, d.ProjectID, d.HostID, d.UpdatedAt, d.EnvironmentID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return nil, errEnvironmentChanged
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	return s.committedDeployment(d.ID, d.ProjectID, d.HostID, at)
}
