// 本机来源许可只保存不含正文的版本标识。读取时先过滤许可，再从学习模块自有的历史选择器核对可见性与版本。
package practice

import (
	"dashbord/modules/practice/domain"
	"errors"
)

// sourceRatings 接收当前允许核对的来源，返回版本一致且仍可访问的评级。空范围立即结束，禁止退化为全库查询，读取失败返回错误。
func (s *Store) sourceRatings(refs []domain.MemorySource) (map[domain.MemorySource]string, error) {
	out := map[domain.MemorySource]string{}
	if len(refs) == 0 {
		return out, nil
	}
	q := recordQuery{}
	wanted := map[domain.GoalRecord]domain.MemorySource{}
	for _, ref := range refs {
		wanted[ref.GoalRecord] = ref
		q.Refs = append(q.Refs, ref.GoalRecord)
	}
	rows, err := s.goalRecordsForReview(q)
	if err != nil {
		return nil, err
	}
	for _, row := range rows {
		if ref, ok := wanted[row.GoalRecord]; ok && ref.Version == row.Stamp {
			out[ref] = row.Grade
		}
	}
	return out, nil
}

// VerifySources 接收本次明确选择的记录 refs，返回缺失、撤回或版本不一致错误。只读取同一事务内的记录，不改变设备授权。
func (s *Store) VerifySources(refs []domain.MemorySource) error {
	valid, err := s.sourceRatings(refs)
	if err != nil || len(valid) != len(refs) {
		return errors.New("依据已变更、已撤回或尚未同步，请重新选择")
	}
	return nil
}

// AuthorizeSources 接收记忆 m、用户明确勾选的摘要列表 stamps 与许可方向 grant，返回版本或存储错误。只有授权时核对原始记录，撤回不能依赖仍可读取的原件。
func (s *Store) AuthorizeSources(m domain.Memory, stamps []string, grant bool) error {
	if s.tx == nil || len(m.Heads) != 1 || len(stamps) == 0 || len(stamps) > 10 {
		return errors.New("请核对记忆及所选依据")
	}
	h := m.Heads[0]
	wanted := map[string]domain.MemorySource{}
	for _, ref := range h.Records {
		wanted[ref.Version] = ref
	}
	var refs []domain.MemorySource
	for _, stamp := range stamps {
		ref, ok := wanted[stamp]
		if !ok {
			return errors.New("存在重复或不属于本条记忆的依据")
		}
		refs = append(refs, ref)
		delete(wanted, stamp)
	}
	if grant {
		if err := s.VerifySources(refs); err != nil {
			return err
		}
	}
	// 许可与控制版本由调用方在同一事务更新。远端只同步关联，绝不通过该路径授予权限。
	for _, ref := range refs {
		query := "DELETE FROM practice_memory_grants WHERE memory_id=? AND revision=? AND stamp=?"
		if grant {
			query = "INSERT OR IGNORE INTO practice_memory_grants(memory_id,revision,stamp) VALUES(?,?,?)"
		}
		if _, err := s.tx.Exec(query, m.ID, h.Revision, ref.Version); err != nil {
			return err
		}
	}
	return nil
}

// memoryBasis 接收单条记忆与当前秒，返回该修订在本设备获准并通过版本核对的记录。冲突、删除或过期时不读取任何来源，许可与解析共用当前快照。
func (s *Store) memoryBasis(m domain.Memory, now int64) (domain.MemoryBasis, error) {
	basis := domain.MemoryBasis{Allowed: map[domain.MemorySource]bool{}}
	if len(m.Heads) != 1 || len(m.Heads[0].Records) == 0 {
		return basis, nil
	}
	h := m.Heads[0]
	rows, err := s.db().Query("SELECT stamp FROM practice_memory_grants WHERE memory_id=? AND revision=?", m.ID, h.Revision)
	if err != nil {
		return basis, err
	}
	grants := map[string]bool{}
	for rows.Next() {
		var stamp string
		if err = rows.Scan(&stamp); err != nil {
			rows.Close()
			return basis, err
		}
		grants[stamp] = true
	}
	// 先关闭游标，避免单连接宿主在读取原始记录时阻塞。过期后仅保留撤回入口。
	rows.Close()
	if err = rows.Err(); err != nil {
		return basis, err
	}
	var refs []domain.MemorySource
	for _, ref := range h.Records {
		if grants[ref.Version] {
			basis.Allowed[ref] = true
			if now >= h.Reviewed && now < h.Expires {
				refs = append(refs, ref)
			}
		}
	}
	basis.Visible, err = s.sourceRatings(refs)
	return basis, err
}
