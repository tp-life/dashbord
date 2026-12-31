// 外部任务的结束结果由来源模块判定。日程只按本次核对过的块标识和版本释放未来占用，历史不做物理删除。
package schedule

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/tp-life/workbench/broker"
)

// pendingSlot 是单次核对用的最小版本投影，不把标题、其他模块引用或本地账本发给调用者。
type pendingSlot struct {
	ID      string    `json:"id"`
	Ref     string    `json:"ref"`
	Updated time.Time `json:"updated_at"`
}

// pendingReferenceBlocks 接收 ctx（上下文）、caller（认证来源）、raw（上页尾标识），返回下一页未来时间块或授权、读取错误。
// 按稳定标识翻页，不使用偏移量，释放上一批时不会跳过下一页。单条只读语句无需额外锁。
func (m *Module) pendingReferenceBlocks(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	if err := m.authorizeBlocks(caller); err != nil {
		return nil, err
	}
	var in struct {
		After string `json:"after"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil, errors.New("时间块游标无效")
	}
	rows, err := m.st.db().QueryContext(ctx, `SELECT id,external_ref,updated_at FROM schedule_time_blocks
 WHERE external_source=? AND id>? AND external_ref<>'' AND status='planned' AND deleted_at IS NULL AND start_at>? ORDER BY id LIMIT 128`, caller.ID, in.After, m.now().UTC())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	items := []pendingSlot{}
	for rows.Next() {
		var b pendingSlot
		if err = rows.Scan(&b.ID, &b.Ref, &b.Updated); err != nil {
			return nil, err
		}
		items = append(items, b)
	}
	next := ""
	if len(items) == 128 {
		next = items[127].ID
	}
	return map[string]any{"items": items, "next": next}, rows.Err()
}

// releaseReferenceBlocks 接收 ctx（上下文）、caller（认证来源）和 raw（来源任务版本、结束时间及原块版本），返回释放数量或校验、事务错误。
// 仅更新相同身份、仍未开始且版本不变的计划块。已开始、已完成、其他来源和重新安排的块不能被迟到消息覆盖。
func (m *Module) releaseReferenceBlocks(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	if err := m.authorizeBlocks(caller); err != nil {
		return nil, err
	}
	var in struct {
		Items []struct {
			pendingSlot
			Version time.Time `json:"version"`
			Ended   time.Time `json:"ended"`
		} `json:"items"`
	}
	if json.Unmarshal(raw, &in) != nil || len(in.Items) == 0 || len(in.Items) > 128 {
		return nil, errors.New("结束清单无效")
	}
	tx, err := m.st.db().BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	now := m.now().UTC()
	var released []string
	for _, item := range in.Items {
		if item.ID == "" || item.Ref == "" || item.Updated.IsZero() || item.Version.IsZero() || item.Ended.IsZero() || item.Version.Before(item.Ended) {
			return nil, errors.New("缺少任务或时间块版本")
		}
		// 来源可能先结束，已通过资格核对的旧确认随后才写入。新块按当时的来源版本判断先后，
		// 不依赖两端创建时钟。相同或更新的来源版本无法证明属于结束前，保留以免误伤重开后的安排。
		// 旧块仍按创建时间判断。块版本、归属和未开始条件与释放同一语句核对，重复投递不再写出站。
		res, err := tx.ExecContext(ctx, `UPDATE schedule_time_blocks SET status='released',updated_at=?
 WHERE id=? AND external_source=? AND external_ref=? AND updated_at=? AND deleted_at IS NULL AND status='planned'
 AND start_at>? AND start_at>? AND (external_version<? OR (external_version IS NULL AND created_at<=?))`,
			now, item.ID, caller.ID, item.Ref, item.Updated.UTC(), now, item.Ended.UTC(), item.Ended.UTC(), item.Ended.UTC())
		if err != nil {
			return nil, err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n == 1 {
			released = append(released, item.ID)
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	for _, id := range released {
		m.st.recordSync(SyncModSchedule, "time_block", id, false)
	}
	if len(released) > 0 {
		m.changed("已释放未开始的执行时间块")
	}
	return map[string]int{"released": len(released)}, nil
}
