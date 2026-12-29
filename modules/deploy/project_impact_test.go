// 项目影响预检的能力边界测试只使用部署自身的端口，不引入消费方实现。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"dashbord/modules/deploy/records"
	"github.com/tp-life/workbench/broker"
)

// impactRecords 只提供只读统计，误用其他部署接口会立即使测试失败。
type impactRecords struct{ records.Records }

// ProjectImpact 接收 ctx（请求上下文）及 id（项目标识），返回固定总数、运行数、未知数和取消或目标错误。
func (impactRecords) ProjectImpact(ctx context.Context, id string) (int, int, int, error) {
	if id != "p" {
		return 0, 0, 0, errors.New("目标错误")
	}
	return 4, 2, 1, ctx.Err()
}

// TestProjectImpactCapability 以 t（*testing.T）校验调用方身份和最小响应。无返回值，越权或泄露额外字段时失败。
func TestProjectImpactCapability(t *testing.T) {
	s := NewServer(impactRecords{}, nil)
	raw := json.RawMessage(`{"project_id":"p","caller":"projects"}`)
	if _, err := s.projectImpact(t.Context(), broker.BuiltinCaller("other"), raw); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("接受了伪造身份", err)
	}
	result, err := s.projectImpact(t.Context(), broker.BuiltinCaller("projects"), raw)
	body, ok := result.([]byte)
	var fields map[string]int
	if err != nil || !ok || json.Unmarshal(body, &fields) != nil || len(fields) != 5 || fields["version"] != 1 || fields["instances"] != 4 || fields["running"] != 2 || fields["unknown"] != 1 || fields["jobs"] != 0 {
		t.Fatal("影响摘要不符", err, fields)
	}
}
