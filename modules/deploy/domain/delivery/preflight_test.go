// 预检分级只依据已有可用证据。历史巡检无法证明当前故障，不能将其作为硬阻断。
package delivery

import (
	"math"
	"testing"
)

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

// TestPreflightUnknownEvidence 接收 t（*testing.T，分级测试上下文），无返回值。
// 分别注入未知环境与无效读数，避免两项共用一个警告掩盖漏判。正常低占用只需提供提示。
func TestPreflightUnknownEvidence(t *testing.T) {
	for _, tc := range []struct {
		risk     string
		usage    float64
		warnings int
	}{
		{"development", 89, 0}, {"test", 90, 1}, {"future", 10, 1},
		{"test", math.NaN(), 1}, {"test", math.Inf(1), 1}, {"production", 0, 2},
	} {
		e := Evidence{Risk: tc.risk, DiskPercent: tc.usage, Fresh: true, Online: true, HasVersion: true, HealthConfigured: true}
		items, err := e.Findings()
		if err != nil {
			t.Fatal(err)
		}
		got := 0
		for _, item := range items {
			if item.Level == "warning" {
				got++
			}
		}
		if got != tc.warnings {
			t.Fatalf("风险 %s、占用 %v 的预检结论不符 %v", tc.risk, tc.usage, items)
		}
	}
}
