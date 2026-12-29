// 项目仓储独占环境变量及脚本的历史密文修复，旧库和模块独立装配均可调用。
package projects

import (
	"database/sql"

	"github.com/tp-life/workbench/crypto"

	"dashbord/modules/hostkit/sealjson"
)

// RepairLegacyConfig 在模块建表后接收 db（*sql.DB，项目库）和 c（*crypto.Cipher，本机密钥）。
// 分页事务仅重封装原始配置，不碰项目版本、绑定或同步状态。返回查询、加密或事务错误。
func RepairLegacyConfig(db *sql.DB, c *crypto.Cipher) error {
	return sealjson.RepairLegacy(db, c,
		`SELECT id, default_env_vars_json, scripts_json FROM projects_items WHERE id > ? ORDER BY id LIMIT ?`,
		`UPDATE projects_items SET default_env_vars_json=?, scripts_json=? WHERE id=?`)
}
