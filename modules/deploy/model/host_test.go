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
