// 工作流消费方通过本地消息夹具模拟服务所有者，只传递约定字段，不读取本机服务私有类型或数据。
package projects

import (
	"context"
	"encoding/json"
	"slices"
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

// TestWorkflowServiceLostReply 接收 t（*testing.T），无返回值。所有者先记录实际启动再模拟丢包、非法凭证、取消或撤权。
// 对照完整调用顺序，重复启动、无权停止、遗漏收尾和把过期探测当作就绪都会使测试失败。
func TestWorkflowServiceLostReply(t *testing.T) {
	for _, tc := range []struct {
		fault, state, calls string
		manual              bool
	}{
		{"丢失", "unknown", "acquire", true},
		{"空白凭证", "unknown", "acquire", true},
		{"重复状态", "unknown", "acquire", true},
		{"派发前撤权", "error", "", false},
		{"启动后命令撤权", "error", "acquire", true},
		{"撤权", "error", "acquire,probe,stop", true},
		{"取消后收到启动回执", "cancelled", "acquire,stop", false},
	} {
		ctx, cancel := context.WithCancel(t.Context())
		// 两个无参业务判断分别允许内置模块和禁止特权执行。撤权由处理器逐次决定，无外部服务。
		bus := broker.New(func(string) bool { return true }, func() bool { return false })
		m := &Module{Broker: bus}
		// 模拟宿主权限查询，接收能力名（string），返回是否可用，无错误。只关闭项目命令，避免混淆两端拒绝。
		allowed := tc.fault != "派发前撤权"
		m.hostAllows = func(capability string) bool { return capability != "projects.scripts" || allowed }
		req := workflowServiceRequest{Project: "p", Target: strings.Repeat("a", 64), Version: strings.Repeat("b", 64), Port: 34001}
		var calls []string
		// 消息处理器接收上下文、内置调用者及本地 JSON，返回回执字节或拒绝错误。调用与断言在同一协程串行执行。
		err := bus.ProvideWithLocal("local", module.CapabilitySpec{ID: localWorkflowProcessV1, Effect: "write", Visibility: "compiled_only"}, nil,
			func(_ context.Context, _ broker.Caller, arg any) (any, error) {
				var in workflowServiceRequest
				if err := json.Unmarshal(arg.(json.RawMessage), &in); err != nil {
					return nil, err
				}
				calls = append(calls, in.Action)
				reply := workflowServiceReply{Project: req.Project, Target: req.Target, Version: req.Version, Name: "测试", Instance: "one"}
				switch in.Action {
				case "acquire":
					reply.State, reply.Lease = "started", "private-lease"
					switch tc.fault {
					case "丢失":
						return nil, context.DeadlineExceeded
					case "空白凭证":
						reply.Lease = "  "
					case "重复状态":
						data, err := json.Marshal(reply)
						if err != nil {
							return nil, err
						}
						return append([]byte(`{"State":"existing",`), data[1:]...), nil
					case "启动后命令撤权":
						allowed = false
					case "取消后收到启动回执":
						cancel()
					}
				case "stop":
					if tc.fault == "撤权" || in.Instance != "one" || in.Lease != "private-lease" {
						return nil, broker.ErrCapabilityDenied
					}
					reply.State = "stopped"
				case "probe":
					if tc.fault == "撤权" {
						return nil, broker.ErrCapabilityDenied
					}
					// 独立模拟前驱探测期间取消，请求端不能采纳返回时已过期的就绪信号。
					cancel()
					reply.State = "ready"
				default:
					return nil, broker.ErrCapabilityDenied
				}
				return json.Marshal(reply)
			})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		step := script.Step{Key: "网关", ReadySeconds: 5}
		plan := workflowPlan{workflowPreview: workflowPreview{Layers: [][]string{{step.Key}}, Definition: script.Workflow{Steps: []script.Step{step}}}}
		row := m.executeWorkflowService(ctx, step, req, workflowStepRecord{Key: step.Key}, make(chan workflowStepRecord, 1))
		record := workflowRecord{Steps: map[string]workflowStepRecord{step.Key: row}}
		manual := m.finishWorkflowServices(plan, &record, ctx.Err() != nil)
		cancel()
		if row.State != tc.state || manual != tc.manual || strings.Join(calls, ",") != tc.calls || record.Steps[step.Key].service != nil {
			t.Fatal(tc.fault, row.State, manual, calls)
		}
		if tc.fault == "取消后收到启动回执" {
			ctx, cancel = context.WithCancel(t.Context())
			req.Instance = "one"
			_, err := m.callWorkflowService(ctx, "probe", req)
			cancel()
			if err == nil {
				t.Fatal("迟到的前驱就绪回执不能放行后继")
			}
		}
	}
}

// TestWorkflowCleanupOrder 接收 t（测试上下文），无返回值。模拟启动回执丢失、外部复用和两个自有实例。
// 无凭证时必须提示核对，不能让一条未知结果中断其他资源的逆序收尾。重复收尾不能再次发送停止。
func TestWorkflowCleanupOrder(t *testing.T) {
	// 夹具只接受内置调用，不访问外部网络或服务数据。
	bus := broker.New(func(string) bool { return true }, func() bool { return false })
	m := &Module{Broker: bus}
	var stopped []string
	// 处理器接收请求上下文、调用方和 JSON 消息，返回匹配的停止结果。只接受与本轮实例对应的凭证。
	err := bus.ProvideWithLocal("local", module.CapabilitySpec{ID: localWorkflowProcessV1, Effect: "write", Visibility: "compiled_only"}, nil,
		func(_ context.Context, caller broker.Caller, arg any) (any, error) {
			var in workflowServiceRequest
			raw, ok := arg.(json.RawMessage)
			if !ok || caller.ID != "projects" || json.Unmarshal(raw, &in) != nil || in.Action != "stop" || in.Lease != "owned-"+in.Instance {
				return nil, broker.ErrCapabilityDenied
			}
			stopped = append(stopped, in.Instance)
			return json.Marshal(workflowServiceReply{Project: in.Project, Target: in.Target, Version: in.Version, Name: "测试", State: "stopped", Instance: in.Instance})
		})
	if err != nil {
		t.Fatal(err)
	}
	plan := workflowPlan{workflowPreview: workflowPreview{Layers: [][]string{{"基础"}, {"复用", "后继"}, {"缺失"}}}}
	record := workflowRecord{Steps: map[string]workflowStepRecord{}}
	for _, key := range []string{"基础", "后继", "复用", "缺失"} {
		step := script.Step{Key: key, ReadySeconds: 5}
		plan.Definition.Steps = append(plan.Definition.Steps, step)
		req := workflowServiceRequest{Project: "p", Version: strings.Repeat("b", 64), Target: strings.Repeat("a", 64), Instance: key, Lease: "owned-" + key}
		if key == "复用" {
			req.Lease = ""
		}
		if key == "缺失" {
			// 模拟服务所有者未返回启动回执，不构造任何可恢复的实例标识。
			req.Instance, req.Lease = "", ""
			record.Steps[key] = m.executeWorkflowService(t.Context(), step, req, workflowStepRecord{Key: key}, make(chan workflowStepRecord, 1))
		} else {
			record.Steps[key] = workflowStepRecord{Key: key, State: "success", service: &req}
		}
	}
	for range 2 {
		if !m.finishWorkflowServices(plan, &record, true) || record.Steps["缺失"].Cleanup == "" || !slices.Equal(stopped, []string{"后继", "基础"}) {
			t.Fatal("未知实例应待核对，仅停止本次持有的两个实例各一次", stopped)
		}
	}
}
