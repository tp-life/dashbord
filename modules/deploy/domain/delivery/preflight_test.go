// 预检分级只依据已有可用证据。历史巡检无法证明当前故障，不能将其作为硬阻断。
package delivery

import "testing"

// TestPreflightFreshness 接收 t（*testing.T），无返回值。已满磁盘在新鲜证据与过期证据下必须得到不同结论。
func TestPreflightFreshness(t *testing.T) {
	e := Evidence{Risk: "test", Fresh: true, Online: true, HealthConfigured: true, HasVersion: true, DiskPercent: 100}
	if _, err := e.Findings(); err == nil {
		t.Fatal("没有阻断磁盘已满的目标")
	}
	e.Fresh = false
	items, err := e.Findings()
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range items {
		if item.Level == "warning" {
			return
		}
	}
	t.Fatal("巡检过期未提示重新核实")
}
