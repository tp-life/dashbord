// 项目回收预检只读能力。部署实例及其运行状态仍归部署模块管理。
package deploy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const projectImpactV1 = "deploy.project_impact.v1"

// projectImpact 接收 ctx（请求上下文）、caller（内核身份）和 arg（含项目标识的 JSON 消息）。
// 返回实例及当前部署任务数量或鉴权、读取错误。只接受内置项目模块的本地调用，绝不返回部署配置或日志。
func (s *Server) projectImpact(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "projects" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var req struct {
		ID string `json:"project_id"`
	}
	if !ok || json.Unmarshal(raw, &req) != nil || strings.TrimSpace(req.ID) == "" {
		return nil, errors.New("项目标识无效")
	}
	if s.Store == nil || s.DeployTasks == nil {
		return nil, broker.ErrCapabilityUnavailable
	}
	total, running, unknown, err := s.Store.ProjectImpact(ctx, req.ID)
	if err != nil {
		return nil, err
	}
	// 任务列表为内存快照，与实例计数分别采样。预检结果不授予停止服务或清理实例的权限。
	jobs := 0
	for _, job := range s.DeployTasks.List(false) {
		if job.ProjectID == req.ID && job.Status == "running" {
			jobs++
		}
	}
	return json.Marshal(map[string]int{"version": 1, "instances": total, "running": running, "unknown": unknown, "jobs": jobs})
}
