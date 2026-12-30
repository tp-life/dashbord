// 整机备份只使用宿主内存适配器和对象服务，模拟真实业务模块的成功、空集合和失败应答。
package syncer

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	wb "github.com/tp-life/workbench/syncer"
)

// archiveProbe 记录模块导出次数，可在业务读取结束时模拟用户改变同步设置。
type archiveProbe struct {
	*memAdapter
	calls    int
	onExport func()
}

// PrepareDeviceArchive 接收 ctx（请求上下文）、opts（导出策略）和 purpose（用途），返回原上下文，无错误。
// 让模拟模块启用版本化目录，便于区分旧版恢复回退与新版备份去重。
func (p *archiveProbe) PrepareDeviceArchive(ctx context.Context, opts wb.ExportOpts, purpose string) (context.Context, error) {
	return ctx, nil
}

// ExportAll 接收 ctx（调用上下文）、opts（本机策略），返回模拟记录或导出错误。
// 单个用例顺序执行，回调恰好发生在查询后、提交前，无需实际启动竞态任务。
func (p *archiveProbe) ExportAll(ctx context.Context, opts wb.ExportOpts) ([]wb.ChangeRecord, error) {
	p.calls++
	rows, err := p.memAdapter.ExportAll(ctx, opts)
	if p.onExport != nil {
		p.onExport()
	}
	return rows, err
}

// TestDeviceArchiveCommit 接收 t（测试上下文），无返回值。导出失败被跳过、空模块丢失、重复导出、
// 归档已删除仍去重、并行撤权后仍写入或 HTTP 泄漏导出错误时终止测试。
func TestDeviceArchiveCommit(t *testing.T) {
	ctx := t.Context()
	st, dir := openSyncTestStore(t)
	cfg, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Passphrase = "archive-test-passphrase"
	cfg.SyncCredentials = true
	if _, err = st.SaveSyncSettings(cfg); err != nil {
		t.Fatal(err)
	}
	e := New(st, dir)
	defer e.Close()
	e.KDFMinIters = 1000
	be := wb.NewMemoryBackend()
	e.UseDatasetBackend(be)
	source := &archiveProbe{memAdapter: &memAdapter{mod: "a", data: map[string]string{"one": "保留正文"}}}
	e.Register(source)
	e.Register(failedGuardAdapter{&memAdapter{mod: "b"}})
	rec := httptest.NewRecorder()
	e.archiveRoute(http.NotFoundHandler()).ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sync/backups", strings.NewReader(`{"force":true}`)))
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "private-test-value") || be.PutCalls != 0 {
		t.Fatal("失败模块未阻止上传或暴露了内部错误", rec.Code, be.PutCalls)
	}

	// 空模块也必须出现在完整清单中。应用层只读一次，内核封装读取本轮已固定的记录。
	e.Register(&memAdapter{mod: "b"})
	source.calls = 0
	result, err := e.CreateDeviceBackup(ctx, true)
	if err != nil || source.calls != 1 {
		t.Fatal("备份未成功或重复查询", source.calls, err)
	}
	key := result["key"].(string)
	be.ResetStats()
	skip, err := e.CreateDeviceBackup(ctx, false)
	if err != nil || skip["skipped"] != true || be.PutCalls != 0 {
		t.Fatal("未复用有效备份", err)
	}
	// 在旧目录保留逐字节相同的对象，单独移除新版原件。旧版恢复回退不能满足当前备份要求。
	raw, err := be.Get(ctx, datasetRoot+key)
	if err != nil {
		t.Fatal(err)
	}
	if err = be.Put(ctx, key, raw, "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	be.ResetStats()
	if err = be.Delete(ctx, datasetRoot+key); err != nil {
		t.Fatal(err)
	}
	next, err := e.CreateDeviceBackup(ctx, false)
	if err != nil || next["skipped"] != false || be.PutCalls != 1 {
		t.Fatal("原件缺失时未补齐整机备份", err)
	}

	// 此无参回调替换同名模块，不返回值或错误。名称集合不变时也必须使过期的交付失效。
	source.onExport = func() {
		e.Register(&memAdapter{mod: "b"})
	}
	be.ResetStats()
	if _, err = e.CreateDeviceBackup(ctx, true); !errors.Is(err, errArchiveChanged) || be.PutCalls != 0 {
		t.Fatal("同名模块替换后仍然发布", err)
	}

	// 无参回调只改变当前设备的凭据授权。已有成功记录不得成为跳过本轮策略复核的理由。
	source.onExport = func() {
		current, err := st.GetSyncSettings()
		if err != nil {
			t.Fatal(err)
		}
		current.SyncCredentials = false
		if _, err = st.SaveSyncSettings(current); err != nil {
			t.Fatal(err)
		}
	}
	be.ResetStats()
	if _, err = e.CreateDeviceBackup(ctx, true); !errors.Is(err, errArchiveChanged) || be.PutCalls != 0 {
		t.Fatal("撤销授权后仍然发布", err)
	}
}

// optionalArchiveProbe 只通过版本化选择协议声明本机许可，记录实际参与导出的次数。
type optionalArchiveProbe struct {
	*archiveProbe
	include bool
	fault   error
}

// IncludeInDeviceBackupV1 接收 ctx（请求上下文），返回测试预置的选择或错误。
// 用例在同一调用栈模拟变更，不启动并发写入，也不访问其他模块的存储。
func (p *optionalArchiveProbe) IncludeInDeviceBackupV1(ctx context.Context) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	return p.include, p.fault
}

// TestDeviceArchiveSelection 接收 t（测试上下文），无返回值。明确排除被当成空快照、
// 授权读取失败仍上传、选择变化未阻断或去重沿用旧许可时失败。所有对象仅写入临时内存后端。
func TestDeviceArchiveSelection(t *testing.T) {
	ctx := t.Context()
	st, dir := openSyncTestStore(t)
	cfg, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.Passphrase = "archive-selection-test"
	if _, err = st.SaveSyncSettings(cfg); err != nil {
		t.Fatal(err)
	}
	e := New(st, dir)
	defer e.Close()
	e.KDFMinIters = 1000
	be := wb.NewMemoryBackend()
	e.UseDatasetBackend(be)
	always := &archiveProbe{memAdapter: &memAdapter{mod: "required"}}
	choice := &optionalArchiveProbe{archiveProbe: &archiveProbe{memAdapter: &memAdapter{mod: "optional"}}}
	e.Register(always)
	e.Register(choice)

	// 两个适配器都为空，唯一差异是许可。只有必选模块应出现在清单中。
	batch, err := e.prepareDeviceArchive(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := batch.records["required"]; !ok || len(batch.records) != 1 || choice.calls != 0 {
		t.Fatal("排除模块被误读或空模块从清单丢失")
	}
	if _, err = e.CreateDeviceBackup(ctx, true); err != nil || choice.calls != 0 {
		t.Fatal("排除模块不应阻断其他模块备份", err)
	}
	choice.include = true
	be.ResetStats()
	result, err := e.CreateDeviceBackup(ctx, false)
	if err != nil || result["skipped"] != false || choice.calls != 1 || be.PutCalls != 1 {
		t.Fatal("授权变化后仍按旧清单去重", err)
	}

	// 按模块名排序时 optional 先导出。通过后一个模块的同步回调在交付前撤销许可，不能发布旧记录。
	be.ResetStats()
	// 无参回调仅修改模拟授权，无返回值或错误。
	always.onExport = func() { choice.include = false }
	if _, err = e.CreateDeviceBackup(ctx, true); !errors.Is(err, errArchiveChanged) || be.PutCalls != 0 {
		t.Fatal("导出后撤权未阻止上传", err)
	}
	// 无参回调在已经排除该模块后重新授权，无返回值或错误。继续交付会漏掉新勾选的内容。
	always.onExport = func() { choice.include = true }
	if _, err = e.CreateDeviceBackup(ctx, true); !errors.Is(err, errArchiveChanged) || be.PutCalls != 0 {
		t.Fatal("导出时新增授权未要求重新备份", err)
	}
	always.onExport = nil
	choice.fault = errors.New("private-policy-error")
	if _, err = e.CreateDeviceBackup(ctx, true); err == nil || strings.Contains(err.Error(), choice.fault.Error()) || be.PutCalls != 0 {
		t.Fatal("无法核对范围时仍上传或泄露内部错误")
	}
}
