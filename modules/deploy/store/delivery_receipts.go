// 本机交付回执只负责防止相同确认重复受理。跨端同步、备份、任务列表清理均不读取或改写此表。
package deploystore

import (
	"database/sql"
	"errors"
	"time"

	"dashbord/modules/deploy/domain/delivery"
)

// ClaimDelivery 接收 r（delivery.Receipt，已校验的任务身份），返回本次是否取得执行权和写入错误。
// 单条插入依靠主键原子竞争，跨连接或进程不使用先查后写代替唯一约束。只有成功插入并提交后才能开始构建或远端操作。
func (s *Store) ClaimDelivery(r delivery.Receipt) (bool, error) {
	res, err := s.db.Exec(`INSERT INTO deploy_delivery_receipts(id,digest,kind,action,started_at)
        VALUES(?,?,?,?,?) ON CONFLICT(id) DO NOTHING`, r.ID, r.Digest, r.Kind, r.Action, r.StartedAt.UTC())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// DeliveryReceipt 接收 id（string，确认标识），返回已有回执和查询错误，未受理时返回空指针。
// 单行只读快照无需写锁。没有终态不表示可以重试，只有首次占用成功的执行器能启动任务。
func (s *Store) DeliveryReceipt(id string) (*delivery.Receipt, error) {
	var r delivery.Receipt
	err := s.db.QueryRow(`SELECT id,digest,kind,action,status,started_at,finished_at
        FROM deploy_delivery_receipts WHERE id=?`, id).Scan(&r.ID, &r.Digest, &r.Kind, &r.Action, &r.Status, &r.StartedAt, &r.FinishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// FinishDelivery 接收 id、digest、status（string，任务身份、原输入摘要和终态）与 at（time.Time，完成时间）。
// 返回写入或状态冲突错误。单条条件更新只接受原任务的首次终态，失败时保留已有回执，禁止按未执行处理。
func (s *Store) FinishDelivery(id, digest, status string, at time.Time) error {
	res, err := s.db.Exec(`UPDATE deploy_delivery_receipts SET status=?,finished_at=?
        WHERE id=? AND digest=? AND status='accepted' AND finished_at IS NULL`, status, at.UTC(), id, digest)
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
