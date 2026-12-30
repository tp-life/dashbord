// 资产验收使用两台独立内核存储，不加载行情、策略或任何其他业务包。
package portfolio

import (
	"archive/zip"
	"bytes"
	"context"
	"dashbord/modules/portfolio/application"
	"dashbord/modules/portfolio/domain"
	"dashbord/modules/portfolio/infrastructure"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fixture 输入测试上下文，返回使用本机临时密钥和首版迁移的独立账本，初始化失败终止测试。
func fixture(t *testing.T) *Module {
	t.Helper()
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := store.Open(filepath.Join(dir, "ledger.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	m := New(wb)
	if _, err = wb.DB().Exec(m.Migrations()[0].UpSQL); err != nil {
		t.Fatal(err)
	}
	return m
}

// post 输入测试、模块及可选命令，返回真实路由投影。校验无缓存响应和业务状态。
func post(t *testing.T, m *Module, c *application.Command) response {
	t.Helper()
	r := chi.NewRouter()
	m.Mount(r)
	w := httptest.NewRecorder()
	data, _ := json.Marshal(request{Command: c})
	r.ServeHTTP(w, httptest.NewRequest("POST", "/portfolio", bytes.NewReader(data)))
	// 客户端只需判断是否存在投影，不能将展示过的舍入金额再解析为账本事实。
	var v struct {
		Revision                int64
		Sync, Backup, Duplicate bool
		Branches                []domain.Batch
		Ledger                  *domain.Ledger
		Projection              json.RawMessage
	}
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &v) != nil {
		t.Fatal(w.Code, w.Body.String())
	}
	out := response{View: application.View{Revision: v.Revision, Duplicate: v.Duplicate, Branches: v.Branches, Ledger: v.Ledger}, Sync: v.Sync, Backup: v.Backup}
	if string(v.Projection) != "null" {
		out.Projection = &domain.Projection{}
	}
	return out
}

// TestPortfolioSync 输入测试上下文，覆盖独立备份、回环、密文、双端分支与损坏快照，任一异常失败。
func TestPortfolioSync(t *testing.T) {
	a, b := fixture(t), fixture(t)
	ctx := t.Context()
	opts := syncer.ExportOpts{}
	const secret = "PRIVATE-TEST-3811"
	first := post(t, a, &application.Command{Batch: domain.Batch{Account: &domain.Account{ID: "a", Name: secret, Kind: "stock"}}})
	if first.Sync || first.Backup || first.Revision != 1 {
		t.Fatal(first)
	}
	st := a.repo
	var cipher string
	if err := st.WB.DB().QueryRow("SELECT sealed FROM portfolio_batches").Scan(&cipher); err != nil || strings.Contains(cipher, secret) {
		t.Fatal("本机未加密", err)
	}
	if _, err := st.ExportAll(ctx, opts); err == nil {
		t.Fatal("未授权同步可导出")
	}
	// 同步仍关闭。整机备份必须独立询问本机许可，不允许把未授权解释为空账本。
	if include, err := st.IncludeInDeviceBackupV1(ctx); err != nil || include {
		t.Fatal("未获本机授权却参加整机备份", err)
	}
	if err := st.SetBackup(true); err != nil {
		t.Fatal(err)
	}
	if include, err := st.IncludeInDeviceBackupV1(ctx); err != nil || !include {
		t.Fatal("独立备份许可未生效", err)
	}
	prep, err := st.PrepareDeviceArchive(ctx, opts, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	backup, err := st.ExportAll(prep, opts)
	if err != nil || len(backup) != 1 {
		t.Fatal(err)
	}
	if _, err = b.repo.RestoreSnapshot(ctx, backup, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if on, _ := b.repo.Backup(); on {
		t.Fatal("备份许可跨设备")
	}
	if err = st.SetBackup(false); err != nil {
		t.Fatal(err)
	}
	for _, m := range []*Module{a, b} {
		cfg, err := m.repo.WB.GetSyncSettings()
		if err != nil {
			t.Fatal(err)
		}
		cfg.Enabled = true
		cfg.Modules = map[string]bool{"portfolio": true}
		if _, err = m.repo.WB.SaveSyncSettings(cfg); err != nil {
			t.Fatal(err)
		}
	}
	prep, err = st.PrepareDeviceArchive(ctx, opts, "full_backup")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.ExportAll(prep, opts); err == nil {
		t.Fatal("同步开关泄漏至备份")
	}
	for i, m := range []*Module{a, b} {
		post(t, m, &application.Command{Revision: 1, Batch: domain.Batch{Entries: []domain.Entry{{Account: "a", Kind: "deposit", Currency: "USD", Amount: []string{"15", "20"}[i], At: time.Now()}}}})
	}
	for _, pair := range [][2]*Module{{a, b}, {b, a}, {a, b}} {
		src, dst := pair[0].repo, pair[1].repo
		rs, err := src.ExportAll(ctx, opts)
		if err != nil {
			t.Fatal(err)
		}
		before, _ := dst.WB.ListSyncOutbox("portfolio")
		for _, r := range rs {
			if _, err = dst.ApplyRemote(ctx, r, &store.SyncState{LocalDirty: true}, syncer.ApplyOpts{}); err != nil {
				t.Fatal(err)
			}
		}
		after, _ := dst.WB.ListSyncOutbox("portfolio")
		if len(after) != len(before) {
			t.Fatal("远端回放产生新登记")
		}
	}
	va, vb := post(t, a, nil), post(t, b, nil)
	if va.Projection != nil || len(va.Branches) != 2 || len(vb.Branches) != 2 {
		t.Fatal("离线冲突被覆盖")
	}
	resolved := post(t, b, &application.Command{Revision: vb.Revision, Resolve: true, Branch: va.Branches[0].ID, Batch: domain.Batch{Reason: "核对交割单"}})
	if len(resolved.Ledger.Entries) != 1 {
		t.Fatal("冲突双重入账")
	}
	rs, err := b.repo.ExportAll(ctx, opts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = st.RestoreSnapshot(ctx, rs, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	rs[0].Hash = "broken"
	if _, err = st.RestoreSnapshot(ctx, rs, syncer.ApplyOpts{}); err == nil {
		t.Fatal("错误快照应回滚")
	}
	if post(t, a, nil).Ledger.Entries[0].Amount != resolved.Ledger.Entries[0].Amount {
		t.Fatal("恢复后版本不一致")
	}
}

// TestImportAndConcurrency 输入测试上下文，验证原行顺序、同秒成交、重复文件、部分冲销及条件更新，不触发网络。
func TestImportAndConcurrency(t *testing.T) {
	m := fixture(t)
	s := application.Service{Repo: m.repo}
	post(t, m, &application.Command{Batch: domain.Batch{Account: &domain.Account{ID: "a", Name: "A", Kind: "stock"}}})
	row := "2025-01-02 12:00:01,买入,us:TEST,10,100\n"
	x, err := infrastructure.ParseImport(infrastructure.ImportRequest{Data: []byte("成交时间,方向,标的,价格,数量\n" + row + row), Zone: "Asia/Shanghai", Source: "mock", Account: "a", Currency: "USD"})
	if err != nil || len(x.Issues) > 0 {
		t.Fatal(err, x)
	}
	v := post(t, m, &application.Command{Revision: 1, Batch: x.Batch})
	if len(v.Ledger.Entries) != 2 || !post(t, m, &application.Command{Revision: 2, Batch: x.Batch}).Duplicate {
		t.Fatal("重复文件或相似成交误判")
	}
	v = post(t, m, &application.Command{Revision: 2, Batch: domain.Batch{Reverse: []string{v.Ledger.Entries[0].ID}, Reason: "部分撤销"}})
	if len(v.Ledger.Entries) != 1 {
		t.Fatal(v)
	}
	var wg sync.WaitGroup
	results := make(chan error, 2)
	for range 2 {
		// 两个写方持有相同基线，必须且只能成功一个。
		wg.Go(func() {
			_, err := s.Run(t.Context(), &application.Command{Revision: 3, Batch: domain.Batch{Method: "fifo"}}, "test")
			results <- err
		})
	}
	wg.Wait()
	if (<-results == nil) == (<-results == nil) {
		t.Fatal("版本检查失败")
	}
	var data bytes.Buffer
	z := zip.NewWriter(&data)
	f, _ := z.Create("xl/worksheets/sheet1.xml")
	f.Write([]byte(`<worksheet><sheetData><row><c r="A1" t="inlineStr"><is><t>成交数量</t></is></c></row><row><c r="A2"><v>123</v></c></row></sheetData></worksheet>`))
	z.Close()
	table, err := infrastructure.ReadTable(data.Bytes())
	if err != nil || table.Rows[0][0] != "123" {
		t.Fatal(table, err)
	}
}

// TestQuoteConsent 输入测试上下文，使用纯协议替身验证日常记账不发送数据，显式取价只发送代码，撤权后不能复用响应。断言失败立即终止。
func TestQuoteConsent(t *testing.T) {
	m := fixture(t)
	enabled := true
	// 输入能力提供者标识，仅允许样例提供者。检测开关每次调用均生效，不复用历史权限。
	m.broker = broker.New(func(id string) bool { return enabled }, nil)
	calls := 0
	// 输入调用上下文、授权身份及原始消息，返回可核对的报价。拒绝字段扩张，测试替身不能接触账户明细。
	handler := func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
		calls++
		if caller.ID != "portfolio" || string(raw) != `{"refs":["us:TEST"]}` {
			t.Errorf("意外外发 %s", raw)
		}
		return map[string]any{"quotes": map[string]any{"us:TEST": map[string]any{"ref": "us:TEST", "actual": "us:TEST", "source": "fixture", "basis": "raw", "price": "1.25", "at": time.Now()}}, "problems": map[string]string{"us:TEST": ""}}, nil
	}
	if err := m.broker.Provide("market-v2", module.CapabilitySpec{ID: "market-v2.quotes.v1", Visibility: "public", Effect: "read"}, handler); err != nil {
		t.Fatal(err)
	}
	post(t, m, &application.Command{Batch: domain.Batch{Account: &domain.Account{Name: "PRIVATE-TEST-ACCOUNT", Kind: "stock"}}})
	if calls != 0 {
		t.Fatal("记账导致自动取价")
	}
	// 输入单个标识，返回本模块路由响应，测试内不建立真实网络连接。
	quote := func(id string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(request{Refs: []string{id}})
		w := httptest.NewRecorder()
		m.serve(w, httptest.NewRequest("POST", "/portfolio", bytes.NewReader(raw)))
		return w
	}
	if w := quote("PRIVATE-TEST-ACCOUNT"); w.Code != 400 || calls != 0 {
		t.Fatal("外发了私有文本")
	}
	if w := quote("us:TEST"); w.Code != 200 || !strings.Contains(w.Body.String(), "1.25") || calls != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
	enabled = false
	if w := quote("us:TEST"); w.Code == 200 || calls != 1 {
		t.Fatal("已撤销的来源仍返回报价")
	}
}
