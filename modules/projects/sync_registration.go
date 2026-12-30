// 工作台同步接口适配。旧内核对直接返回的合入错误仅写日志，必须用 Deferred 保留失败记录的远端游标。
package projects

import (
	"context"
	"errors"
	"sync"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// registeredProjectsAdapter 只保存一次尚未解决的合入故障，防止后续写入越过失败记录。
// 不保存原始载荷、错误详情或凭据。启动重建时由内核未推进的游标重新投递。
type registeredProjectsAdapter struct {
	*ProjectsAdapter
	owner  *Module
	mu     sync.Mutex
	failed *failedRecord
}

// failedRecord 以实体类型、标识和逻辑时钟区分同一实体连续到达的多个版本。
type failedRecord struct{ kind, id, hlc string }

var errProjectSyncInterrupted = errors.New("项目变更未完整合入，已保留远端进度。请检查模块可用性，若存在未知字段或版本，请升级后重试")

// ApplyRemote 接收 ctx（同步上下文）、rec（远端记录）、base（本机基线）和 opts（授权与设备信息）。
// 返回内核能识别的延迟结果或正常回执。合入失败的原因在导出阶段统一报告，避免内核忽略错误后提交游标。
// 同步引擎按顺序投递。仅在读写故障标记时加锁，外部所有者处理期间不占用互斥锁。
func (a *registeredProjectsAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	key := failedRecord{rec.EntityType, rec.EntityID, rec.HLC}
	a.mu.Lock()
	skip := a.failed != nil && *a.failed != key
	a.mu.Unlock()
	if skip {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	// 本机业务事务先于账本提交。登记未完成期间不能以旧基线覆盖本机删除，也不能直接返回错误吞掉远端记录。
	if err := a.st.requireRemovalReceipts(); err != nil {
		return syncer.ApplyResult{Deferred: true}, nil
	}
	res, err := a.ProjectsAdapter.ApplyRemote(ctx, rec, base, opts)
	a.mu.Lock()
	defer a.mu.Unlock()
	if err != nil {
		if a.failed == nil {
			a.failed = &key
		}
		return syncer.ApplyResult{Deferred: true}, nil
	}
	if a.failed != nil && *a.failed == key {
		a.failed = nil
	}
	return res, nil
}

// liveProjectExport 仅标记实时日志导出，避免每轮在业务载荷中重复构造全部历史清理基线。
type liveProjectExport struct{}

// projectArchiveRead 标识宿主归档只读取便携正文，不能把当前数据集的字段时钟带入另一台设备的新账本。
type projectArchiveRead struct{}

// projectArchiveKey 把预检结果限定在当前适配器和单次归档请求内，其他设备和后台同步不能复用。
type projectArchiveKey struct{ adapter *registeredProjectsAdapter }

// projectArchive 保存预检时的设备、凭据授权和已规范化记录，调用结束即释放，不写磁盘。
type projectArchive struct {
	opts    syncer.ExportOpts
	records []syncer.ChangeRecord
}

// ExportAll 接收 ctx（上下文）及 opts（导出权限），返回完整记录或暂停错误。
// 失败轮次不得推送、压缩快照或清空出站队列。重试成功后由原适配器完成规范化导出。
func (a *registeredProjectsAdapter) ExportAll(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if frozen, ok := ctx.Value(projectArchiveKey{a}).(projectArchive); ok {
		// 整机导出失败时旧内核会直接跳过模块。预检之后不再查库，且拒绝把含凭据的数据交给已撤权的请求。
		if frozen.opts != opts {
			return nil, errors.New("归档期间设备或凭据策略已改变，请重新备份")
		}
		return frozen.records, nil
	}
	// 只有普通同步已经在拉取前交换基线。归档和保护副本需要保留完整元数据，不能沿用这次跳过标志。
	if ctx.Value(projectRestorePolicy{a.ProjectsAdapter}) == nil {
		ctx = context.WithValue(ctx, liveProjectExport{}, true)
	}
	records, err := a.verifiedExport(ctx, opts)
	if err != nil {
		return nil, err
	}
	// 仅普通同步可发布回执。备份预检与恢复保护副本使用独立读路径，不把恢复过程当作已完成的同步。
	if p := a.st.peerPort(); p.publish != nil && opts.DeviceID != "" && !a.st.restoring.Load() {
		// 无参回调仅在宿主确认通道启用后执行，返回同一次导出记录的声明或生成错误。
		p.publish(ctx, opts.DeviceID, func() ([]byte, error) {
			return a.receiptBody(ctx, records)
		})
	}
	return records, nil
}

// verifiedExport 以 ctx（操作上下文）和 opts（导出权限）生成一致的规范记录。返回记录或读取、登记错误，无发布副作用。
func (a *registeredProjectsAdapter) verifiedExport(ctx context.Context, opts syncer.ExportOpts) ([]syncer.ChangeRecord, error) {
	if err := a.ready(); err != nil {
		return nil, err
	}
	records, err := a.ProjectsAdapter.ExportAll(ctx, opts)
	if err != nil {
		return nil, err
	}
	// 扫描期间可能刚完成删除事务但账本登记未成功，不能把这样的视图交给内核提交。
	if err := a.ready(); err != nil {
		return nil, err
	}
	return records, nil
}

// ready 无参数，返回首个合入或本机登记故障。仅复制标记，数据库读取期间不占用互斥锁。
func (a *registeredProjectsAdapter) ready() error {
	a.mu.Lock()
	blocked := a.failed != nil
	a.mu.Unlock()
	if blocked {
		return errProjectSyncInterrupted
	}
	return a.st.requireRemovalReceipts()
}

// requireRemovalReceipts 无参数，返回尚未确认的本机删除或解绑错误，查询失败同样拒绝继续。
// 各个 EXISTS 在同一 SQLite 只读快照内执行，命中首行即停止，不能在远端合入中补发本机记录。
func (s *Store) requireRemovalReceipts() error {
	var pending bool
	if err := s.db.QueryRow(`SELECT EXISTS(SELECT 1 FROM projects_pending_removals)
 OR EXISTS(SELECT 1 FROM projects_run_profiles WHERE needs_outbox=1)
 OR EXISTS(SELECT 1 FROM projects_workflows WHERE needs_outbox=1)
 OR EXISTS(SELECT 1 FROM projects_pending_unlinks)
 OR EXISTS(SELECT 1 FROM projects_group_deletions WHERE pending_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM projects_groups WHERE recycle_pending_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM projects_items WHERE recycle_pending_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM projects_tasks WHERE recycle_pending_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM projects_iterations WHERE recycle_pending_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM projects_requirements WHERE recycle_pending_at IS NOT NULL)
 OR EXISTS(SELECT 1 FROM projects_milestones WHERE recycle_pending_at IS NOT NULL)`).Scan(&pending); err != nil {
		return err
	}
	if pending {
		return errors.New("项目变更等待同步登记，请稍后重试，持续失败请检查数据库并重启")
	}
	return nil
}

// PrepareDeviceArchive 接收 ctx（本次请求）、opts（设备与授权）和 purpose（归档用途）。
// 返回携带本次导出内容的上下文或预检错误。预检失败时旗舰必须在写入备份之前停止。
func (a *registeredProjectsAdapter) PrepareDeviceArchive(ctx context.Context, opts syncer.ExportOpts, purpose string) (context.Context, error) {
	switch purpose {
	case "full_backup", "module_snapshot":
		ctx = context.WithValue(ctx, projectArchiveRead{}, true)
		records, err := a.verifiedExport(ctx, opts)
		if err != nil {
			return ctx, err
		}
		return context.WithValue(ctx, projectArchiveKey{a}, projectArchive{opts: opts, records: records}), nil
	case "pre_restore_guard":
		// 宿主对本机保护副本有单独的凭据策略，不能直接复用可能已脱敏的整机备份。
		if err := a.ready(); err != nil {
			return ctx, err
		}
		return ctx, a.requireKnownPartitions()
	default:
		return ctx, errors.New("无法识别项目归档用途")
	}
}

// RestoreSnapshot 接收 ctx（上下文）、records（快照）和 opts（恢复权限），返回恢复数量与错误。
// 未完成的登记或合入需要先行处理，避免恢复后内核重置尚未确认的基线。
func (a *registeredProjectsAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	if err := a.ready(); err != nil {
		return syncer.RestoreResult{}, err
	}
	return a.ProjectsAdapter.RestoreSnapshot(ctx, records, opts)
}
