// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package localsvc

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/modules/hostkit/textkit"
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
	db := m.st.db
	if len(required) > 0 {
		return []byte("[]"), nil
	}

	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	rows, err := db.QueryContext(ctx, `
		SELECT id, name, group_name, kind, notes, updated_at
		FROM local_services
		WHERE (? = '%%' OR lower(name) LIKE ? OR lower(group_name) LIKE ? OR lower(notes) LIKE ?)
		ORDER BY sort_order ASC, updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, lim)
	for rows.Next() {
		var id, name, group, kind, notes, updatedAt string
		if err := rows.Scan(&id, &name, &group, &kind, &notes, &updatedAt); err != nil {
			return nil, err
		}

		if forAI {
			notes = ""
		}
		sub := strings.Join(textkit.Compact(group, kind, textkit.Preview(notes, 70)), " · ")
		out = append(out, map[string]any{"kind": "service", "id": id, "title": name, "subtitle": sub, "updated_at": updatedAt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
