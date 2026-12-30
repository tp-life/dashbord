// 仓库轮询时间使用固定时钟，不依赖真实文件或本地时区。
package repository

import (
	"testing"
	"time"
)

// TestActivityDue 接收 t（*testing.T），无返回值。检查关闭、首次启动、冷仓库到期和时钟回拨的分界。
func TestActivityDue(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var a Activity
	if a.Due(now, 0) || !a.Due(now, time.Minute) {
		t.Fatal("首次检查没有遵守开关")
	}
	a.Checked = now.Add(-time.Minute)
	if a.Due(now, time.Minute) || !a.Due(now.Add(3*time.Minute), time.Minute) {
		t.Fatal("冷仓库间隔错误")
	}
	for _, active := range []Activity{{Dirty: true}, {Failed: true}, {Pinned: true}, {Edited: now}, {Committed: now}} {
		active.Checked = a.Checked
		if !active.Due(now, time.Minute) {
			t.Fatal(active)
		}
	}
	a.Checked = now.Add(time.Hour)
	if !a.Due(now, time.Minute) {
		t.Fatal("时间回拨后一直跳过检查")
	}
}
