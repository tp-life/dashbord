// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package devtools

import (
	"context"
	"encoding/json"
	"strings"
)

// SearchIndexV1 接收 ctx（context.Context，含超时）、term（string，检索词）、required（[]string，必需标签）、
// lim（int，最多返回数）及 forAI（bool，是否供模型使用），返回本地 JSON 摘要或查询、取消及编码错误。
// 每次只读查询独立完成，无需写锁或跨查询事务。游标在下一次读取前关闭，避免单连接模式下等待自身。
func (m *Module) SearchIndexV1(ctx context.Context, term string, required []string, lim int, forAI bool) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if lim < 1 {
		return []byte("[]"), nil
	}
	lim = min(lim, 25)
	// 请求地址和参数可能含令牌，查询和摘要都仅使用名称、方法。
	db := m.Store.DB()
	if len(required) > 0 {
		return []byte("[]"), nil
	}

	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	out := make([]map[string]any, 0, lim)

	crows, err := db.QueryContext(ctx, `
		SELECT id, name, updated_at
		FROM devtools_http_collections
		WHERE (? = '%%' OR lower(name) LIKE ?)
		ORDER BY sort ASC LIMIT ?`, pat, pat, lim)
	if err != nil {
		return nil, err
	}

	defer crows.Close()
	for crows.Next() {
		var id, name, updatedAt string
		if err := crows.Scan(&id, &name, &updatedAt); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"kind": "collection", "id": id, "title": name, "updated_at": updatedAt})
	}
	if err := crows.Err(); err != nil {
		return nil, err
	}
	if err := crows.Close(); err != nil {
		return nil, err
	}

	if len(out) < lim {
		rrows, err := db.QueryContext(ctx, `
		SELECT id, name, method, updated_at
		FROM devtools_http_requests
		WHERE (? = '%%' OR lower(name) LIKE ? OR lower(method) LIKE ?)
		ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, lim-len(out))
		if err != nil {
			return nil, err
		}

		defer rrows.Close()
		for rrows.Next() {
			var id, name, method, updatedAt string
			if err := rrows.Scan(&id, &name, &method, &updatedAt); err != nil {
				return nil, err
			}
			sub := method
			out = append(out, map[string]any{"kind": "request", "id": id, "title": name, "subtitle": sub, "updated_at": updatedAt})
		}
		if err := rrows.Err(); err != nil {
			return nil, err
		}
		if err := rrows.Close(); err != nil {
			return nil, err
		}
	}
	return json.Marshal(out)
}
