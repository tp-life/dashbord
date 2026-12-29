// 晨报协议测试仅注册本地消息替身，避免加载行情模块或访问真实用户数据。
package briefing

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestMarketCounts 输入测试上下文，无返回值。检查未授权、总数越界、合法数据及停用后的降级行为，失败由测试断言报告。
func TestMarketCounts(t *testing.T) {
	enabled := true
	// 输入能力提供方编号，返回当前开关。模拟运行期间停用，无错误。
	b := broker.New(func(string) bool { return enabled }, nil)
	m := &Module{broker: b}
	ctx := context.Background()
	const date = "2026-12-29"
	if m.marketCounts(ctx, date) != "" {
		t.Fatal("缺少提供方时应降级")
	}
	data := map[string]any{"total": 3, "valid": 2, "up": 1, "down": 1, "text": "PRIVATE_TEST"}
	// 输入上下文、调用身份和请求原文，返回四项计数与额外恶意字段。错误由断言报告。
	reply := func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
		if caller.ID != m.ID() || string(raw) != `{"date":"2026-12-29"}` {
			t.Fatalf("调用身份或负载错误 %s", raw)
		}
		return data, nil
	}
	if err := b.Provide("market-v2", module.CapabilitySpec{ID: "market-v2.briefing.v1", Visibility: "public", Effect: "read"}, reply); err != nil {
		t.Fatal(err)
	}
	if v := m.marketCounts(ctx, date); !strings.Contains(v, "上涨 1 项") || strings.Contains(v, "PRIVATE_TEST") {
		t.Fatal(v)
	}
	data["down"] = 2
	if m.marketCounts(ctx, date) != "" {
		t.Fatal("涨跌之和超过样本数")
	}
	data["down"] = 1
	enabled = false
	if m.marketCounts(ctx, date) != "" {
		t.Fatal("停用后仍可播报")
	}
}
