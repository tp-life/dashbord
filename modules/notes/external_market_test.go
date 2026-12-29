// 笔记仅用本地协议样本验证历史区块的发布降级，不加载行情模块。
package notes

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestExternalMarketPublishing 输入测试上下文 t，无返回值。核对禁用回退、身份校验、授权拒绝和静态展示。
func TestExternalMarketPublishing(t *testing.T) {
	b := broker.New(nil, nil)
	src := brokerMarket{b}
	const tag = `<div data-market="us:AAPL" data-period="1d"></div>`
	ref := "us:AAPL"
	// 输入上下文、调用者与原始消息，返回模拟报价。仅测试行情协议，不执行联网查询。
	handler := func(context.Context, broker.Caller, json.RawMessage) (any, error) {
		return map[string]string{"ref": ref, "price": "42.50", "period": "snapshot", "time": "测试来源 · 已过期"}, nil
	}
	if err := b.Provide("market-v2", module.CapabilitySpec{ID: capExternalMarketV1}, handler); err != nil {
		t.Fatal(err)
	}
	html := fillMarket(tag, src)
	if !strings.Contains(html, "42.50") || !strings.Contains(html, "已过期") || strings.Contains(html, "0.00%") || strings.Contains(html, "分时") {
		t.Fatal(html)
	}
	ref = "us:MSFT"
	if strings.Contains(fillMarket(tag, src), "42.50") {
		t.Fatal("错误标的被渲染")
	}
	ref = "us:AAPL"
	// 输入上下文、调用者与消息，模拟外部提供者明确拒绝访问。不得改用其他来源绕过拒绝。
	deny := func(context.Context, broker.Caller, json.RawMessage) (any, error) {
		return nil, broker.ErrCapabilityDenied
	}
	if err := b.Provide("market-v2", module.CapabilitySpec{ID: capExternalMarketV1}, deny); err != nil {
		t.Fatal(err)
	}
	if _, err := src.Snapshot(context.Background(), ref, "1d"); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal(err)
	}
}
