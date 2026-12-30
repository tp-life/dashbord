// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package codelab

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
	// 仓库地址可能含凭据、本机路径或查询串，检索仅按展示名和路线匹配。
	db := m.Store.db()
	if len(required) > 0 {
		return []byte("[]"), nil
	}

	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	out := make([]map[string]any, 0, lim)

	rows, err := db.QueryContext(ctx, `
		SELECT id, display_name, ref, updated_at
		FROM codelab_repos
		WHERE (? = '%%' OR lower(display_name) LIKE ?)
		ORDER BY updated_at DESC LIMIT ?`, pat, pat, lim)
	if err != nil {
		return nil, err
	}

	defer rows.Close()
	for rows.Next() {
		var id, name, ref, updatedAt string
		if err := rows.Scan(&id, &name, &ref, &updatedAt); err != nil {
			return nil, err
		}
		out = append(out, map[string]any{"kind": "repo", "id": id, "title": name, "subtitle": ref, "updated_at": updatedAt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	if len(out) < lim {
		rrows, err := db.QueryContext(ctx, `
		SELECT r.id, r.repo_id, r.goal, COALESCE(p.display_name, ''), r.updated_at
		FROM codelab_routes r
		LEFT JOIN codelab_repos p ON p.id = r.repo_id
		WHERE (? = '%%' OR lower(r.goal) LIKE ?)
		ORDER BY r.updated_at DESC LIMIT ?`, pat, pat, lim-len(out))
		if err != nil {
			return nil, err
		}

		defer rrows.Close()
		for rrows.Next() {
			var id, repoID, goal, repoName, updatedAt string
			if err := rrows.Scan(&id, &repoID, &goal, &repoName, &updatedAt); err != nil {
				return nil, err
			}
			out = append(out, map[string]any{"kind": "route", "id": id, "title": goal, "subtitle": repoName, "updated_at": updatedAt, "parent_id": repoID})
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
