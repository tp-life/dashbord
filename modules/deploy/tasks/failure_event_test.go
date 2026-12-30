// 交付告警只消费明确的失败终态，不把可能流向外部的事件作为错误日志通道。
package tasks

import (
	"fmt"
	"strings"
	"testing"

	"github.com/tp-life/workbench/events"
)

// TestDeliveryFailureEvent 接收 t（*testing.T），无返回值。告警遗漏、重复或泄露错误正文时失败。
// 总线监听器在当前发布协程内同步收集，测试不连接任何真实通知渠道。
func TestDeliveryFailureEvent(t *testing.T) {
	for _, status := range []string{"error", "unverified", "cancelled", "success"} {
		bus := events.New()
		var failures int
		// 接收 ev（总线事件），无返回值。记录明确失败的次数，并检查两个异常终态的脱敏结果。
		bus.Tap(func(ev events.Event) {
			if ev.Type == "deploy.failed" {
				failures++
			}
			if strings.Contains(fmt.Sprint(ev), "secret-output") {
				t.Fatal("告警包含原始日志")
			}
		})
		task := &deployTask{bus: bus, id: "task", status: "running"}
		task.finish(status, "任务结束", "secret-output")
		if status == "error" && failures != 1 || status != "error" && failures != 0 {
			t.Fatal(status, failures)
		}
	}
}
