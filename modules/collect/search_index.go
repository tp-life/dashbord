// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package collect

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/modules/hostkit/safetext"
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
	rows, err := db.QueryContext(ctx, `
		SELECT c.id, c.kind, c.title, c.url, c.content, c.note, c.source_label, c.updated_at,
				       COALESCE((SELECT group_concat(t.name, ',') FROM collect_item_tags it JOIN collect_tags t ON t.id = it.tag_id WHERE it.item_id = c.id), '')
		FROM collect_items c
		WHERE (? = '%%' OR lower(c.title) LIKE ? OR lower(c.url) LIKE ? OR lower(c.content) LIKE ? OR lower(c.note) LIKE ?)
		ORDER BY c.pinned DESC, c.updated_at DESC LIMIT ?`, pat, pat, pat, pat, pat, lim*3)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]map[string]any, 0, lim)
	for rows.Next() {
		var id, kind, title, url, content, note, srcLabel, updatedAt, tagsCSV string
		if err := rows.Scan(&id, &kind, &title, &url, &content, &note, &srcLabel, &updatedAt, &tagsCSV); err != nil {
			return nil, err
		}
		tags := textkit.Strings(tagsCSV)
		if !textkit.ContainsAll(tags, required) {
			continue
		}
		display := strings.TrimSpace(title)
		if display == "" {
			if kind == "text" {
				display = textkit.Preview(content, 80)
			} else {
				display = safetext.Clean(url)
			}
		}
		if display == "" {
			display = "未命名收藏"
		}
		sub := strings.Join(textkit.Compact(srcLabel, textkit.Preview(note, 80)), " · ")
		out = append(out, map[string]any{"kind": "item", "id": id, "title": display, "subtitle": sub, "updated_at": updatedAt, "tags": tags})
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
