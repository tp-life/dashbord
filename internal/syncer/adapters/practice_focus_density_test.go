// 专注页面只有信息密度属于可携带的学习设置，设备的像素宽度在浏览器中独立验证。
package adapters_test

import (
	"github.com/tp-life/workbench/syncer"
	"testing"
)

// TestPracticeFocusDensity 接收测试上下文 t，在两个隔离库轮流写入三档密度，无返回值。
// 每次写入由学习设置仓储完成事务，串行运行同步，避免本用例把尚未拉取的改动判为离线冲突。未收敛时失败。
func TestPracticeFocusDensity(t *testing.T) {
	backend := syncer.NewMemoryBackend()
	source, target := newPracticeDevice(t, "density-a", backend), newPracticeDevice(t, "density-b", backend)
	for _, density := range []string{"compact", "pro", ""} {
		settings, err := source.st.PracticeStore().GetPracticeSettings()
		if err != nil {
			t.Fatal(err)
		}
		settings.Density = density
		if err := source.st.PracticeStore().SavePracticeSettings(settings); err != nil {
			t.Fatal(err)
		}
		for _, device := range []*testDevice{source, target} {
			if _, err := device.eng.RunSync(t.Context(), nil); err != nil {
				t.Fatal(err)
			}
			got, err := device.st.PracticeStore().GetPracticeSettings()
			if err != nil || got.Density != density {
				t.Fatalf("密度期望 %q，实际 %q，错误 %v", density, got.Density, err)
			}
		}
		source, target = target, source
	}
}
