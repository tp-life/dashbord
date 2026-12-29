// 素材按批次解析关联名称，提供者超时、缺席或返回多余条目时都应保留原引用。
package assets

import (
	"context"
	"encoding/json"
	"fmt"
	"sync/atomic"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestAssetUsageNameBatches 接收 t（*testing.T），覆盖跨批误投和后续批次失败，无返回值。
// 只模拟公开 JSON 消息。错误接受非本批名称或在缺少能力时丢失标识均使测试失败。
func TestAssetUsageNameBatches(t *testing.T) {
	ids := map[string]bool{}
	for i := 0; i < 257; i++ {
		ids[fmt.Sprintf("p%03d", i)] = true
	}
	if got := resolveUsageProjects(t.Context(), nil, ids); len(got) != 257 || got[256].Name != "p256" {
		t.Fatal("提供者缺席时遗漏关联")
	}
	var second atomic.Int32
	b := broker.New(func(string) bool { return true }, func() bool { return false })
	// 处理器接收上下文、调用方和 arg（原始 JSON），首批注入下一批条目，第二批返回超时。
	// 总线可在独立协程执行处理器，因此只返回错误，由主测试协程检查结果。
	err := b.ProvideWithLocal("projects", module.CapabilitySpec{ID: projectNamesV1}, nil, func(_ context.Context, _ broker.Caller, arg any) (any, error) {
		var request struct {
			IDs []string `json:"ids"`
		}
		raw, ok := arg.(json.RawMessage)
		if !ok || json.Unmarshal(raw, &request) != nil {
			return nil, fmt.Errorf("无效名称查询")
		}
		if len(request.IDs) == 1 && request.IDs[0] == "p256" {
			second.Add(1)
			return nil, context.DeadlineExceeded
		}
		if len(request.IDs) != 256 || request.IDs[0] != "p000" || request.IDs[255] != "p255" {
			return nil, context.DeadlineExceeded
		}
		return []byte(`{"names":{"p000":"A","p256":"B"}}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got := resolveUsageProjects(t.Context(), b, ids)
	if second.Load() != 1 || len(got) != 257 || got[0].ID != "p000" || got[0].Name != "A" || got[256].ID != "p256" || got[256].Name != "p256" {
		t.Fatal("跨批响应污染了关联，或第二批失败丢失原始标识")
	}
}
