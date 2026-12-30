// 长期记忆的 SQLite 适配器。设备权限、服务使用记录与可迁移正文分表保存，所有修改在模块事务内完成。
package practice

import (
	"dashbord/modules/practice/application"
	"dashbord/modules/practice/domain"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/syncer"
)

// memoryAccess 无参数，返回本机所有者及独立授权。单行快照读取，无记录时全部关闭，读取失败不放行。
func (s *Store) memoryAccess() (string, application.MemoryAccess, error) {
	var a application.MemoryAccess
	var owner string
	err := s.db().QueryRow("SELECT owner,revision,enabled,exchange,backup FROM practice_memory_access WHERE id=1").Scan(&owner, &a.Revision, &a.Enabled, &a.Exchange, &a.Backup)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return owner, a, err
}

// MemoryAccess 接收宿主身份，返回绑定到本机单用户库的授权，拒绝匿名或身份变化。
func (s *Store) MemoryAccess(owner string) (application.MemoryAccess, error) {
	saved, a, err := s.memoryAccess()
	if err != nil || owner == "" || saved != "" && saved != owner {
		return application.MemoryAccess{}, errors.New("无法核对本机记忆许可")
	}
	return a, nil
}

// SetMemoryAccess 接收身份与新许可，返回写入错误。事务内已核验版本；只保存本机权限，不能随备份迁移到其他设备。
// 重新开启同步时为所有现有条目补登出站意图，避免关闭期间的更正未进入增量同步。
func (s *Store) SetMemoryAccess(owner string, a application.MemoryAccess) error {
	if s.tx == nil {
		return errors.New("缺少许可写入事务")
	}
	old, err := s.MemoryAccess(owner)
	if err != nil {
		return err
	}
	if _, err = s.tx.Exec("INSERT OR REPLACE INTO practice_memory_access(id,owner,revision,enabled,exchange,backup) VALUES(1,?,?,?,?,?)", owner, a.Revision, a.Enabled, a.Exchange, a.Backup); err != nil {
		return err
	}
	if !a.Enabled {
		// 总开关关闭后即使再次开启，也不得恢复原来源许可。与设备权限在同一事务中失效。
		if _, err = s.tx.Exec("DELETE FROM practice_memory_grants"); err != nil {
			return err
		}
	}
	if a.Exchange && !old.Exchange {
		all, _, err := s.MemoryList()
		if err != nil {
			return err
		}
		for _, m := range all {
			s.recordSyncChange("tutor_memory", m.ID, false)
		}
	}
	return s.intentErr
}

// validateMemory 接收聚合，返回业务、稳定编号或协议体积错误。远端消息与本地修改使用相同边界。
func validateMemory(m domain.Memory) error {
	if err := m.Validate(); err != nil {
		return err
	}
	if uuid.Validate(m.ID) != nil {
		return errors.New("无效记忆编号")
	}
	for _, id := range m.Seen {
		if uuid.Validate(id) != nil {
			return errors.New("无效记忆修订编号")
		}
	}
	for _, h := range m.Heads {
		if h.Goal != "" && uuid.Validate(h.Goal) != nil {
			return errors.New("无效目标引用")
		}
	}
	raw, err := json.Marshal(m)
	if err != nil || len(raw) > syncer.MaxEntityPayloadBytes {
		return errors.New("记忆超过协议长度限制")
	}
	return nil
}

// MemoryList 无参数，返回按编号排序的记忆及全部禁止摘要。单一游标读取一致快照，不在遍历期间另取数据库连接。
func (s *Store) MemoryList() ([]domain.Memory, map[string]bool, error) {
	rows, err := s.db().Query("SELECT id,body FROM practice_memories ORDER BY id")
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	out := []domain.Memory{}
	bans := map[string]bool{}
	for rows.Next() {
		var id, raw string
		if err = rows.Scan(&id, &raw); err != nil {
			return nil, nil, err
		}
		if cipher := s.wb.Cipher(); cipher != nil {
			if raw, err = cipher.Decrypt(raw); err != nil {
				return nil, nil, err
			}
		}
		var m domain.Memory
		if json.Unmarshal([]byte(raw), &m) != nil || m.ID != id || validateMemory(m) != nil {
			return nil, nil, errors.New("记忆读取失败，请核对本机数据")
		}
		for _, key := range m.Bans {
			bans[key] = true
		}
		out = append(out, m)
	}
	return out, bans, rows.Err()
}

// putMemory 接收聚合，返回校验、加密或写入错误。调用方必须持有事务，不登记出站，供本地和远端共用。
func (s *Store) putMemory(m domain.Memory) error {
	if s.tx == nil {
		return errors.New("缺少记忆写入事务")
	}
	if err := validateMemory(m); err != nil {
		return err
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	body := string(raw)
	if cipher := s.wb.Cipher(); cipher != nil {
		if body, err = cipher.Encrypt(body); err != nil {
			return err
		}
	}
	// 本地修订、远端合并和删除统一清理旧许可。重复应用没有内容差异的消息不会进入此处。
	if _, err = s.tx.Exec("DELETE FROM practice_memory_grants WHERE memory_id=?", m.ID); err != nil {
		return err
	}
	_, err = s.tx.Exec("INSERT OR REPLACE INTO practice_memories(id,body) VALUES(?,?)", m.ID, body)
	return err
}

// SaveMemory 接收本机确认的聚合，返回写入或出站登记错误。删除保留无正文的禁止标记，不能生成可被旧备份覆盖的物理墓碑。
func (s *Store) SaveMemory(m domain.Memory) error {
	if err := s.putMemory(m); err != nil {
		return err
	}
	s.recordSyncChange("tutor_memory", m.ID, false)
	if len(m.Bans) > 0 {
		return s.suppressMemories(true)
	}
	return s.intentErr
}

// suppressMemories 接收本地写入标志，返回清理错误。禁止项优先于其他设备或其他编号的同文条目，清理与禁止登记共用事务。
func (s *Store) suppressMemories(local bool) error {
	all, bans, err := s.MemoryList()
	if err != nil {
		return err
	}
	for _, m := range all {
		for _, h := range m.Heads {
			if bans[domain.MemoryKey(h.Text)] {
				if err = s.putMemory(m.Erase(false)); err != nil {
					return err
				}
				if local {
					s.recordSyncChange("tutor_memory", m.ID, false)
				}
				break
			}
		}
	}
	return s.intentErr
}

// TutorMemories 接收身份及本次已选择的范围，返回最小授权资料、最早到期秒或错误。许可和正文共用只读事务，禁止在每条记录上分别获取不同快照。
func (s *Store) TutorMemories(owner string, in domain.TutorInput) ([]string, int64, error) {
	if len(in.Memories) > 5 {
		return nil, 0, errors.New("一次最多使用五条记忆")
	}
	tx, err := s.wb.DB().Begin()
	if err != nil {
		return nil, 0, err
	}
	defer tx.Rollback()
	u := &Store{wb: s.wb, tx: tx}
	a, err := u.MemoryAccess(owner)
	if err != nil || !a.Enabled || a.Revision != in.Access {
		return nil, 0, errors.New("本机记忆许可已失效")
	}
	all, bans, err := u.MemoryList()
	if err != nil {
		return nil, 0, err
	}
	byID := map[string]domain.Memory{}
	for _, m := range all {
		byID[m.ID] = m
	}
	out := []string{}
	var expires int64
	now := time.Now().Unix()
	for _, ref := range in.Memories {
		item := byID[ref.ID]
		if _, err := item.CheckScope(domain.MemoryRef{ID: ref.ID, Version: item.Version()}, in.Purpose, in.Goal, bans, now); err != nil {
			return nil, 0, err
		}
		if end := item.Heads[0].Expires; expires == 0 || expires > end {
			expires = end
		}
		basis, err := u.memoryBasis(item, now)
		if err != nil {
			return nil, 0, errors.New("无法核对所选记忆的依据")
		}
		text, err := item.RecallWithBasis(ref, in.Purpose, in.Goal, bans, time.Now().Unix(), basis)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, text)
		delete(byID, ref.ID)
	}
	return out, expires, tx.Commit()
}
