// 资料检索只返回本次项目范围内授权的标题和更新时间。查询、匹配片段、命中数和历史结果均不落库。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const knowledgeQueryV2 = "notes.knowledge_query.v2"

// knowledgeScope 由内置项目按当前可见的关联构造。主树可展开，共享资料只允许命中本页。
type knowledgeScope struct {
	From *time.Time `json:"from,omitempty"`
	To   *time.Time `json:"to,omitempty"`

	Roots   []string   `json:"roots"`
	Pages   []string   `json:"pages"`
	Query   string     `json:"query"`
	AfterAt *time.Time `json:"after_at,omitempty"`
	AfterID string     `json:"after_id,omitempty"`
}

// knowledgeHit 只包含安全导航信息，不把正文、父路径、附件或隐藏数量放进项目搜索响应。
type knowledgeHit struct {
	ID    string    `json:"id"`
	Title string    `json:"title"`
	At    time.Time `json:"at"`
}

// queryKnowledge 接收 ctx（调用上下文）、caller（宿主身份）和 arg（原生消息），返回 JSON 字节或授权、参数和数据库错误。
// 仅供内置项目检索，不能扩大工作台全文能力的调用者范围。空查询代表按时间浏览。
func (m *Module) queryKnowledge(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	raw, ok := arg.(json.RawMessage)
	var req knowledgeScope
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" || !ok || json.Unmarshal(raw, &req) != nil ||
		len(req.Query) > 512 || (req.AfterAt == nil) != (req.AfterID == "") || len(req.AfterID) > 1024 || len(req.Roots)+len(req.Pages) > 20000 {
		return nil, broker.ErrCapabilityDenied
	}
	hits, err := m.st.knowledgeHits(ctx, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(hits)
}

// knowledgeHits 接收 ctx（限时请求）及 req（资料范围与查询），返回最多 21 条可见记录或错误，额外一条供判断下一页。
// 同一只读事务中从给定根和单页向上核对祖先，再从有效主树向下展开。独立页面不自动授予下级权限。
// 未能从顶层到达的孤儿、环路和过深目录不参与命中。重叠主树及直接引用按笔记标识合并。
func (s *Store) knowledgeHits(ctx context.Context, req knowledgeScope) ([]knowledgeHit, error) {
	roots, err := json.Marshal(req.Roots)
	if err != nil {
		return nil, err
	}
	pages, err := json.Marshal(req.Pages)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE requested(id,expand) AS (
 SELECT value,1 FROM json_each(?1) WHERE type='text'
 UNION SELECT value,0 FROM json_each(?2) WHERE type='text'
 ), chain(origin,expand,parent,depth) AS (
 SELECT n.id,r.expand,COALESCE(n.parent_id,''),0 FROM requested r JOIN notes_pages n ON n.id=r.id
 WHERE n.deleted_at IS NULL AND n.lock_iter=0 AND n.ai_exclude=0
 UNION ALL
 SELECT c.origin,c.expand,COALESCE(n.parent_id,''),c.depth+1
 FROM chain c JOIN notes_pages n ON n.id=c.parent
 WHERE c.parent<>'' AND c.depth<64 AND n.deleted_at IS NULL AND n.lock_iter=0 AND n.ai_exclude=0
 ), branch(id,depth) AS (
 SELECT origin,depth FROM chain WHERE parent='' AND expand=1
 UNION
 SELECT n.id,b.depth+1 FROM branch b JOIN notes_pages n ON n.parent_id=b.id
 WHERE b.depth<64 AND n.deleted_at IS NULL AND n.lock_iter=0 AND n.ai_exclude=0
 ), allowed(id) AS (
 SELECT id FROM branch UNION SELECT origin FROM chain WHERE parent='' AND expand=0
 )
 SELECT n.id,n.title,n.updated_at FROM allowed a JOIN notes_pages n ON n.id=a.id
 WHERE 1=1
 AND (?4 IS NULL OR n.updated_at>=?4) AND (?5 IS NULL OR n.updated_at<?5)
 AND (?6 IS NULL OR n.updated_at<?6 OR (n.updated_at=?6 AND n.id>?7))
 AND (?3='' OR instr(lower(n.title),?3)>0 OR instr(lower(n.content),?3)>0)
 ORDER BY n.updated_at DESC,n.id LIMIT 21`, string(roots), string(pages), strings.ToLower(req.Query), req.From, req.To, req.AfterAt, req.AfterID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []knowledgeHit{}
	for rows.Next() {
		var hit knowledgeHit
		if err = rows.Scan(&hit.ID, &hit.Title, &hit.At); err != nil {
			return nil, err
		}
		out = append(out, hit)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, tx.Commit()
}
