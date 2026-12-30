// 用消费方自备的协议样本验证混合快照恢复，不加载提供方代码或业务存储。
package devtools

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/syncer"
)

// TestLegacySettingsRestore 接收 t（*testing.T），无返回值。能力缺席时必须跳过，装配后须按原信封交付一次。
// 在测试独占的空库中执行完整恢复，错误、身份不符或字段丢失时失败。
func TestLegacySettingsRestore(t *testing.T) {
	wb, _ := openTestDevtoolsStore(t)
	m := New(wb)
	m.Broker = broker.New(nil, nil)
	ad := m.SyncAdapter()
	records := []syncer.ChangeRecord{{EntityType: "github_settings", Payload: json.RawMessage(`{"extra":123}`)}}
	if res, err := ad.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil || res.Skipped != 1 || res.Restored != 0 {
		t.Fatal("能力缺席时应跳过旧记录", res, err)
	}
	const id = "github.restore_legacy_settings.v1"
	spec := module.CapabilitySpec{ID: id, Title: "测试恢复", Effect: "write", Visibility: "compiled_only"}
	calls := 0
	// 接收请求上下文、调用身份和原始 JSON，核对版本化消息后返回空回执。协议不符直接中止测试。
	err := m.Broker.Provide("github", spec, func(_ context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
		if caller.ID != "devtools" || string(raw) != `{"payload":{"extra":123}}` {
			t.Fatal("旧设置未按协议交付")
		}
		calls++
		return struct{}{}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if res, err := ad.RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil || calls != 1 || res.Restored != 1 || res.Skipped != 0 {
		t.Fatal("旧设置未准确恢复一次", res, err)
	}
}
