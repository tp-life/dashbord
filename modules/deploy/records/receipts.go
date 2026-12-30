// 本机交付回执端口由部署模块独占。执行意图不属于项目同步通道，恢复业务数据不会重放任务。
package records

import (
	"time"

	"dashbord/modules/deploy/domain/delivery"
)

// DeliveryReceipts 仅允许首次占用、按标识查询、批次登记与一次终态确认，清空内存日志不会删除执行凭证。
type DeliveryReceipts interface {
	// ClaimDelivery 接收 r（delivery.Receipt，待受理的输入），返回是否首次占用和存储错误。
	ClaimDelivery(r delivery.Receipt) (bool, error)
	// DeliveryReceipt 接收 id（string，确认标识），返回已有回执或读取错误，尚未受理时返回空指针。
	DeliveryReceipt(id string) (*delivery.Receipt, error)
	// AdvanceDeliverySlot 接收任务号、原始摘要和目标位置的新状态，仅能按确认顺序推进，返回写入或冲突错误。
	AdvanceDeliverySlot(id, digest string, slot delivery.ReceiptSlot) error
	// FinishDelivery 接收 id、digest、status（string，标识、原输入摘要和终态）、at（time.Time，完成时间），返回提交错误。
	FinishDelivery(id, digest, status string, at time.Time) error
}
