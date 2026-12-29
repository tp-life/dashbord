// 本文件验证默认音色在偏好同步、快照与整机恢复之间保持一致，设备状态始终留在本机。
package adapters_test

import (
	"context"
	"testing"
	"time"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/syncer"
)

// TestLocalVoiceSync 使用测试句柄 t 模拟两台设备离线编辑及第三台设备恢复，无返回值，任一同步或隔离断言失败即中止。
func TestLocalVoiceSync(t *testing.T) {
	ctx := context.Background()
	be := syncer.NewMemoryBackend()
	mods := map[string]bool{store.SyncModPreferences: true}
	a := newPrefsTestDevice(t, be, "语音甲", mods)
	b := newPrefsTestDevice(t, be, "语音乙", mods)
	// 参数 devices 为需要依次同步的设备。无返回值，任一同步失败即中止。
	run := func(devices ...*testDevice) {
		t.Helper()
		for _, d := range devices {
			if _, err := d.eng.RunSync(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
	}
	// d 为设备，want 为期望的单一音色标识，无返回值，读取失败或不同步即中止。
	requireVoice := func(d *testDevice, want string) {
		t.Helper()
		if v, err := d.st.GetLocalVoice(); err != nil || v != want {
			t.Fatalf("期望 %q，得到 %q，错误 %v", want, v, err)
		}
	}
	// 本机配置只作隔离哨兵，禁止其出现在偏好导出和另一台设备的存储中。
	if err := a.st.SaveLocalModelSettings(map[string]string{"release": "version-a"}, "wei"); err != nil {
		t.Fatal(err)
	}
	run(a, b)
	requireVoice(b, "wei")
	if b.st.HasAppSetting("local_models") {
		t.Fatal("接收音色时意外启用了设备配置")
	}
	snap, err := newPrefsAdapter(b.st).ExportAll(ctx, syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.st.SaveLocalModelSettings(map[string]string{}, "hao"); err != nil {
		t.Fatal(err)
	}
	run(a)
	time.Sleep(25 * time.Millisecond)
	if err := b.st.SaveLocalModelSettings(map[string]string{}, "mei"); err != nil {
		t.Fatal(err)
	}
	run(b, a, b)
	requireVoice(a, "mei")
	requireVoice(b, "mei")
	be.ResetStats()
	run(a, b)
	if be.UploadedBytes != 0 {
		t.Fatalf("二次同步回流 %d 字节", be.UploadedBytes)
	}
	backup, err := a.eng.CreateDeviceBackup(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	c := newPrefsTestDevice(t, be, "语音丙", mods)
	if _, err = c.eng.RestoreDeviceBackup(ctx, backup["key"].(string), []string{store.SyncModPreferences}); err != nil {
		t.Fatal(err)
	}
	requireVoice(c, "mei")
	if _, err = newPrefsAdapter(c.st).RestoreSnapshot(ctx, snap, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	requireVoice(c, "wei")
	if c.st.HasAppSetting("local_models") {
		t.Fatal("备份或快照不应恢复设备状态")
	}
}
