// 笔记目录只读能力。只在本机进程内提供，业务模块之间仅交换版本化 JSON。
package notes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"dashbord/modules/notes/contract"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const subtreeV1 = "notes.subtree.v1"

// subtreeRequest 指定单一根节点。默认只核实授权状态，必须显式请求才返回可见目录。
type subtreeRequest struct {
	ID   string `json:"id"`
	Tree bool   `json:"tree"`
}

// subtreeNode 仅含显示和排序后构造层级所需的字段，根节点不披露上级目录标识。
type subtreeNode struct {
	ID        string    `json:"id"`
	ParentID  string    `json:"parent_id,omitempty"`
	Title     string    `json:"title"`
	Icon      string    `json:"icon,omitempty"`
	Depth     int       `json:"depth"`
	UpdatedAt time.Time `json:"updated_at"`
}

// subtreeReply 仅回显调用者已知的标识。拒绝或失效时不附带标题、子项或计数。
type subtreeReply struct {
	ID       string        `json:"id"`
	Status   string        `json:"status"`
	Root     *subtreeNode  `json:"root,omitempty"`
	Children []subtreeNode `json:"children,omitempty"`
}

// readSubtree 接收 ctx（context.Context）、caller（broker.Caller，内核身份）和 arg（any，原生 JSON 请求）。
// 返回 JSON 字节或授权、请求、查询、编码错误。身份来自宿主，禁止通过请求正文自报调用方。
func (m *Module) readSubtree(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req subtreeRequest
	if !ok || json.Unmarshal(raw, &req) != nil || req.ID == "" || req.ID != strings.TrimSpace(req.ID) {
		return nil, errors.New("缺少有效的笔记标识")
	}
	reply, err := m.st.visibleSubtree(ctx, req)
	if err != nil {
		return nil, err
	}
	return json.Marshal(reply)
}

// visibleSubtree 按 ctx（context.Context）和 req（subtreeRequest）返回授权投影或数据库错误。
// 祖先校验和子树读取使用同一只读快照，无需写锁。事务内没有跨模块调用，取消或失败不返回部分目录。
func (s *Store) visibleSubtree(ctx context.Context, req subtreeRequest) (subtreeReply, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return subtreeReply{}, err
	}
	defer tx.Rollback()
	reply := subtreeReply{ID: req.ID}
	p, complete, err := protectionAt(ctx, tx, req.ID)
	switch {
	case errors.Is(err, ErrNotFound):
		reply.Status = "missing"
	case err != nil:
		return subtreeReply{}, err
	case !complete || p.EffectiveLocked:
		// 不完整祖先链无法确认继承权限。保护状态优先于回收状态，避免泄露受保护目录是否被删除。
		reply.Status = "denied"
	case p.Trashed:
		reply.Status = "missing"
	default:
		reply.Status = "available"
		if req.Tree {
			if err := reply.load(ctx, tx); err != nil {
				return subtreeReply{}, err
			}
		}
	}
	return reply, tx.Commit()
}

// load 用 ctx（请求上下文）和 tx（*sql.Tx，已通过根节点授权的快照）填充目录，返回读取或解码错误。
// 沿父键索引只展开可见分支，锁定及回收节点不进入递归队列，其后代自动继承保护。最多展示六层。
func (r *subtreeReply) load(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, `WITH RECURSIVE branch(id,depth) AS (
		SELECT id,0 FROM notes_pages WHERE id=? AND deleted_at IS NULL AND lock_iter=0
		UNION ALL
		SELECT n.id,b.depth+1 FROM branch b JOIN notes_pages n ON n.parent_id=b.id
		WHERE b.depth<6 AND n.deleted_at IS NULL AND n.lock_iter=0
	) SELECT n.id,CASE WHEN b.depth=0 THEN '' ELSE n.parent_id END,n.title,n.icon,b.depth,n.updated_at
	FROM branch b JOIN notes_pages n ON n.id=b.id
	ORDER BY b.depth,n.parent_id,n.pinned DESC,n.sort_order,n.updated_at DESC,n.id`, r.ID)
	if err != nil {
		return err
	}
	defer rows.Close()
	groups := make(map[string][]subtreeNode)
	for rows.Next() {
		var n subtreeNode
		if err := rows.Scan(&n.ID, &n.ParentID, &n.Title, &n.Icon, &n.Depth, &n.UpdatedAt); err != nil {
			return err
		}
		if n.Depth == 0 {
			r.Root = &n
		} else {
			groups[n.ParentID] = append(groups[n.ParentID], n)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if r.Root == nil {
		return errors.New("笔记目录暂不可用")
	}
	r.appendBranch(groups, r.ID)
	return nil
}

// appendBranch 接收 groups（按父标识分组的可见节点）与 parent（string，父标识），无返回值或错误。
// 已验证根的祖先链无环，单一父键保证子树不重入。按同级顺序深度优先输出，避免跨层交错。
func (r *subtreeReply) appendBranch(groups map[string][]subtreeNode, parent string) {
	for _, n := range groups[parent] {
		r.Children = append(r.Children, n)
		r.appendBranch(groups, n.ID)
	}
}

// linkableNotes 按 ctx（context.Context）和 req（contract.SearchReq）返回最多 50 个可关联标题或查询错误。
// 单条只读语句从可见根节点沿父键索引展开，与单项授权共用 64 层上限。断链、循环和隐藏分支不会进入结果。
// 不读取正文、摘要及标签。仅供人选择的目录与 AI 上下文相互独立，提交时仍需再次按标识授权。
func (s *Store) linkableNotes(ctx context.Context, req contract.SearchReq) (contract.SearchRes, error) {
	if req.Tag != "" || req.ParentID != "" {
		return contract.SearchRes{}, errors.New("关联选择只支持按标题搜索")
	}
	rows, err := s.db.QueryContext(ctx, `WITH RECURSIVE visible(id,depth) AS (
		SELECT id,0 FROM notes_pages WHERE (parent_id IS NULL OR parent_id='') AND deleted_at IS NULL AND lock_iter=0
		UNION ALL
		SELECT n.id,v.depth+1 FROM visible v JOIN notes_pages n ON n.parent_id=v.id
		WHERE v.depth<64 AND n.deleted_at IS NULL AND n.lock_iter=0
	) SELECT n.id,n.title,n.pinned,n.updated_at FROM visible v JOIN notes_pages n ON n.id=v.id
	ORDER BY n.updated_at DESC,n.id`)
	if err != nil {
		return contract.SearchRes{}, err
	}
	defer rows.Close()
	out := contract.SearchRes{LinkableOnly: true, Notes: []contract.SearchItem{}}
	// SQLite 内置 lower 对非 ASCII 标题支持有限，沿用原搜索的 Unicode 比较规则。
	q := strings.ToLower(strings.TrimSpace(req.Query))
	for rows.Next() {
		var item contract.SearchItem
		if err := rows.Scan(&item.ID, &item.Title, &item.Pinned, &item.UpdatedAt); err != nil {
			return contract.SearchRes{}, err
		}
		if strings.Contains(strings.ToLower(item.Title), q) {
			out.Notes = append(out.Notes, item)
			if len(out.Notes) == 50 {
				break
			}
		}
	}
	if err := rows.Err(); err != nil {
		return contract.SearchRes{}, err
	}
	return out, nil
}
