// 项目侧只使用本模块数据和公开 JSON 消息验证部署摘要的范围，不装配业务消费方。
package projects

import (
	"encoding/json"
	"errors"
	"fmt"
	"testing"

	"github.com/tp-life/workbench/broker"
)

// TestDeploymentSummaryScope 接收 t（临时测试库），无返回值。权限放宽、泄露发布配置、返回未申请项目或超限放行时失败。
func TestDeploymentSummaryScope(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "展示项目", Slug: "visible", LocalDir: "/private/fixture", DefaultEnvVars: []EnvVar{{Key: "TOKEN", Value: "fixture"}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateProject(Project{Name: "未申请项目", Slug: "unrequested"}); err != nil {
		t.Fatal(err)
	}
	// call 接收 caller（身份）、id（可选单项）与 ids（批量标识），返回原始协议回执或序列化、鉴权及查询错误。
	call := func(caller, id string, ids []string) (any, error) {
		raw, err := json.Marshal(map[string]any{"op": "summaries", "id": id, "ids": ids})
		if err != nil {
			return nil, err
		}
		return st.readDeployment(t.Context(), broker.BuiltinCaller(caller), json.RawMessage(raw))
	}
	ids := []string{p.ID, p.ID}
	for len(ids) < 500 {
		ids = append(ids, fmt.Sprintf("removed-%d", len(ids)))
	}
	if _, err := call("other", "", ids); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("错误身份得到部署摘要", err)
	}
	for _, input := range [][]string{nil, {""}, append(ids, "overflow")} {
		if _, err := call("deploy", "", input); err == nil {
			t.Fatal("无效批次被接收", len(input))
		}
	}
	if _, err := call("deploy", p.ID, ids); err == nil {
		t.Fatal("批量请求不应接受单项标识")
	}
	out, err := call("deploy", "", ids)
	if err != nil {
		t.Fatal(err)
	}
	var reply struct{ Projects []map[string]json.RawMessage }
	raw, ok := out.([]byte)
	if !ok || json.Unmarshal(raw, &reply) != nil || len(reply.Projects) != 1 || len(reply.Projects[0]) != 4 {
		t.Fatal("展示投影数量或字段范围不符")
	}
	for key, want := range map[string]string{"id": p.ID, "name": p.Name, "slug": p.Slug, "service_type": p.ServiceType} {
		var got string
		if json.Unmarshal(reply.Projects[0][key], &got) != nil || got != want {
			t.Fatal("展示字段不符", key)
		}
	}
}
