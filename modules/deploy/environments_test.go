// 部署环境接口的请求边界用纯 JSON 验证，不发起主机操作或修改用户数据库。
package deploy

import (
	"strings"
	"testing"
)

// TestEnvironmentAssignmentInput 接收 t（*testing.T），无返回值。显式解除须保留悬空标识，
// 旧页面缺少原环境证据、目标不完整、请求正文有歧义或同项目约束失效时，若仍可写入则失败。
func TestEnvironmentAssignmentInput(t *testing.T) {
	const prefix = `{"project_id":"p","host_id":"h","updated_at":"2026-12-31T00:00:00Z","previous":"pending","previous_name":"","previous_risk":"",`
	const clear = prefix + `"clear":true,"environment":{"id":""}}`
	const assign = prefix + `"clear":false,"environment":{"project_id":"p","id":"target","name":"主站","risk":"production"}}`
	for _, body := range []string{clear, assign} {
		in, target, err := readEnvironmentAssignment(strings.NewReader(body))
		if err != nil || *in.Previous != "pending" || *in.Clear != (body == clear) || (target.ID == "") != *in.Clear {
			t.Fatalf("完整分配或解除信息未被保留 %v", err)
		}
	}
	for _, body := range []string{
		strings.Replace(clear, `"id":""`, "", 1),
		strings.Replace(clear, `"id":""`, `"id":null`, 1),
		strings.Replace(clear, `"previous_name":"",`, "", 1),
		strings.Replace(clear, `"previous_risk":""`, `"previous_risk":null`, 1),
		strings.Replace(clear, `"clear":true`, `"clear":false`, 1),
		strings.Replace(assign, `"clear":false,`, "", 1),
		strings.Replace(assign, `"project_id":"p"`, `"project_id":"q"`, 1),
		strings.Replace(assign, "production", "other", 1),
		strings.Replace(clear, `"clear":true`, `"clear":false,"CLEAR":true`, 1),
		strings.Replace(assign, `"risk":"production"`, `"risk":"test","risk":"production"`, 1),
		strings.Replace(assign, `"name":"主站"`, `"name":"主站","unknown":true`, 1),
		assign + clear,
	} {
		if _, _, err := readEnvironmentAssignment(strings.NewReader(body)); err == nil {
			t.Fatalf("接受了不完整或矛盾的请求 %s", body)
		}
	}
}
