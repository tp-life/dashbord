// 启动时本地账本无法恢复的模块保留同步目录和错误状态，禁止将读失败解释为远端应删除的数据。
package syncledger

import (
	"context"
	"errors"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// Paused 指定暂时停用的模块标识。实例只读，无需锁。下次启动补登记成功后重新装配原适配器。
type Paused string

var _ syncer.Adapter = Paused("")
var errPaused = errors.New("本机变更登记未完成，已暂停此模块同步。请检查数据库后重启以重试")

// Module 无参数，返回原模块名，不产生错误，保留目录、优先级与刷新元数据。
func (p Paused) Module() string { return string(p) }

// ExportAll 接收上下文和导出选项，返回空结果及暂停错误，避免空快照覆盖已有备份。
func (Paused) ExportAll(context.Context, syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	return nil, errPaused
}

// ExportEntity 接收上下文、类型与实体标识、导出选项，返回暂停错误，禁止把读取失败当作墓碑。
func (Paused) ExportEntity(context.Context, string, string, syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	return nil, errPaused
}

// ApplyRemote 接收上下文、远端记录、基线与合入选项，返回延迟处理标记，无直接错误。
// 内核 v0.6.1 遇到非空错误仅记录日志，仍可能推进游标。必须显式延后，暂停原因由导出阶段报告。
func (Paused) ApplyRemote(context.Context, syncer.ChangeRecord, *wbstore.SyncState, syncer.ApplyOpts) (syncer.ApplyResult, error) {
	return syncer.ApplyResult{Deferred: true}, nil
}

// PrepareDeviceArchive 接收上下文、导出选项和用途，返回原上下文与暂停错误。
// 旗舰在创建整机归档前检查，防止内核跳过暂停通道后生成不完整的备份。
func (Paused) PrepareDeviceArchive(ctx context.Context, _ syncer.ExportOpts, _ string) (context.Context, error) {
	return ctx, errPaused
}

// RestoreSnapshot 接收上下文、快照记录和合入选项，返回零值和暂停错误，保留现有基线。
func (Paused) RestoreSnapshot(context.Context, []syncer.ChangeRecord, syncer.ApplyOpts) (syncer.RestoreResult, error) {
	return syncer.RestoreResult{}, errPaused
}
