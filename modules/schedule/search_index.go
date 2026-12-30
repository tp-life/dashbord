// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package schedule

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
	db := m.st.db()

	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	out := make([]map[string]any, 0, lim)

	// 事件不携带标签，有标签过滤时只查询待办。
	if len(required) == 0 {
		rows, err := db.QueryContext(ctx, `
		SELECT id, title, description, location, start_at, updated_at
		FROM schedule_events
		WHERE (? = '%%' OR lower(title) LIKE ? OR lower(description) LIKE ? OR lower(location) LIKE ?)
		ORDER BY start_at DESC LIMIT ?`, pat, pat, pat, pat, lim/2+1)
		if err != nil {
			return nil, err
		}

		defer rows.Close()
		for rows.Next() {
			var id, title, desc, loc, startAt, updatedAt string
			if err := rows.Scan(&id, &title, &desc, &loc, &startAt, &updatedAt); err != nil {
				return nil, err
			}
			sub := strings.TrimSpace(strings.Join(textkit.Compact(startAt, loc, textkit.Preview(desc, 60)), " · "))
			out = append(out, map[string]any{"kind": "event", "id": id, "title": title, "subtitle": sub, "updated_at": updatedAt})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if err := rows.Close(); err != nil {
			return nil, err
		}
	}

	// 仅用剩余的返回额度补齐待办。
	if len(out) >= lim {
		return json.Marshal(out)
	}
	rows, err := db.QueryContext(ctx, `
		SELECT id, title, description, done, tags_json, COALESCE(due_at, ''), updated_at
		FROM schedule_todos
		WHERE (? = '%%' OR lower(title) LIKE ? OR lower(description) LIKE ? OR lower(tags_json) LIKE ?)
		ORDER BY done ASC, updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
	if err != nil {
		return nil, err
	}

	defer rows.Close()
	for rows.Next() {
		var id, title, desc, tagsJSON, dueAt, updatedAt string
		var done int
		if err := rows.Scan(&id, &title, &desc, &done, &tagsJSON, &dueAt, &updatedAt); err != nil {
			return nil, err
		}
		tags := textkit.Strings(tagsJSON)
		if !textkit.ContainsAll(tags, required) {
			continue
		}
		status := ""
		if done != 0 {
			status = "已完成"
		}
		sub := strings.Join(textkit.Compact(status, dueAt, textkit.Preview(desc, 60)), " · ")
		out = append(out, map[string]any{"kind": "todo", "id": id, "title": title, "subtitle": sub, "updated_at": updatedAt, "tags": tags})
		if len(out) >= lim {
			break
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	return json.Marshal(out)
}
