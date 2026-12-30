// 项目独占本机工作路径的核对逻辑。目录名及其别名只驻留本次请求，不新增同步或备份字段。
package projects

import (
	"database/sql"
	"fmt"
	"path/filepath"

	"dashbord/modules/projects/domain/repository"
)

// localPathOwner 只保留冲突提示所需名称，不向调用者暴露其他项目的目录或仓库配置。
type localPathOwner struct{ name string }

// Error 无参数，返回可直接展示的占用提示，不读取数据库或文件系统，无错误。
func (e *localPathOwner) Error() string {
	return fmt.Sprintf("该路径已被项目「%s」纳管", e.name)
}

// localPathQuery 允许预检和事务内复核使用同一条查询，防止归档或回收范围不一致。
type localPathQuery interface {
	// Query 接收 SQL（string）和占位参数（任意值），返回须关闭的游标或数据库错误。
	Query(string, ...any) (*sql.Rows, error)
}

// localPaths 接收 db（数据库或事务）和 id（当前项目标识），返回其他活动项目的原始路径与名称，读取失败返回错误。
// 归档仍占用路径。关闭游标后才进行文件系统访问，避免慢盘阻塞单连接数据库。
func localPaths(db localPathQuery, id string) (map[string]string, error) {
	rows, err := db.Query("SELECT local_dir,name FROM projects_live_items WHERE id<>? AND local_dir<>''", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	paths := make(map[string]string)
	for rows.Next() {
		var path, name string
		if err := rows.Scan(&path, &name); err != nil {
			return nil, err
		}
		paths[path] = name
	}
	return paths, rows.Err()
}

// bindingPathKey 接收 path（string，本机原始路径），返回绝对路径或保守的清理结果，不抛错。
// 不改写实际保存的目录。允许已离线的目录继续占用路径，即使暂时无法解析符号链接。
func bindingPathKey(path string) string {
	path = expandHome(path)
	if path == "" {
		return ""
	}
	if absolute, err := filepath.Abs(path); err == nil {
		return absolute
	}
	return path
}

// checkLocalPath 接收 id、dir（string，当前项目和候选路径），返回已验证的原始路径集合，遇到重复占用或读取失败时返回错误。
// 同一项目允许重新选择原目录。目标仅解析一次，所有可能阻塞的文件操作均在写事务之前完成。
func (s *Store) checkLocalPath(id, dir string) (map[string]string, error) {
	paths, err := localPaths(s.db, id)
	if err != nil {
		return nil, err
	}
	target := bindingPathKey(dir)
	if target == "" {
		return paths, nil
	}
	resolved, resolveErr := filepath.EvalSymlinks(target)
	for raw, name := range paths {
		other := bindingPathKey(raw)
		if target == other {
			return nil, &localPathOwner{name}
		}
		if resolveErr == nil && other != "" {
			if actual, err := filepath.EvalSymlinks(other); err == nil && actual == resolved {
				return nil, &localPathOwner{name}
			}
		}
	}
	return paths, nil
}

// verifyLocalPaths 接收 tx（绑定事务）、id（当前项目标识）及 checked（预检路径映射），成功返回 nil。
// 两次读取之间若有新路径，其别名未经验证，拒绝用旧结果写入。释放路径和改名不会引入新冲突。
// SQLite 在事务快照过期时拒绝升级为写事务，调用方不重放绑定，避免用户已切换目标后仍然生效。
func verifyLocalPaths(tx *sql.Tx, id string, checked map[string]string) error {
	current, err := localPaths(tx, id)
	if err != nil {
		return err
	}
	for path := range current {
		if _, ok := checked[path]; !ok {
			return repository.ErrBindingChanged
		}
	}
	return nil
}
