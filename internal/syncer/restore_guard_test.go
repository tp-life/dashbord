// 宿主使用通用测试适配器验证选择范围及故障时序，测试不访问业务模块表。
package syncer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	wb "github.com/tp-life/workbench/syncer"
)

// failedGuardAdapter 模拟一个仍能接收恢复但不可完整导出的本机模块。
type failedGuardAdapter struct{ *memAdapter }

// ExportAll 接收上下文与导出选项，始终返回空记录和模拟的私密错误，用于验证失败时不会把原始内容传到前端。
func (a failedGuardAdapter) ExportAll(context.Context, wb.ExportOpts) ([]wb.ChangeRecord, error) {
	return nil, errors.New("private-test-value")
}

// TestGuardSelectedModules 接收 t（*testing.T）管理宿主与临时目录，无返回值。
// 缺席、重复、导出失败仍发布副本或未选择模块影响本次保护时失败。
func TestGuardSelectedModules(t *testing.T) {
	st, dir := openSyncTestStore(t)
	e := New(st, dir)
	e.BackendOverride = wb.NewMemoryBackend()
	e.Register(&memAdapter{mod: "a", data: map[string]string{"one": "local"}})
	e.Register(failedGuardAdapter{&memAdapter{mod: "b"}})
	for _, mods := range [][]string{{"missing"}, {"a", "a"}, {"a", "b"}} {
		if _, err := e.restoreContext(t.Context(), "backups/source", mods); err == nil || err.Error() == "private-test-value" {
			t.Fatal("保护失败未中止或暴露错误", mods)
		}
	}
	root := filepath.Join(dir, "pre-restore-backups")
	if files, _ := os.ReadDir(root); len(files) != 0 {
		t.Fatal("发布了不完整的保护副本")
	}
	if _, err := e.restoreContext(t.Context(), "backups/source", []string{"a"}); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(root); err != nil || len(files) != 1 {
		t.Fatal("选择范围不正确", err)
	}
}

// TestRestoreFirstEpoch 接收 t（*testing.T），无返回值。模拟内核第一次恢复时读取元数据并写回代次的顺序。
// 预览提前改变来源、接受其他代次、切换桶或二次刷新预期代次均视为失败。只操作独立测试库和内存对象。
func TestRestoreFirstEpoch(t *testing.T) {
	st, dir := openSyncTestStore(t)
	e := New(st, dir)
	be := wb.NewMemoryBackend()
	e.UseDatasetBackend(be)
	e.Register(&memAdapter{mod: "a"})
	ctx := t.Context()
	cfg, err := st.GetSyncSettings()
	if err != nil || cfg.KeyEpoch != 0 {
		t.Fatal("测试需要尚未同步的设备", err)
	}
	if err := be.Put(ctx, "meta.json", []byte(`{"key_epoch":3}`), "application/json"); err != nil {
		t.Fatal(err)
	}
	ids := []string{"a"}
	preview, err := e.newGuardContext(ctx, "backups/source", ids, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.BackendOverride.Get(preview, "meta.json"); err != nil || !preview.Value(restoreIntent{}).(*restoreGuard).matchesSettings(cfg) {
		t.Fatal("只读预览改变来源", err)
	}
	restore, err := e.restoreContext(ctx, "backups/source", ids)
	if err != nil {
		t.Fatal(err)
	}
	g := restore.Value(restoreIntent{}).(*restoreGuard)
	if _, err := e.BackendOverride.Get(restore, "meta.json"); err != nil || g.matchesSettings(cfg) {
		t.Fatal("未检查首次代次写回", err)
	}
	cfg.KeyEpoch = 3
	if _, err := st.SaveSyncSettings(cfg); err != nil || !g.matchesSettings(cfg) {
		t.Fatal("无法接受本次元数据对应的代次", err)
	}
	// 内核已完成验密。即使再次读取元数据，也不能把后来的轮换或桶变更纳入原确认。
	if err := be.Put(ctx, "meta.json", []byte(`{"key_epoch":4}`), "application/json"); err != nil {
		t.Fatal(err)
	}
	if _, err := e.BackendOverride.Get(restore, "meta.json"); err != nil {
		t.Fatal(err)
	}
	cfg.KeyEpoch = 4
	if g.matchesSettings(cfg) {
		t.Fatal("后续代次复用了首次确认")
	}
	cfg.KeyEpoch = 3
	cfg.Bucket += "-other"
	if g.matchesSettings(cfg) {
		t.Fatal("首次写回放宽了存储桶校验")
	}
}
