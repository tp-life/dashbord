// 部署输入验证只使用内存报文，避免请求边界回归触发真实网络、发布和持久化操作。
package deploy

import (
	"strings"
	"testing"
)

// TestDeliveryInputScope 接收 t（*testing.T，测试上下文），无返回值。
// 确认报文存在重复键、额外操作或非法编码时应拒绝，不能错误合并区分大小写的实例标识。
func TestDeliveryInputScope(t *testing.T) {
	type sampleInput struct {
		ExpectedVersions map[string]string `json:"expected_versions"`
		DeploymentIDs    []string          `json:"deployment_ids"`
		Action           string            `json:"action"`
		Confirmation     string            `json:"confirmation"`
		Rollout          map[string]int    `json:"rollout"`
		Notes            string            `json:"notes"`
	}
	const at = `"2026-12-31T00:00:00Z"`
	const versions = `{"expected_versions":{"App":` + at + `,"app":` + at + `},"deployment_ids":["App","app"]}`
	var req sampleInput
	if !decodeDeliveryInput(strings.NewReader(versions+"\n"), &req, true) || len(req.ExpectedVersions) != 2 || len(req.DeploymentIDs) != 2 {
		t.Fatal("未保留用户选择的目标")
	}
	for _, raw := range []string{
		`null`, `[]`, `{}` + versions, versions + "!",
		`{"action":"deploy","ACTION":"rollback"}`,
		`{"confirmation":"old","confirm\u0061tion":"new"}`,
		`{"rollout":{"max_unavailable":1,"max_unavailable":2}}`,
		`{"expected_versions":{"app":` + at + `,"app":` + at + `}}`,
		`{"extra":[{"risk":"test","risk":"production"}]}`,
		`{"notes":"` + string([]byte{0xff}) + `"}`,
		`{}` + strings.Repeat(" ", 1<<20),
	} {
		if decodeDeliveryInput(strings.NewReader(raw), new(sampleInput), false) {
			t.Fatal("接受了有歧义或超长的交付输入")
		}
	}
	// 严格模式拒绝未知字段。
	const extra = `{"confirmation":"one","extra":true}`
	if !decodeDeliveryInput(strings.NewReader(extra), new(sampleInput), false) ||
		decodeDeliveryInput(strings.NewReader(extra), new(sampleInput), true) {
		t.Fatal("未区分宽松与严格模式的扩展字段约束")
	}
}
