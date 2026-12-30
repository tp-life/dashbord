// 长期记忆同步只使用独立聚合编号。设备许可按导出用途分别读取，不能将同步授权当作备份许可。
package practice

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
)

// memoryRecords 接收用途、可选编号，返回授权范围内的完整消息或读取错误。调用方持有快照事务，未授权时连正文也不解密。
func (s *Store) memoryRecords(purpose, id string) ([]syncer.ChangeRecord, error) {
	_, a, err := s.memoryAccess()
	if err != nil {
		return nil, err
	}
	allowed := purpose == "pre_restore_guard" || a.Enabled && (purpose == "sync" && a.Exchange || (purpose == "full_backup" || purpose == "module_snapshot") && a.Backup)
	if !allowed {
		if id != "" {
			return nil, errors.New("未授权同步长期记忆")
		}
		return nil, nil
	}
	items, _, err := s.MemoryList()
	if err != nil {
		return nil, err
	}
	out := []syncer.ChangeRecord{}
	for _, m := range items {
		if id == "" || id == m.ID {
			out = append(out, makeRec("tutor_memory", m.ID, m))
		}
	}
	return out, nil
}

// decodeMemory 接收一条远端消息，返回已验证的聚合或协议错误。拒绝物理删除，防止丢失禁止项。
func decodeMemory(r syncer.ChangeRecord) (domain.Memory, error) {
	var m domain.Memory
	if r.Deleted || json.Unmarshal(r.Payload, &m) != nil || m.ID != r.EntityID || validateMemory(m) != nil || makeRec("tutor_memory", m.ID, m).Hash != r.Hash {
		return domain.Memory{}, errors.New("记忆编号、内容或摘要不正确")
	}
	return m, nil
}

// applyMemory 接收授权后的消息和恢复标志，返回确定性合并结果。使用版本集合而非远端时间决定覆盖关系，远端写入不重新登记出站。
// 恢复时保留本机删除和禁止项，已有正文以归档中的确认版本为准。无论来源都不能恢复设备许可。
func (s *Store) applyMemory(r syncer.ChangeRecord, restore bool) (syncer.ApplyResult, error) {
	var zero syncer.ApplyResult
	item, err := decodeMemory(r)
	if err != nil {
		return zero, err
	}
	items, bans, err := s.MemoryList()
	if err != nil {
		return zero, err
	}
	oldHash := ""
	for _, old := range items {
		if old.ID != item.ID {
			continue
		}
		oldHash = makeRec("tutor_memory", old.ID, old).Hash
		if !restore || old.Erased || item.Erased {
			item, err = domain.MergeMemory(old, item)
			if err != nil {
				return zero, err
			}
		}
		break
	}
	for _, h := range item.Heads {
		if bans[domain.MemoryKey(h.Text)] {
			item = item.Erase(false)
			break
		}
	}
	hash := makeRec("tutor_memory", item.ID, item).Hash
	if hash != oldHash {
		if err = s.putMemory(item); err != nil {
			return zero, err
		}
		if len(item.Bans) > 0 {
			if err = s.suppressMemories(false); err != nil {
				return zero, err
			}
		}
	}
	// 内核比较导出摘要与已接收基线来决定是否推送。合并有新增分支时基线仍须是远端摘要，否则本地修改会被误判成已上传。
	return syncer.ApplyResult{Applied: true, NotifyChange: hash != oldHash, NeedsPush: !restore && hash != r.Hash, NewHash: r.Hash, NewHLC: r.HLC}, nil
}
