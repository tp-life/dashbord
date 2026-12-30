// 本机交付回执防止重复受理，按原批次保留执行结论。跨端同步、备份、任务列表清理均不读取或改写这些表。
package deploystore

import (
	"database/sql"
	"time"

	"dashbord/modules/deploy/domain/delivery"
)

// ClaimDelivery 接收 r（delivery.Receipt，已校验的任务身份及初始批次），返回本次是否取得执行权和写入错误。
// 主键原子竞争与登记全部位置共用一个短事务。任一位置未落库则整体回滚，不能在事务提交前启动构建或远端操作。
func (s *Store) ClaimDelivery(r delivery.Receipt) (bool, error) {
	if (r.Kind == "batch") != (len(r.Slots) > 0) {
		return false, delivery.ErrRequestConflict
	}
	if _, err := r.BatchProgress(); err != nil {
		return false, err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO deploy_delivery_receipts(id,digest,kind,action,started_at,slot_count)
        VALUES(?,?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, r.ID, r.Digest, r.Kind, r.Action, r.StartedAt.UTC(), len(r.Slots))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	if err != nil || n != 1 {
		return false, err
	}
	if len(r.Slots) > 0 {
		stmt, err := tx.Prepare(`INSERT INTO deploy_delivery_slots(request_id,wave,position) VALUES(?,?,?)`)
		if err != nil {
			return false, err
		}
		defer stmt.Close()
		for _, slot := range r.Slots {
			if slot.State != "queued" {
				return false, delivery.ErrRequestConflict
			}
			if _, err = stmt.Exec(r.ID, slot.Wave, slot.Position); err != nil {
				return false, err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// DeliveryReceipt 接收 id（string，确认标识），返回已有回执和查询错误，未受理时返回空指针。
// 同一条查询读取父记录与全部批次，避免并发收尾时拼出两个时点的结论。左连接兼容旧版和单实例，无需额外写锁。
func (s *Store) DeliveryReceipt(id string) (*delivery.Receipt, error) {
	rows, err := s.db.Query(`SELECT r.id,r.digest,r.kind,r.action,
          CASE WHEN r.outcome_unknown=1 THEN 'unverified' ELSE r.status END,r.started_at,r.finished_at,r.slot_count,
          COALESCE(d.wave,0),COALESCE(d.position,0),COALESCE(d.state,'')
        FROM deploy_delivery_receipts r LEFT JOIN deploy_delivery_slots d ON d.request_id=r.id
        WHERE r.id=? ORDER BY d.wave,d.position`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var r delivery.Receipt
	var count int
	for rows.Next() {
		var slot delivery.ReceiptSlot
		if err = rows.Scan(&r.ID, &r.Digest, &r.Kind, &r.Action, &r.Status, &r.StartedAt, &r.FinishedAt, &count, &slot.Wave, &slot.Position, &slot.State); err != nil {
			return nil, err
		}
		if slot.Wave != 0 {
			r.Slots = append(r.Slots, slot)
		}
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	if r.ID == "" {
		return nil, nil
	}
	if count != len(r.Slots) {
		return nil, delivery.ErrRequestConflict
	}
	if _, err = r.BatchProgress(); err != nil {
		return nil, err
	}
	return &r, nil
}

// AdvanceDeliverySlot 接收 id、digest（string，任务号与原始摘要）和 slot（delivery.ReceiptSlot，位置及新状态）。
// 返回写入或冲突错误。并行成员只改自己的位置，启动前在同一条原子更新中检查完整位置数和所有前批的结论。
// 只核对仍存在的前批成员会漏掉已丢失的回执。完整性检查仅约束新启动，允许已在执行的同批成员继续写入结果。
// 不在数据库事务中进行网络调用。登记后进程中断会保留待核实，只有同一受理中的执行器才能写入结果。
func (s *Store) AdvanceDeliverySlot(id, digest string, slot delivery.ReceiptSlot) error {
	prev, err := slot.PreviousState()
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE deploy_delivery_slots SET state=?
        WHERE request_id=? AND wave=? AND position=? AND state=?
          AND EXISTS(SELECT 1 FROM deploy_delivery_receipts r
              WHERE r.id=? AND r.digest=? AND r.kind='batch' AND r.status='accepted'
                AND (?<>'started' OR (
                    r.slot_count=(SELECT COUNT(*) FROM deploy_delivery_slots WHERE request_id=r.id)
                    AND (?=1 OR EXISTS(SELECT 1 FROM deploy_delivery_slots WHERE request_id=r.id AND wave=?))
                    AND NOT EXISTS(SELECT 1 FROM deploy_delivery_slots WHERE request_id=r.id AND wave<? AND state<>'success')
                )))`, slot.State, id, slot.Wave, slot.Position, prev, id, digest, slot.State, slot.Wave, slot.Wave-1, slot.Wave)
	return deliveryUpdated(res, err)
}

// FinishDelivery 接收 id、digest、status（string，任务身份、原输入摘要和终态）与 at（time.Time，完成时间）。
// 返回写入或状态冲突错误。条件更新只接受首次终态，缺少任一成功记录时禁止写成整批成功。失败或取消可留下未决位置。
func (s *Store) FinishDelivery(id, digest, status string, at time.Time) error {
	// 单项执行器已经停止，但目标修改无法核实时，必须保留结束时间。整批仍按独立位置报告未决结果。
	unknown := status == "unverified"
	if unknown {
		status = "error"
	}
	res, err := s.db.Exec(`UPDATE deploy_delivery_receipts SET status=?,finished_at=?,outcome_unknown=?
        WHERE id=? AND digest=? AND status='accepted' AND finished_at IS NULL
          AND (?<>'success' OR slot_count=(SELECT count(*) FROM deploy_delivery_slots WHERE request_id=? AND state='success'))`,
		status, at.UTC(), unknown, id, digest, status, id)
	return deliveryUpdated(res, err)
}

// deliveryUpdated 接收 res（sql.Result，条件写入结果）和 err（执行错误），返回原错误或状态冲突。
// 每次只允许一个任务或位置发生变化，零行不得视为确认成功，无需再次查询或持锁。
func deliveryUpdated(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return delivery.ErrRequestConflict
	}
	return nil
}
