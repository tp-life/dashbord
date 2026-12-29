// 新旧数据集共享游标的回归场景。使用内存对象后端与宿主端口替身，不访问业务模块、网络或设备凭据。
package syncer

import (
	"context"
	"errors"
	"testing"
	"time"

	wbstore "github.com/tp-life/workbench/store"
	wb "github.com/tp-life/workbench/syncer"
)

// logArchive 仅为测试模块开启隔离路径，不装配业务实现。
type logArchive struct{ *memAdapter }

// PrepareDeviceArchive 接收 ctx（context.Context）、导出选项（wb.ExportOpts）和用途（string），返回原上下文，无错误。
func (*logArchive) PrepareDeviceArchive(ctx context.Context, _ wb.ExportOpts, _ string) (context.Context, error) {
	return ctx, nil
}

// TestDatasetLogIdentity 接收 t（*testing.T），覆盖重复序号、恢复、冲突期间清理及无关模块隔离。
// 无返回值，吞掉不同日志、误删旧数据、漏计容量或错误阻断其他来源时失败。
func TestDatasetLogIdentity(t *testing.T) {
	ctx := t.Context()
	st, dir := openSyncTestStore(t)
	e := New(st, dir)
	raw := wb.NewMemoryBackend()
	e.UseDatasetBackend(raw)
	owner := &logArchive{&memAdapter{mod: "a"}}
	e.Register(owner)
	be := e.BackendOverride
	const prefix = "sync/a/logs/"
	const key = prefix + "peer/00000007.enc"
	// put 接收 path、value（string），模拟两个版本独立写入物理目录。无返回值，写入失败终止用例。
	put := func(path, value string) {
		t.Helper()
		if err := raw.Put(ctx, path, []byte(value), "application/octet-stream"); err != nil {
			t.Fatal(err)
		}
	}
	put(key, "old")
	if err := be.Put(ctx, key, []byte("new"), "application/octet-stream"); !errors.Is(err, errLogCollision) {
		t.Fatal("覆盖旧位置", err)
	}
	put(datasetRoot+key, "new")
	put("sync/b/logs/peer/00000007.enc", "other")
	for _, path := range []string{"sync/a/", prefix} {
		if _, err := be.List(ctx, path); !errors.Is(err, errLogCollision) {
			t.Fatal("不同密文被合并", path, err)
		}
	}
	if rows, err := be.List(ctx, "sync/b/"); err != nil || len(rows) != 1 {
		t.Fatal("无关模块也被阻止", err)
	}
	guard := &restoreGuard{device: "self", atomicLedger: true, targets: []wb.Adapter{owner}}
	if err := e.prepareRestoreLogs(ctx, guard); !errors.Is(err, errLogCollision) || guard.heads["a"] != nil {
		t.Fatal("冲突仍出具恢复回执", err)
	}
	// 强制清理不得只保留冲突的一侧。物理用量应包括两个同名文件，避免清理报告虚增释放量。
	put("sync/a/snapshots/20261228T000000Z_peer.enc", "v1")
	put(datasetRoot+"sync/a/snapshots/20261228T000000Z_peer.enc", "v2")
	put(datasetRoot+"sync/a/snapshots/20261229T000000Z_peer.enc", "v2")
	report, err := wb.RunGC(ctx, be, nil, wbstore.SyncSettings{}, time.Now(), true)
	if err != nil || report.DeletedSnapshots != 0 || report.Usage.ObjectCount != 6 || report.Usage.ByModule["a"] != 12 {
		t.Fatal("冲突原件被清理或计量不符", report, err)
	}
	// 相同路径、相同内容可以重放，异名但相同数字位置仍须拒绝，路径是对象认证的一部分。
	put(datasetRoot+key, "old")
	if rows, err := be.List(ctx, prefix); err != nil || len(rows) != 1 || rows[0].Key != key {
		t.Fatal("同一副本未去重", rows, err)
	}
	put(prefix+"peer/7.enc", "old")
	if _, err := be.List(ctx, prefix); !errors.Is(err, errLogCollision) {
		t.Fatal("文件名补零绕过序号检查", err)
	}
}
