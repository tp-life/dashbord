// 主机档案与 SSH 参数边界回归，不进行网络访问。
package deploymodel

import (
	"encoding/json"
	"testing"
)

// TestHostConnection 接收 t（测试上下文），无返回值。跳板顺序、指纹写入、凭据隔离或提权策略异常时失败。
func TestHostConnection(t *testing.T) {
	var saved string
	h := &Host{ID: "node", AuthType: "password", Password: "secret", UseSSHPassForSudo: true, Status: "online", JumpChain: []*Host{{ID: "outer", KeyContent: "key"}, {ID: "inner"}}}
	// 接收 fp（首次连接指纹），记录回调的目标值，模拟写入成功。
	h.JumpChain[0].SaveHostKeyFP = func(fp string) error { saved = fp; return nil }
	target := h.Connection()
	if target.EffectiveSudoPassword() != "secret" || len(target.JumpChain) != 2 || target.JumpChain[0].ID != "outer" || target.JumpChain[1].ID != "inner" {
		t.Fatal("拨号参数不完整")
	}
	hop := target.JumpChain[0]
	if hop.SaveHostKeyFP == nil || hop.SaveHostKeyFP("fixture") != nil || saved != "fixture" {
		t.Fatal("首次连接指纹写入丢失")
	}
	hop.KeyContent = ""
	if h.JumpChain[0].KeyContent != "key" {
		t.Fatal("连接修改影响原始档案")
	}
	if raw, err := json.Marshal(target); err != nil || string(raw) != "{}" {
		t.Fatal("拨号参数不应被序列化")
	}
}

// TestInspectionKey 接收 t（*testing.T，测试上下文），无返回值。逐项修改同地址目标和两级跳板，检查摘要范围和敏感字段隔离。
// 所有档案只保存在内存中，生成摘要不得触发连接或指纹保存回调。
func TestInspectionKey(t *testing.T) {
	outer := &Host{ID: "outer", Host: "outer.invalid", Port: 22}
	inner := &Host{ID: "inner", Host: "inner.invalid", JumpHostID: outer.ID}
	target := &Host{ID: "target", Host: "node.invalid", JumpHostID: inner.ID, JumpChain: []*Host{outer, inner}}
	key := target.InspectionKey()
	if key == "" {
		t.Fatal("完整连接路径未生成摘要")
	}
	for _, node := range []*Host{target, inner, outer} {
		node.Password, node.KeyContent, node.Status = "new", "private", "offline"
		if target.InspectionKey() != key {
			t.Fatal("路径摘要依赖凭据或运行状态")
		}
		node.Port++
		if target.InspectionKey() == key {
			t.Fatal("未区分同地址换端口")
		}
		node.Port--
		node.HostKeyFP = "new"
		if target.InspectionKey() == key {
			t.Fatal("未区分主机指纹变更")
		}
		node.HostKeyFP = ""
	}
	target.JumpChain = []*Host{inner}
	if target.InspectionKey() != "" {
		t.Fatal("缺少最外层跳板仍可发起连接")
	}
}
