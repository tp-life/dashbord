// 预览确认测试只检查宿主范围、时间和消费规则，无须真实凭据或远端访问。
package syncer

import (
	"context"
	"errors"
	"testing"
	"time"

	"dashbord/internal/store"
)

// TestRestoreReviewLifetime 接收 t（*testing.T），无返回值。令牌可重用、过期后仍可用或缓存超限时失败。
// 测试独占未启动的宿主，直接设定截止时间，避免等待真实的五分钟。
func TestRestoreReviewLifetime(t *testing.T) {
	e := new(Engine)
	g := &restoreGuard{key: "backup", origin: store.RestoreOrigin{1}}
	id := e.issueReview("first", g)
	if got, ok := e.takeReview(id); !ok || got.digest != "first" || got.origin != g.origin || got.key != g.key {
		t.Fatal("首次确认未绑定预览")
	}
	if _, ok := e.takeReview(id); ok {
		t.Fatal("确认被重复使用")
	}
	id = e.issueReview("second", g)
	e.reviews[id] = reviewTicket{digest: "second", until: time.Now().Add(-time.Second)}
	if _, ok := e.takeReview(id); ok {
		t.Fatal("过期后仍能确认")
	}
	for range 40 {
		e.issueReview("cancelled", g)
	}
	if len(e.reviews) != 32 {
		t.Fatal("取消后确认缓存没有保持上限")
	}
}

// TestRestoreSourceSelection 接收 t（*testing.T）验证两种来源格式，无返回值。范围、时间或路径不符却能读取时失败。
func TestRestoreSourceSelection(t *testing.T) {
	const backup = "backups/device/20261229T000000Z_full.enc"
	const snapshot = "sync/a/snapshots/20261229T000000Z_device.enc"
	for _, in := range []restoreInput{{Module: "a", Key: snapshot}, {Modules: []string{"a", "b"}, Key: backup}} {
		if _, err := in.selection(in.Module == ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, in := range []restoreInput{
		{Module: "b", Key: snapshot}, {Module: "a", Key: backup},
		{Module: "a", Modules: []string{"a"}, Key: snapshot},
		{Modules: []string{"a", "a"}, Key: backup},
		{Modules: []string{"a"}, Key: "backups/../20261229T000000Z_full.enc"},
		{Module: "a", Key: "sync/a/snapshots/20261232T000000Z_device.enc"},
		{Module: "a", Key: "sync/a/snapshots/../20261229T000000Z_device.enc"},
	} {
		if _, err := in.selection(in.Module == ""); err == nil {
			t.Fatal("不应接受恢复请求", in)
		}
	}
}

// TestRestoreOrigin 接收 t（*testing.T）管理独立宿主，不返回值。确认跨桶复用、离线副本被锁或授权变更未生效时失败。
// 每一步显式提交配置后再继续前一请求，稳定覆盖预览到写入的切换窗口，无需后台定时器或真实对象服务。
func TestRestoreOrigin(t *testing.T) {
	st, dir := openSyncTestStore(t)
	e := New(st, dir)
	e.Register(&memAdapter{mod: "a"})
	ctx := t.Context()
	ids := []string{"a"}
	remote, err := e.newGuardContext(ctx, "backups/source", ids, false)
	if err != nil {
		t.Fatal(err)
	}
	local, err := e.newGuardContext(ctx, "local/source", ids, true)
	if err != nil {
		t.Fatal(err)
	}
	g := remote.Value(restoreIntent{}).(*restoreGuard)
	offline := local.Value(restoreIntent{}).(*restoreGuard)
	ticket := reviewTicket{origin: g.origin, key: g.key}
	confirmed := context.WithValue(ctx, reviewKey{}, ticket)
	if _, err := e.newGuardContext(confirmed, "backups/other", ids, false); !errors.Is(err, errReviewChanged) {
		t.Fatal("旧确认可以读取另一个对象")
	}
	cfg, err := st.GetSyncSettings()
	if err != nil {
		t.Fatal(err)
	}
	cfg.DeviceName += "-renamed"
	cfg.IntervalMinutes++
	if !g.matchesSettings(cfg) || !offline.matchesSettings(cfg) {
		t.Fatal("展示名称和同步频率不应改变来源")
	}
	// 本机副本不依赖访问密钥、桶或代次，远端来源即使只修改其中一项也必须重新确认。
	// 以空配置作为基准，每个样本只改变一个字段，避免其他变化掩盖漏检。
	empty := store.SyncSettings{}
	for name, changed := range map[string]store.SyncSettings{
		"服务商": {Provider: "custom"}, "端点": {Endpoint: "example.invalid"},
		"区域": {Region: "other"}, "存储桶": {Bucket: "other"}, "寻址": {PathStyle: true},
		"访问标识": {AccessKey: "other"}, "密钥": {SecretKey: "other"},
		"口令": {Passphrase: "other"}, "代次": {KeyEpoch: 1}, "目录": {Prefix: "other"},
	} {
		if store.RestoreOriginFor(changed, false) == store.RestoreOriginFor(empty, false) ||
			store.RestoreOriginFor(changed, true) != store.RestoreOriginFor(empty, true) {
			t.Fatal("远端配置变化影响了错误的来源", name)
		}
	}
	next := cfg
	next.Prefix += "-other"
	if _, err := st.SaveSyncSettings(next); err != nil {
		t.Fatal(err)
	}
	if _, err := e.newGuardContext(confirmed, g.key, ids, false); !errors.Is(err, errReviewChanged) {
		t.Fatal("切换目录后仍接受旧确认")
	}
	if _, err := (&datasetBackend{engine: e}).open(remote); !errors.Is(err, errReviewChanged) {
		t.Fatal("进行中的恢复仍可打开新目录")
	}
	if !errors.Is(e.checkRestoreOrigin(g), errReviewChanged) || e.checkRestoreOrigin(offline) != nil {
		t.Fatal("交付前未区分远端与本机来源")
	}
	cfg.SyncCredentials = !cfg.SyncCredentials
	if offline.matchesSettings(cfg) || g.matchesSettings(cfg) {
		t.Fatal("切换凭据开关后仍接受旧授权")
	}
	cfg.SyncCredentials = !cfg.SyncCredentials
	cfg.DeviceID += "-other"
	if offline.matchesSettings(cfg) || g.matchesSettings(cfg) {
		t.Fatal("切换设备后仍接受旧授权")
	}
}
