// GitHub 检索只在所属模块内拼接本机缓存与可携带的批注，查询结果不进入同步和备份。
package github

import (
	"context"
	"encoding/json"
	"strings"

	"dashbord/modules/hostkit/textkit"
)

// SearchIndexV1 接收 ctx（context.Context）、term（string，关键词）、required（[]string，标签）、lim（int，上限）
// 及 forAI（bool，模型使用标记）。返回本地摘要数组或查询、取消、编码错误，不返回原始仓库元数据。
// 两个库分别只读，不开跨库事务。先关闭缓存游标再读批注，允许同一连接承载两张表，不阻塞并发更新。
func (m *Module) SearchIndexV1(ctx context.Context, term string, required []string, lim int, forAI bool) ([]byte, error) {
	if lim < 1 {
		return []byte("[]"), nil
	}
	lim = min(lim, 25)
	pat := "%" + strings.ToLower(strings.TrimSpace(term)) + "%"
	rows, err := m.Store.cacheDB().QueryContext(ctx, `SELECT repo_id,full_name,data_json FROM github_stars
        WHERE (?='%%' OR lower(full_name) LIKE ? OR lower(data_json) LIKE ?)
        ORDER BY starred_at DESC,repo_id LIMIT ?`, pat, pat, pat, lim*3)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// 批注以数值仓库标识关联，仓库改名后仍能找到同一份标签，避免每次输入都加载全部批注。
	var ids []any
	var stars []GitHubStar
	for rows.Next() {
		var id int64
		var name string
		var raw []byte
		if err := rows.Scan(&id, &name, &raw); err != nil {
			return nil, err
		}
		var star GitHubStar
		if err := json.Unmarshal(raw, &star); err != nil {
			return nil, err
		}
		star.RepoID, star.FullName = id, name
		stars = append(stars, star)
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if len(ids) == 0 {
		return []byte("[]"), nil
	}
	// 仅拼接固定占位符，仓库标识全部作为绑定参数传入，最多查询 75 个候选。
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	meta, err := m.Store.DB().QueryContext(ctx, `SELECT repo_id,tags_json,note FROM github_star_meta WHERE repo_id IN (`+placeholders+")", ids...)
	if err != nil {
		return nil, err
	}
	defer meta.Close()
	tags := map[int64][]string{}
	notes := map[int64]string{}
	for meta.Next() {
		var id int64
		var raw, note string
		if err := meta.Scan(&id, &raw, &note); err != nil {
			return nil, err
		}
		tags[id] = textkit.Strings(raw)
		if !forAI {
			notes[id] = textkit.Preview(note, 90)
		}
	}
	if err := meta.Err(); err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, lim)
	for _, star := range stars {
		if !textkit.ContainsAll(tags[star.RepoID], required) {
			continue
		}
		sub := strings.Join(textkit.Compact(star.Language, notes[star.RepoID], textkit.Preview(star.Description, 90)), " · ")
		out = append(out, map[string]any{"kind": "star", "id": star.FullName, "title": star.FullName, "subtitle": sub, "tags": tags[star.RepoID]})
		if len(out) == lim {
			break
		}
	}
	return json.Marshal(out)
}
