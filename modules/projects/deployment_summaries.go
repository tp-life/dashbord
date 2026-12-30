// 部署列表的最小投影只由项目所有者生成。沿用单条摘要的可见性，既有实例即使项目已回收也能辨认原目标。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// deploymentSummary 只允许四个展示字段。禁止复用完整项目序列化，否则会把构建参数与环境变量发给列表。
type deploymentSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Slug    string `json:"slug"`
	Service string `json:"service_type"`
}

// deploymentSummaries 接收 ctx（授权调用的剩余期限）和 ids（至多五百个稳定标识），返回摘要消息或参数、查询及序列化错误。
// 一条只读查询提供一致快照，不持写锁、不解密、不触发同步。已清理标识自然缺席，不向调用方返回额外项目。
func (s *Store) deploymentSummaries(ctx context.Context, ids []string) ([]byte, error) {
	if len(ids) == 0 || len(ids) > 500 {
		return nil, errors.New("一次须提供 1 至 500 个项目标识")
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		if strings.TrimSpace(id) == "" {
			return nil, errors.New("项目标识不能为空")
		}
		args[i] = id
	}
	query := "SELECT id,name,slug,service_type FROM projects_items WHERE id IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := make([]deploymentSummary, 0, len(ids))
	for rows.Next() {
		var item deploymentSummary
		if err := rows.Scan(&item.ID, &item.Name, &item.Slug, &item.Service); err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(map[string][]deploymentSummary{"projects": items})
}
