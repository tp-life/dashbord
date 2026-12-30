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

// PrepareDeploymentData 无参数，返回本机实例配置修复或内置脚本初始化错误。
// 注册阶段尚未接收请求，先按页修复历史密文。脚本单独提交，任一步骤失败都可以在下次注册重试。
// 两项仅用于安装和格式升级，不改已有业务版本，也不产生本机用户操作的出站登记。
func (s *Store) PrepareDeploymentData() error {
	if err := RepairLegacyConfig(s.db, s.cipher); err != nil {
		return err
	}
	return s.SeedBuiltinInitScripts()
}
