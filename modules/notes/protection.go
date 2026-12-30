// 笔记的继承保护策略，供单条读取、目录和检索共用。
package notes

import (
	"context"
	"database/sql"
	"errors"
	"strings"
)

// NoteProtection 描述单篇笔记在目录树继承后的有效保护与 AI 可见性状态。
// 所有检索、AI 绘图、摘要生成及跨模块工具均应通过本策略判定，禁止各处自行只检查单字段。
type NoteProtection struct {
	NoteID             string
	SelfLocked         bool
	AncestorLocked     bool
	EffectiveLocked    bool
	SelfAIExclude      bool
	AncestorAIExclude  bool
	EffectiveAIExclude bool
	Trashed            bool
}

// AllowedForAI 报告该笔记在默认策略下是否允许进入 AI 检索、摘要或模型上下文。
// 处于回收站、已锁定（含继承）或已排除 AI（含继承）的笔记一律不允许。
func (p NoteProtection) AllowedForAI() bool {
	return !p.Trashed && !p.EffectiveLocked && !p.EffectiveAIExclude
}

// EffectiveProtectionMap 一次性计算全库所有笔记（含回收站）的继承锁定与 AI 排除状态。
// 内部使用有界父链回溯（最多 64 层）防止脏数据环导致死循环。
func (s *Store) EffectiveProtectionMap() (map[string]NoteProtection, error) {
	rows, err := s.db.Query(`
		SELECT id, COALESCE(parent_id, ''), (lock_iter > 0), ai_exclude, (deleted_at IS NOT NULL)
		FROM notes_pages`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	type rawNode struct {
		parentID  string
		locked    bool
		aiExclude bool
		trashed   bool
	}
	nodes := map[string]rawNode{}
	ids := make([]string, 0, 64)
	for rows.Next() {
		var id, pid string
		var locked, aiExcl, trashed bool
		if err := rows.Scan(&id, &pid, &locked, &aiExcl, &trashed); err != nil {
			return nil, err
		}
		nodes[id] = rawNode{
			parentID:  pid,
			locked:    locked,
			aiExclude: aiExcl,
			trashed:   trashed,
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make(map[string]NoteProtection, len(ids))
	for _, id := range ids {
		n := nodes[id]
		p := NoteProtection{
			NoteID:        id,
			SelfLocked:    n.locked,
			SelfAIExclude: n.aiExclude,
			Trashed:       n.trashed,
		}
		cur := n.parentID
		seen := map[string]bool{id: true}
		for depth := 0; cur != "" && depth < 64; depth++ {
			if seen[cur] {
				break
			}
			seen[cur] = true
			anc, ok := nodes[cur]
			if !ok {
				break
			}
			if anc.locked {
				p.AncestorLocked = true
			}
			if anc.aiExclude {
				p.AncestorAIExclude = true
			}
			if anc.trashed {
				p.Trashed = true
			}
			cur = anc.parentID
		}
		// 同步暂缺祖先、异常深度或循环引用时无法证明上级允许，按排除处理。
		if cur != "" {
			p.AncestorAIExclude = true
		}
		p.EffectiveLocked = p.SelfLocked || p.AncestorLocked
		p.EffectiveAIExclude = p.SelfAIExclude || p.AncestorAIExclude
		out[id] = p
	}
	return out, nil
}

// protectionReader 允许目录在同一只读事务中验证祖先和读取子树，避免两次查询间权限发生变化。
type protectionReader interface {
	// QueryRowContext 按 ctx（请求上下文）、query（SQL）及 args（查询参数）返回单行，错误在 Scan 时报告。
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// NoteProtection 按 id（string，笔记标识）返回自身及祖先的有效保护，未找到或读取失败时返回错误。
// 兼容普通单条查询，需要一致快照的目录调用方由外层事务向 protectionAt 提供读取器。
func (s *Store) NoteProtection(id string) (NoteProtection, error) {
	p, _, err := protectionAt(context.Background(), s.db, id)
	return p, err
}

// protectionAt 接收 ctx（context.Context）、q（protectionReader，数据库或事务）和 id（string）。
// 返回保护状态、是否追溯至完整根节点和查询错误。缺失父级、环或超深层级不可作为跨模块授权凭据。
func protectionAt(ctx context.Context, q protectionReader, id string) (NoteProtection, bool, error) {
	return protectionWithin(ctx, q, id, "")
}

// protectionWithin 接收 ctx（取消上下文）、q（数据库读取器）、id（页面标识）和 root（可选授权根）。
// 返回保护状态、完整祖先链是否经过授权根及读取错误。调用方在同一事务中读取正文，避免移动页面后继续使用旧目录授权。
// 即使已到达授权根也要继续上溯，防止绕过更高层的锁定、回收和 AI 排除。
func protectionWithin(ctx context.Context, q protectionReader, id, root string) (NoteProtection, bool, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return NoteProtection{}, false, ErrNotFound
	}
	p := NoteProtection{NoteID: id}
	seen := make(map[string]bool)
	cur := id
	// 自身加至多 64 层祖先，保持与全库策略相同的上限。只读取继承规则，禁止提前查询标题或内容。
	for depth := 0; cur != "" && depth <= 64 && !seen[cur]; depth++ {
		seen[cur] = true
		var parent string
		var locked, excluded, trashed bool
		err := q.QueryRowContext(ctx, `
			SELECT COALESCE(parent_id, ''), (lock_iter > 0), ai_exclude, (deleted_at IS NOT NULL)
			FROM notes_pages WHERE id=?`, cur).Scan(&parent, &locked, &excluded, &trashed)
		if errors.Is(err, sql.ErrNoRows) {
			if depth == 0 {
				return NoteProtection{}, false, ErrNotFound
			}
			break
		}
		if err != nil {
			return NoteProtection{}, false, err
		}
		if depth == 0 {
			p.SelfLocked, p.SelfAIExclude = locked, excluded
		} else {
			p.AncestorLocked = p.AncestorLocked || locked
			p.AncestorAIExclude = p.AncestorAIExclude || excluded
		}
		p.Trashed = p.Trashed || trashed
		cur = parent
	}
	p.AncestorAIExclude = p.AncestorAIExclude || cur != ""
	p.EffectiveLocked = p.SelfLocked || p.AncestorLocked
	p.EffectiveAIExclude = p.SelfAIExclude || p.AncestorAIExclude
	return p, cur == "" && (root == "" || seen[root]), nil
}
