// 素材集关联查询只在本模块内解析弱引用。结果为请求级投影，不写入同步、备份或磁盘缓存。
package assets

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// referenceLookupV1 的调用方只持有标识，不得通过查询获取正文、配置或凭据。
const referenceLookupV1 = "assets.references.v1"

// lookupReferences 接收 ctx（context.Context）、caller（broker.Caller）和 arg（any，须为含查询类型和标识的 json.RawMessage）。
// 返回素材集摘要数组或鉴权、参数、存储错误。只认可总线认证的内置索引，不能用请求体伪造身份。
func (m *Module) lookupReferences(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "refs" {
		return nil, broker.ErrCapabilityDenied
	}
	var query struct {
		Kind string `json:"kind"`
		ID   string `json:"id"`
	}
	raw, ok := arg.(json.RawMessage)
	if !ok || json.Unmarshal(raw, &query) != nil || strings.TrimSpace(query.ID) == "" {
		return nil, errors.New("无效的关联目标")
	}
	if m.st == nil || m.st.wb == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	return m.st.referenceItems(ctx, query.Kind, query.ID)
}

// referenceItem 只公开素材集名称、稳定标识与项目关联。
type referenceItem struct {
	ID        string `json:"id"`
	Title     string `json:"title"`
	ProjectID string `json:"project_id,omitempty"`
}

// referenceItems 接收 ctx（context.Context）、kind（string，查询类型）及 id（string，目标标识）。
// 返回素材集摘要列表，类型未知、读取或扫描失败时返回错误。
func (s *Store) referenceItems(ctx context.Context, kind, id string) ([]referenceItem, error) {
	// 只允许精确查找单条记录或指定项目。单条只读语句无需额外事务或写锁，避免解析完整配置。
	column := map[string]string{"project": "project_id", "collection": "id"}[kind]
	if column == "" {
		return nil, errors.New("无效的素材集关联类型")
	}
	rows, err := s.db().QueryContext(ctx, `SELECT id,name,coalesce(project_id,'') FROM asset_collections WHERE `+column+`=? ORDER BY id LIMIT 100`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []referenceItem{}
	for rows.Next() {
		var item referenceItem
		if err := rows.Scan(&item.ID, &item.Title, &item.ProjectID); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}
