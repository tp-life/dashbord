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
