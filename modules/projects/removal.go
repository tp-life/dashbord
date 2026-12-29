// 隔离旧版永久移除协议。项目回收使用单独的预检和确认请求，旧调用不具备确认凭据。
package projects

import (
	"database/sql"
	"errors"
	"net/http"
)

// rejectLegacyRemoval 接收响应 w（http.ResponseWriter）与旧客户端请求（*http.Request）。
// 无返回值，始终通过 410 明确提示替代操作，不把删除请求静默解释为归档。
func rejectLegacyRemoval(w http.ResponseWriter, _ *http.Request) {
	writeErr(w, http.StatusGone, errors.New("项目永久移除已停用，请在项目菜单中选择归档或移入回收站。任务、里程碑和部署记录会保留"))
}

// DeleteProject 按 id（项目标识）执行兼容删除，返回缺失、事务或出站错误。
// 只处理项目自身及模块自有子项。面向用户的永久清理仍需资源预检，旧 HTTP 入口保持关闭。
func (s *Store) DeleteProject(id string) error {
	return s.removeOwned("project", id, localRemoval)
}

// childIDs 在 tx（*sql.Tx）内使用固定查询 query（string）收集项目 id（string）的子项。
// 返回 []string 及错误。游标读取、扫描或标识异常时丢弃部分结果，调用方必须中止删除。
func childIDs(tx *sql.Tx, query, id string) ([]string, error) {
	rows, err := tx.Query(query, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var child string
		if err := rows.Scan(&child); err != nil {
			return nil, err
		}
		if child == "" {
			return nil, errors.New("项目子项缺少标识，无法移除")
		}
		ids = append(ids, child)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}
