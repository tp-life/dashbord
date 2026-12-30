// 运行观察的时效与乱序处理完全由传入时钟驱动，不等待真实巡检。
package delivery

import (
	"testing"
	"time"
)

// TestInspectionEvidence 接收 t（*testing.T，断言上下文），无返回值。
// 过期证据、回拨时钟、迟到反馈或重连后仍沿用旧的健康证明均报告失败。
func TestInspectionEvidence(t *testing.T) {
	base := time.Unix(120000, 0).UTC()
	first := Inspection{Started: base, Reachable: true, Status: "running", Pointer: "matched", Health: "passed", HealthAt: base}
	newer, ok := MergeInspection(first, Inspection{Started: base.Add(time.Minute), Reachable: true, Status: "running", Pointer: "matched"})
	if !ok || newer.Health != "passed" || !newer.HealthAt.Equal(base) {
		t.Fatal("被动检查不应重置主动探活时间")
	}
	if _, ok := MergeInspection(newer, first); ok {
		t.Fatal("迟到结果覆盖最新采样")
	}
	if view := newer.Signal(base.Add(InspectionLifetime)); view.Status != "running" || view.Health != "" {
		t.Fatal("探活独立过期失败")
	}
	if view := newer.Signal(base); view.Status != "" || view.Reachable {
		t.Fatal("未来时间不能被视为有效")
	}
	if view := newer.Signal(newer.Started.Add(InspectionLifetime)); view.CheckedAt == nil || view.Status != "" || view.Pointer != "" || view.Reachable {
		t.Fatal("到期后只能保留观察时间")
	}
	// 同一毫秒内的离线证据优先。更早的离线检查不能抹去后续实例检查取得的运行状态。
	tie := newer.Started.Add(time.Microsecond)
	earlier := newer.Started.Add(-time.Millisecond)
	view := newer.Signal(tie)
	if view.CurrentStatus(tie, &tie) != "unknown" || view.CurrentStatus(tie, &earlier) != "running" ||
		view.CurrentStatus(newer.Started.Add(InspectionLifetime), nil) != "unknown" {
		t.Fatal("概览计数使用了失效或顺序不明的实例状态")
	}
	offline, _ := MergeInspection(newer, Inspection{Started: base.Add(2 * time.Minute)})
	online, _ := MergeInspection(offline, Inspection{Started: base.Add(3 * time.Minute), Reachable: true, Status: "running", Pointer: "matched"})
	if offline.Status != "unknown" || online.Health != "" {
		t.Fatal("断线重连不能沿用上次探活")
	}
}
