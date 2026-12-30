// 共享资料页只批量提供人工浏览所需的标题。权限由笔记所有者逐项解析，不授予模型使用权，不创建持久索引。
package notes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// sharedHeaders 接收 ctx（本次调用的截止时间）和 ids（同一页至多二十五个互异的稳定标识）。
// 返回仅含已授权标题的 JSON 消息，参数、取消、读取或编码失败不返回部分结果。失效和不可见项均省略。
// 一条只读语句同时核对所有祖先与标题，共享 SQLite 快照，无需显式事务或写锁。
func (s *Store) sharedHeaders(ctx context.Context, ids []string) ([]byte, error) {
	if len(ids) == 0 || len(ids) > 25 {
		return nil, errors.New("资料标题请求数量无效")
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || id != strings.TrimSpace(id) || len(id) > 256 || seen[id] {
			return nil, errors.New("资料标题请求标识无效")
		}
		seen[id] = true
	}
	raw, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	// 只沿请求标识向上核权，避免浏览单页时遍历整个笔记库。与单篇人工查阅一致，AI 排除不限制人工阅读。
	// 每条路径必须在六十四层祖先内到达顶层。锁定、回收、断链和环路均无法生成抵达顶层的行。
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE chain(origin,parent,depth) AS (
 SELECT n.id,coalesce(n.parent_id,''),0 FROM json_each(?) r JOIN notes_pages n ON n.id=r.value
 WHERE n.deleted_at IS NULL AND n.lock_iter=0
 UNION ALL
 SELECT c.origin,coalesce(n.parent_id,''),c.depth+1 FROM chain c JOIN notes_pages n ON n.id=c.parent
 WHERE c.parent<>'' AND c.depth<64 AND n.deleted_at IS NULL AND n.lock_iter=0
 )
 SELECT n.id,n.title,n.icon,n.updated_at FROM chain c JOIN notes_pages n ON n.id=c.origin WHERE c.parent=''`, string(raw))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	headers := make([]subtreeNode, 0, len(ids))
	for rows.Next() {
		var item subtreeNode
		if err := rows.Scan(&item.ID, &item.Title, &item.Icon, &item.UpdatedAt); err != nil {
			return nil, err
		}
		headers = append(headers, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return json.Marshal(map[string][]subtreeNode{"headers": headers})
}
