// 本模块拥有检索投影。仅在宿主授权的查询期间读取本模块数据，不持久化结果，不参与同步或备份。
package books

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

	rows, err := db.QueryContext(ctx, `
		SELECT id, title, author, status, tags, updated_at
		FROM books
		WHERE (? = '%%' OR lower(title) LIKE ? OR lower(author) LIKE ? OR lower(tags) LIKE ?)
		ORDER BY updated_at DESC LIMIT ?`, pat, pat, pat, pat, lim*2)
	if err != nil {
		return nil, err
	}

	defer rows.Close()
	for rows.Next() {
		var id, title, author, status, tagsRaw, updatedAt string
		if err := rows.Scan(&id, &title, &author, &status, &tagsRaw, &updatedAt); err != nil {
			return nil, err
		}
		tags := textkit.Strings(tagsRaw)
		if !textkit.ContainsAll(tags, required) {
			continue
		}
		sub := strings.Join(textkit.Compact(author, status), " · ")
		out = append(out, map[string]any{"kind": "book", "id": id, "title": title, "subtitle": sub, "updated_at": updatedAt, "tags": tags})
		if len(out) >= lim {
			return json.Marshal(out)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	if len(required) == 0 && len(out) < lim && strings.TrimSpace(term) != "" {
		arows, err := db.QueryContext(ctx, `
		SELECT a.id, a.book_id, COALESCE(b.title, ''), a.exact, a.note, a.chapter, a.updated_at
		FROM book_annotations a
		LEFT JOIN books b ON b.id = a.book_id
		WHERE lower(a.exact) LIKE ? OR lower(a.note) LIKE ?
		ORDER BY a.updated_at DESC LIMIT ?`, pat, pat, lim-len(out))
		if err != nil {
			return nil, err
		}

		defer arows.Close()
		for arows.Next() {
			var id, bookID, bookTitle, exact, note, chapter, updatedAt string
			if err := arows.Scan(&id, &bookID, &bookTitle, &exact, &note, &chapter, &updatedAt); err != nil {
				return nil, err
			}
			title := textkit.Preview(exact, 80)
			if title == "" {
				title = textkit.Preview(note, 80)
			}
			sub := strings.Join(textkit.Compact(bookTitle, chapter, textkit.Preview(note, 60)), " · ")
			out = append(out, map[string]any{"kind": "annotation", "id": id, "title": title, "subtitle": sub, "updated_at": updatedAt, "parent_id": bookID})
		}
		if err := arows.Err(); err != nil {
			return nil, err
		}
		if err := arows.Close(); err != nil {
			return nil, err
		}
	}
	return json.Marshal(out)
}
