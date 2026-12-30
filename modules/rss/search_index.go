// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package rss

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
	if len(required) > 0 {
		return []byte("[]"), nil
	}

	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	out := make([]map[string]any, 0, lim)

	rows, err := db.QueryContext(ctx, `
		SELECT a.id, COALESCE(NULLIF(a.title_zh, ''), a.title), COALESCE(f.title, ''), a.summary, a.sort_at
		FROM rss_articles a
		LEFT JOIN rss_feeds f ON f.id = a.feed_id
		WHERE (? = '%%' OR lower(a.title) LIKE ? OR lower(a.title_zh) LIKE ? OR lower(a.summary) LIKE ?)
		ORDER BY a.sort_at DESC LIMIT ?`, pat, pat, pat, pat, lim)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, feedTitle, summary, sortAt string
		if err := rows.Scan(&id, &title, &feedTitle, &summary, &sortAt); err != nil {
			return nil, err
		}
		sub := strings.Join(textkit.Compact(feedTitle, textkit.Preview(summary, 80)), " · ")
		out = append(out, map[string]any{"kind": "article", "id": id, "title": title, "subtitle": sub, "updated_at": sortAt})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	return json.Marshal(out)
}
