// 部署的反向引用只在实例所有者处解析，避免加载完整部署配置及其敏感信息。
package deploystore

import (
	"context"
	"errors"

	"dashbord/modules/deploy/records"
)

// DeploymentReferences 接收 ctx（context.Context）、kind（string，查询类型）和 id（string，非空目标标识）。
// 返回按实例标识排序的有限摘要集。类型无效、查询取消、扫描或迭代失败时返回错误。
func (s *Store) DeploymentReferences(ctx context.Context, kind, id string) ([]records.DeploymentReference, error) {
	// 仅允许固定列名，目标值始终参数化。单条只读语句取得一致快照，无需额外事务或写锁。
	column := map[string]string{"project": "project_id", "service": "local_service_id", "deployment": "id"}[kind]
	if column == "" || id == "" {
		return nil, errors.New("无效的部署关联类型或标识")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,coalesce(nullif(trim(instance_name),''),nullif(trim(service_name),''),id),
        coalesce(project_id,''),coalesce(local_service_id,'') FROM deployments WHERE `+column+`=? ORDER BY id LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []records.DeploymentReference{}
	for rows.Next() {
		var item records.DeploymentReference
		if err := rows.Scan(&item.ID, &item.Title, &item.ProjectID, &item.ServiceID); err != nil {
			return nil, err
		}
		// 按目标反查时只证明这一条关联，不能借项目权限枚举本机服务，反向也一样。
		if kind == "project" {
			item.ServiceID = ""
		}
		if kind == "service" {
			item.ProjectID = ""
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
