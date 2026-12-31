// 项目侧只消费本机服务公开协议。设备登记、进程、探测与停止权由所有者管理，本模块不缓存凭据或直接控制服务。
package projects

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"

	"dashbord/modules/projects/domain/script"
	"github.com/tp-life/workbench/broker"
)

const localWorkflowProcessV1 = "local.workflow_process.v1"

// workflowServiceRequest 是消费者自己的消息结构。停止凭证仅随内存中的本次回执传递，绝不写入运行历史、同步或预览。
type workflowServiceRequest struct {
	Action   string `json:"action"`
	Project  string `json:"project"`
	Target   string `json:"target"`
	Port     int    `json:"port"`
	Version  string `json:"version"`
	Instance string `json:"instance"`
	Lease    string `json:"lease,omitempty"`
}

// workflowServiceReply 仅允许与请求目标完全相符的回执推进步骤，缺少实例信息时不能假设启动成功。
type workflowServiceReply struct {
	Project  string `json:"project"`
	Target   string `json:"target"`
	Name     string `json:"name"`
	Version  string `json:"version"`
	Instance string `json:"instance"`
	Lease    string `json:"lease"`
	State    string `json:"state"`
}

// workflowServiceView 只向窗口说明实际登记名称和复用决定。调用方无法指定实例或伪造停止权。
type workflowServiceView struct {
	Name     string `json:"name"`
	Existing bool   `json:"existing"`
}

var errWorkflowService = errors.New("无法核对本机服务，请确认权限，并在运行配置中将相同命令和目录交给本机服务登记一次")

// 只有请求尚未交给消息总线时才能确定没有启动。已派发的调用即使返回拒绝，也可能丢失真实执行结果。
var errWorkflowNotSent = errors.New("项目命令权限已撤回，未派发本机服务操作")

// callWorkflowService 接收 ctx（期限）、action（协议操作）和 req（目标及可选回执），返回严格匹配的响应或脱敏错误。
// 消息总线缺席、模块停用、权限不足和晚到的错误回执均阻止继续派发。写操作从不因超时重试。
func (m *Module) callWorkflowService(ctx context.Context, action string, req workflowServiceRequest) (workflowServiceReply, error) {
	var reply workflowServiceReply
	if m.Broker == nil || ctx.Err() != nil {
		return reply, errWorkflowService
	}
	if !m.scriptAccessAllowed() {
		return reply, errWorkflowNotSent
	}
	req.Action = action
	raw, err := json.Marshal(req)
	if err != nil {
		return reply, errWorkflowService
	}
	result, err := m.Broker.CallLocal(ctx, broker.BuiltinCaller(m.ID()), localWorkflowProcessV1, json.RawMessage(raw))
	if errors.Is(err, broker.ErrCapabilityDenied) {
		return reply, errors.New("无权操作本机服务")
	}
	if errors.Is(err, broker.ErrCapabilityUnavailable) {
		return reply, errors.New("本机服务能力不可用")
	}
	data, ok := result.([]byte)
	// 重复字段会让普通解码器覆盖较早的实例或停止权。整份回执必须无歧义，不能在冲突消息中选择一个凭证。
	if err != nil || !ok || !decodeProjectMessage(data, &reply) || !reply.matches(req) {
		return workflowServiceReply{}, errWorkflowService
	}
	// 只读结果超时后不能再授权预览或派发后继。写入可能已经发生，必须把有效回执交还调度器，
	// 尤其是取消与启动同时完成时，丢弃唯一的停止凭证会让收尾失去依据。
	if (action == "inspect" || action == "probe") && (ctx.Err() != nil || !m.scriptAccessAllowed()) {
		return workflowServiceReply{}, errWorkflowService
	}
	return reply, nil
}

// matches 接收 req（workflowServiceRequest，本次实际请求），返回回执是否能证明对应操作，无错误。
// 身份与凭证使用原值精确比较，空白或控制字符不能充当实例或停止权，校验失败不输出任何原始字段。
func (reply workflowServiceReply) matches(req workflowServiceRequest) bool {
	if reply.Project != req.Project || reply.Target != req.Target || strings.TrimSpace(reply.Name) == "" ||
		len(reply.Version) != 64 || req.Version != "" && req.Version != reply.Version ||
		req.Instance != "" && reply.Instance != req.Instance {
		return false
	}
	// 版本由服务所有者生成，项目端只校验约定长度和原值，不假设其内部编码。
	for _, value := range []string{reply.Version, reply.Instance, reply.Lease} {
		if strings.TrimSpace(value) != value || strings.IndexFunc(value, unicode.IsControl) >= 0 {
			return false
		}
	}
	switch req.Action {
	case "inspect":
		return reply.Lease == "" && (reply.State == "running" && reply.Instance != "" || reply.State == "stopped" && reply.Instance == "")
	case "acquire":
		if req.Instance == "" {
			return reply.State == "started" && reply.Instance != "" && reply.Lease != ""
		}
		return reply.State == "existing" && reply.Lease == ""
	case "probe":
		return req.Instance != "" && reply.Lease == "" && (reply.State == "ready" || reply.State == "waiting")
	case "keep", "stop":
		return req.Instance != "" && req.Lease != "" && reply.Lease == "" &&
			(reply.State == "exited" || req.Action == "keep" && reply.State == "kept" || req.Action == "stop" && reply.State == "stopped")
	}
	return false
}

// inspectWorkflowService 接收 ctx（期限）、choice（组内引用）、view（设备预览）和 command（已核对配置），返回冻结目标、展示摘要或错误。
// 只发送规范目录与编辑器交接命令的组合摘要，所有者仅匹配已有登记，不能用请求体创建任意命令。
func (m *Module) inspectWorkflowService(ctx context.Context, choice workflowChoice, view profilePreview, command Script) (workflowServiceRequest, workflowServiceView, error) {
	raw, _ := json.Marshal([]string{view.Dir, command.Command})
	req := workflowServiceRequest{Project: choice.Project, Target: fmt.Sprintf("%x", sha256.Sum256(raw)), Port: choice.Port}
	reply, err := m.callWorkflowService(ctx, "inspect", req)
	if err != nil {
		return req, workflowServiceView{}, err
	}
	req.Version, req.Instance = reply.Version, reply.Instance
	return req, workflowServiceView{Name: reply.Name, Existing: reply.State == "running"}, nil
}

// executeWorkflowService 接收 ctx（作业取消）、step（策略）、req（冻结身份）、row（步骤副本）和 updates（单写者通道），返回终态。
// 收到启动回执即告知调度器，取消或超时后仍可收尾。只轮询只读就绪条件，不对未确认的启动做第二次尝试。
func (m *Module) executeWorkflowService(ctx context.Context, step script.Step, req workflowServiceRequest, row workflowStepRecord, updates chan<- workflowStepRecord) workflowStepRecord {
	wait, cancel := context.WithTimeout(ctx, time.Duration(step.ReadySeconds)*time.Second)
	defer cancel()
	reply, err := m.callWorkflowService(wait, "acquire", req)
	if errors.Is(err, errWorkflowNotSent) {
		row.State, row.Message = "error", err.Error()
		row.Cleanup = ""
		return row
	}
	if err != nil {
		row.State = "unknown"
		row.Message = "服务启动回执无法核实，请到本机服务确认"
		// 新启动可能已生效但回执丢失，不能凭名称补发停止。复用目标原本就在运行，用户不曾批准停止它。
		if req.Instance == "" {
			row.Cleanup = "未取得停止凭证，请在本机服务核对是否已启动"
		}
		return row
	}
	req.Instance, req.Lease = reply.Instance, reply.Lease
	row.service = &req
	row.Attempts = 1
	row.State = "running"
	row.Message = "正在核对服务监听端口"
	row.Cleanup = "本次服务尚未交回，中断后请核对本机实例"
	if req.Lease == "" {
		row.Cleanup = "复用原服务，未取得停止权"
	}
	updates <- row
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		status, err := m.callWorkflowService(wait, "probe", req)
		if wait.Err() != nil {
			row.State = "error"
			row.Message = "等待服务就绪超时"
			if ctx.Err() != nil {
				row.State = "cancelled"
				row.Message = "已取消等待服务就绪"
			}
			return row
		}
		if err != nil {
			row.State = "error"
			row.Message = "服务实例、配置或访问权限已变化"
			return row
		}
		if status.State == "ready" {
			row.State = "success"
			row.Message = "本次启动的服务已就绪"
			if req.Lease == "" {
				row.Message = "已有服务已就绪，保留原实例"
			}
			return row
		}
		select {
		case <-ticker.C:
		case <-wait.Done():
		}
	}
}

// workflowPrerequisites 接收 flow（已验证无环的流程）、key（目标步骤）、rows（调度器私有状态），返回传递前驱的服务回执副本。
// 只在调度协程调用，工作协程不共享可变结果表。多条依赖路径到达同一服务时只核对一次。
func workflowPrerequisites(flow script.Workflow, key string, rows map[string]workflowStepRecord) []workflowServiceRequest {
	var requests []workflowServiceRequest
	queue := []string{key}
	seen := map[string]bool{}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		if ref := rows[current].service; ref != nil {
			requests = append(requests, *ref)
		}
		for _, step := range flow.Steps {
			if step.Key == current {
				queue = append(queue, step.Needs...)
				break
			}
		}
	}
	return requests
}

// finishWorkflowServices 接收 plan（批准范围）、record（调度器独占记录）与 abort（作业取消），返回是否有无法核实的收尾。
// 按依赖逆序释放临时服务。默认保留成功项，取消、服务自身未就绪或用户选择结束后停止时，仅释放持有回执的实例。
// 使用独立时限，避免取消信号阻止清理。超时和版本变化必须逐项报告，不重发停止指令或推测替代实例。
func (m *Module) finishWorkflowServices(plan workflowPlan, record *workflowRecord, abort bool) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	failed := false
	for i := len(plan.Layers) - 1; i >= 0; i-- {
		for _, key := range plan.Layers[i] {
			row := record.Steps[key]
			ref := row.service
			if ref == nil {
				// 启动回执丢失且可能新建了实例。保留人工处理提示，不能借历史记录重新取得停止权。
				if row.State == "unknown" && row.Cleanup != "" {
					failed = true
				}
				continue
			}
			if ref.Lease == "" {
				row.Cleanup = "复用原服务，未取得停止权"
			} else {
				action := "keep"
				for _, step := range plan.Definition.Steps {
					if step.Key == key && step.StopOwnedService(row.State == "success", abort) {
						action = "stop"
						break
					}
				}
				reply, err := m.callWorkflowService(ctx, action, *ref)
				switch {
				case err != nil:
					failed = true
					row.Cleanup = "服务收尾未核实，请在本机服务检查当前实例"
				case reply.State == "kept":
					row.Cleanup = "已交回本机服务，继续运行"
				case reply.State == "exited":
					row.Cleanup = "本次实例已退出"
					if action == "keep" {
						failed = true
						row.Cleanup = "计划保留的实例已意外退出，请核对本机服务"
					}
				default:
					row.Cleanup = "已停止本次启动的实例"
				}
			}
			row.service = nil
			record.Steps[key] = row
		}
	}
	return failed
}
