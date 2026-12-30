// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package practice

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
	db := m.Store.db()

	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	out := make([]map[string]any, 0, lim)

	crows, err := db.QueryContext(ctx, `
		SELECT id, front, back, tags, updated_at
		FROM practice_cards
		WHERE status!='withdrawn' AND (? = '%%' OR lower(front) LIKE ? OR lower(back) LIKE ? OR lower(tags) LIKE ?)
		ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
	if err != nil {
		return nil, err
	}

	defer crows.Close()
	for crows.Next() {
		var id, front, back, tagsRaw, updatedAt string
		if err := crows.Scan(&id, &front, &back, &tagsRaw, &updatedAt); err != nil {
			return nil, err
		}
		tags := textkit.Strings(tagsRaw)
		if !textkit.ContainsAll(tags, required) {
			continue
		}
		title := textkit.Preview(front, 80)
		sub := textkit.Preview(back, 100)
		out = append(out, map[string]any{"kind": "card", "id": id, "title": title, "subtitle": sub, "updated_at": updatedAt, "tags": tags})
		if len(out) >= lim {
			return json.Marshal(out)
		}
	}
	if err := crows.Err(); err != nil {
		return nil, err
	}
	if err := crows.Close(); err != nil {
		return nil, err
	}

	if len(out) < lim {
		prows, err := db.QueryContext(ctx, `
		SELECT slug, frontend_id, COALESCE(NULLIF(title_cn, ''), title), difficulty, tags
		FROM practice_problems
		WHERE (? = '%%' OR lower(title) LIKE ? OR lower(title_cn) LIKE ? OR lower(slug) LIKE ? OR lower(tags) LIKE ?)
		LIMIT ?`, pat, pat, pat, pat, pat, lim*2)
		if err != nil {
			return nil, err
		}

		defer prows.Close()
		for prows.Next() {
			var slug, fid, title, diff, tagsRaw string
			if err := prows.Scan(&slug, &fid, &title, &diff, &tagsRaw); err != nil {
				return nil, err
			}
			tags := textkit.Strings(tagsRaw)
			if !textkit.ContainsAll(tags, required) {
				continue
			}
			display := strings.TrimSpace(fid + " " + title)
			out = append(out, map[string]any{"kind": "problem", "id": slug, "title": display, "subtitle": diff, "tags": tags})
			if len(out) >= lim {
				break
			}
		}
		if err := prows.Err(); err != nil {
			return nil, err
		}
		if err := prows.Close(); err != nil {
			return nil, err
		}
	}
	return json.Marshal(out)
}
