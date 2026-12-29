// 设备备份和恢复前保护都显式请求独立的自足归档。实时日志与冷启动同步只包含常规记录。
package notes

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/tp-life/workbench/syncer"
	"time"
)

// archiveKey 以适配器实例隔离单次归档内容，不读进程全局开关或调用栈。
type archiveKey struct{ adapter *NotesAdapter }
type archiveMissingKey struct{ adapter *NotesAdapter }

// ArchiveMissingCount 从 ctx（归档请求上下文）读取本次缺项数量。无归档时返回零，无错误。
// 采用按实例隔离的值，避免并发设备备份和时间点归档互相覆盖告警。
func (a *NotesAdapter) ArchiveMissingCount(ctx context.Context) int {
	count, _ := ctx.Value(archiveMissingKey{a}).(int)
	return count
}

// WithAssetsDir 注入 dir（string，本机附件目录），返回当前适配器，仅在注册前调用，无错误。
func (a *NotesAdapter) WithAssetsDir(dir string) *NotesAdapter { a.assetsDir = dir; return a }

// PrepareDeviceArchive 按 purpose（string，整机备份或恢复前保护）准备完整数据。
// ctx 用于取消，opts 指定设备和凭据策略。返回隔离的上下文或预检错误，不改变同步开关。
func (a *NotesAdapter) PrepareDeviceArchive(ctx context.Context, opts syncer.ExportOpts, purpose string) (context.Context, error) {
	p := BackupPurpose(purpose)
	if p != PurposeFullBackup && p != PurposePreRestoreGuard && p != PurposeModuleSnapshot {
		return nil, errors.New("不支持的归档用途")
	}
	b, err := a.ExportBackup(ctx, BackupExportOpts{Purpose: p, IncludeAssets: true, IncludeRevisions: true, AssetsDir: a.assetsDir, DeviceID: opts.DeviceID, DeviceName: opts.DeviceName, IncludeCredentials: opts.IncludeCredentials})
	if err != nil {
		return nil, err
	}
	// 导出时间由外层设备归档记录，避免仅因重复备份的时间变化而重新上传全部原件。
	b.Manifest.ExportedAt = time.Time{}
	records := b.Records
	b.Records = nil
	raw, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	records = append(records, syncer.ChangeRecord{EntityType: "notes_archive_v1", EntityID: "manifest", Payload: raw, Hash: SHA256Hex(raw)})
	ctx = context.WithValue(ctx, archiveMissingKey{a}, len(b.Manifest.MissingItems))
	return context.WithValue(ctx, archiveKey{a}, records), nil
}

// RestoreSnapshot 还原 records（快照记录）及独立归档，opts 为合入策略，ctx 用于取消。
// 返回统计和缺项警告，清单重复、无效或校验失败时不写入。旧快照不触碰未覆盖的附件类别。
func (a *NotesAdapter) RestoreSnapshot(ctx context.Context, records []syncer.ChangeRecord, opts syncer.ApplyOpts) (syncer.RestoreResult, error) {
	var b BackupBundle
	var found bool
	for _, r := range records {
		if r.EntityType != "notes_archive_v1" {
			b.Records = append(b.Records, r)
			continue
		}
		var meta BackupBundle
		if found || r.Deleted || r.EntityID != "manifest" || json.Unmarshal(r.Payload, &meta) != nil || len(meta.Records) > 0 || r.Hash != SHA256Hex(r.Payload) {
			return syncer.RestoreResult{}, errors.New("笔记归档清单损坏或重复")
		}
		found = true
		b.Manifest, b.Assets = meta.Manifest, meta.Assets
	}
	if !found {
		return a.restoreRows(ctx, records, opts)
	}
	res, err := a.RestoreBackupWithAssets(ctx, b, RestoreBackupOpts{ApplyOpts: opts, AssetsDir: a.assetsDir})
	for _, missing := range b.Manifest.MissingItems {
		res.Warnings = append(res.Warnings, missing.Reason)
	}
	return res, err
}
