// 工作流消费方通过本地消息夹具模拟服务所有者，只传递约定字段，不读取本机服务私有类型或数据。
package projects

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/script"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestWorkflowServiceReceipt 接收 t（测试上下文），无返回值。模拟既有实例、新建实例、取消和保留，确保检查点无停止权。
func TestWorkflowServiceReceipt(t *testing.T) {
	for _, tc := range []struct {
		existing, cleanup, abort bool
		want                     string
	}{
		{true, true, true, ""}, {false, true, false, "stop"}, {false, false, true, "stop"}, {false, false, false, "keep"},
	} {
		// 总线按模块标识允许内置服务，模拟非受限环境，无外部依赖。
		bus := broker.New(func(string) bool { return true }, func() bool { return false })
		m := &Module{Broker: bus}
		req := workflowServiceRequest{Project: "p", Target: strings.Repeat("a", 64), Version: strings.Repeat("b", 64), Port: 34001}
		if tc.existing {
			req.Instance = "running"
		}
		released := ""
		// 处理器接收调用上下文、内置身份与本地 JSON 请求，返回模拟状态。只允许对本次启动的实例收尾一次。
		err := bus.ProvideWithLocal("local", module.CapabilitySpec{ID: localWorkflowProcessV1, Effect: "write", Visibility: "compiled_only"}, nil,
			func(_ context.Context, caller broker.Caller, arg any) (any, error) {
				var in workflowServiceRequest
				raw, ok := arg.(json.RawMessage)
				if !ok || caller.ID != "projects" || json.Unmarshal(raw, &in) != nil || in.Project != req.Project || in.Target != req.Target {
					return nil, broker.ErrCapabilityDenied
				}
				reply := workflowServiceReply{Project: req.Project, Target: req.Target, Version: req.Version, Name: "服务", Instance: "running"}
				switch in.Action {
				case "acquire":
					reply.State = "existing"
					if !tc.existing {
						reply.State = "started"
						reply.Lease = "private-lease"
					}
				case "probe":
					reply.State = "ready"
				case "keep", "stop":
					if tc.existing || in.Instance != "running" || in.Lease != "private-lease" || released != "" {
						return nil, broker.ErrCapabilityDenied
					}
					released = in.Action
					reply.State = "stopped"
					if in.Action == "keep" {
						reply.State = "kept"
					}
				default:
					return nil, broker.ErrCapabilityDenied
				}
				return json.Marshal(reply)
			})
		if err != nil {
			t.Fatal(err)
		}
		step := script.Step{Key: "数据库", ReadySeconds: 5, Cleanup: tc.cleanup}
		plan := workflowPlan{workflowPreview: workflowPreview{Layers: [][]string{{step.Key}}, Definition: script.Workflow{Steps: []script.Step{step}}}}
		row := m.executeWorkflowService(t.Context(), step, req, workflowStepRecord{Key: step.Key}, make(chan workflowStepRecord, 1))
		if row.State != "success" {
			t.Fatal(row.Message)
		}
		record := workflowRecord{Steps: map[string]workflowStepRecord{step.Key: row}}
		body, err := json.Marshal(record)
		if err != nil || strings.Contains(string(body), "private-lease") || strings.Contains(string(body), req.Target) {
			t.Fatal("泄漏实例凭据")
		}
		if m.finishWorkflowServices(plan, &record, tc.abort) || released != tc.want || record.Steps[step.Key].Cleanup == "" {
			t.Fatal(tc, released)
		}
	}
}
