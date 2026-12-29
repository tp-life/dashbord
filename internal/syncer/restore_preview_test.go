// 预览确认测试只检查宿主范围、时间和消费规则，无须真实凭据或远端访问。
package syncer

import (
	"testing"
	"time"
)

// TestRestoreReviewLifetime 接收 t（*testing.T），无返回值。令牌可重用、过期后仍可用或缓存超限时失败。
// 测试独占未启动的宿主，直接设定截止时间，避免等待真实的五分钟。
func TestRestoreReviewLifetime(t *testing.T) {
	e := new(Engine)
	id := e.issueReview("first")
	if got, ok := e.takeReview(id); !ok || got.digest != "first" {
		t.Fatal("首次确认未绑定预览")
	}
	if _, ok := e.takeReview(id); ok {
		t.Fatal("确认被重复使用")
	}
	id = e.issueReview("second")
	e.reviews[id] = reviewTicket{"second", time.Now().Add(-time.Second)}
	if _, ok := e.takeReview(id); ok {
		t.Fatal("过期后仍能确认")
	}
	for range 40 {
		e.issueReview("cancelled")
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
