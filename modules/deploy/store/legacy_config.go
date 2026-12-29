// 部署仓储负责本机及远端实例的静态配置修复，不解析项目关联，也不请求远端主机。
package deploystore

import (
	"database/sql"

	"github.com/tp-life/workbench/crypto"

	"dashbord/modules/hostkit/sealjson"
)

// RepairLegacyConfig 在模块建表后接收 db（*sql.DB，部署库）和 c（*crypto.Cipher，本机密钥）。
// 分页事务只修复密文，不更新运行态、业务时间或同步记录。返回查询、加密或事务错误。
func RepairLegacyConfig(db *sql.DB, c *crypto.Cipher) error {
	return sealjson.RepairLegacy(db, c,
		`SELECT id, env_vars_json, config_files_json, caddy_config_json FROM deployments WHERE id > ? ORDER BY id LIMIT ?`,
		`UPDATE deployments SET env_vars_json=?, config_files_json=?, caddy_config_json=? WHERE id=?`)
}
