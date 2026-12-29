package notes

import "strings"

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

// NoteProtection 评估指定笔记的锁定、AI 排除及回收站继承状态。
func (s *Store) NoteProtection(id string) (NoteProtection, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return NoteProtection{}, ErrNotFound
	}
	var parentID string
	var selfLocked, selfAIExcl, trashed bool
	err := s.db.QueryRow(`
		SELECT COALESCE(parent_id, ''), (lock_iter > 0), ai_exclude, (deleted_at IS NOT NULL)
		FROM notes_pages WHERE id=?`, id).Scan(&parentID, &selfLocked, &selfAIExcl, &trashed)
	if err != nil {
		return NoteProtection{}, ErrNotFound
	}
	p := NoteProtection{
		NoteID:        id,
		SelfLocked:    selfLocked,
		SelfAIExclude: selfAIExcl,
		Trashed:       trashed,
	}
	cur := parentID
	seen := map[string]bool{id: true}
	for depth := 0; cur != "" && depth < 64; depth++ {
		if seen[cur] {
			break
		}
		seen[cur] = true
		var nextParent string
		var ancLocked, ancAIExcl, ancTrashed bool
		err := s.db.QueryRow(`
			SELECT COALESCE(parent_id, ''), (lock_iter > 0), ai_exclude, (deleted_at IS NOT NULL)
			FROM notes_pages WHERE id=?`, cur).Scan(&nextParent, &ancLocked, &ancAIExcl, &ancTrashed)
		if err != nil {
			break
		}
		if ancLocked {
			p.AncestorLocked = true
		}
		if ancAIExcl {
			p.AncestorAIExclude = true
		}
		if ancTrashed {
			p.Trashed = true
		}
		cur = nextParent
	}
	// 同步暂缺祖先、异常深度或循环引用时无法证明上级允许，按排除处理。
	if cur != "" {
		p.AncestorAIExclude = true
	}
	p.EffectiveLocked = p.SelfLocked || p.AncestorLocked
	p.EffectiveAIExclude = p.SelfAIExclude || p.AncestorAIExclude
	return p, nil
}
