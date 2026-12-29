// Package syncledger 只核对内核出站回执，不持有业务数据，不决定实体的删除和合并规则。
package syncledger

import (
	"time"

	wbstore "github.com/tp-life/workbench/store"
)

// Receipts 是一次恢复中指定模块的出站快照。只读使用，不能跨轮次缓存。
type Receipts struct {
	ledger  *wbstore.SyncTables
	module  string
	entries map[key]wbstore.SyncOutboxItem
}

// key 使用实体类型和稳定标识共同定位，防止不同类型的同名记录互相确认。
type key struct{ kind, id string }

// Load 接收 ledger（内核账本）和 module（同步模块名），返回按实体索引的最新出站项或查询错误。
// 仅在有待恢复操作时读取一次。内核按递增序号读取，不依赖设备时钟排序，不占用业务写事务。
func Load(ledger *wbstore.SyncTables, module string) (*Receipts, error) {
	rows, err := ledger.ListSyncOutbox(module)
	if err != nil {
		return nil, err
	}
	r := &Receipts{ledger: ledger, module: module, entries: make(map[key]wbstore.SyncOutboxItem)}
	for _, row := range rows {
		r.entries[key{row.EntityType, row.EntityID}] = row
	}
	return r, nil
}

// Contains 接收 kind、id（实体类型与稳定标识）、deleted（删除标记）和 since（本次本地写入时间）。
// 返回是否已有该次变更的有效出站记录，账本读取错误原样返回。空快照表示首次写入，无需查重。
// 内核分两条语句登记，只有同一逻辑时钟同时出现在出站队列和脏状态中才算成功。
func (r *Receipts) Contains(kind, id string, deleted bool, since time.Time) (bool, error) {
	if r == nil {
		return false, nil
	}
	state, err := r.ledger.GetSyncState(r.module, kind, id)
	if err != nil || state == nil {
		return false, err
	}
	if state.Deleted != deleted || state.UpdatedAt.Before(since) {
		return false, nil
	}
	// 进程在清理待办前可能已完成上传。已确认墓碑具有唯一删除语义，不能再次把它标脏。
	// 普通更新无法仅凭时间证明内容相同，仍按实体重登，由同步引擎比对规范化摘要。
	if deleted && !state.LocalDirty && state.BaseHLC != "" {
		return true, nil
	}
	item, ok := r.entries[key{kind, id}]
	return ok && item.Deleted == deleted && !item.CreatedAt.Before(since) && item.HLC != "" && state.LocalDirty && state.LocalHLC == item.HLC, nil
}
