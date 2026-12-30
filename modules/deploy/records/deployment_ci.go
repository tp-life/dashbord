// 部署端独立声明 CI 能力的消息。只交换项目、运行编号、提交和摘要，不接收账号、外部链接、命令或日志。
package records

import (
	"context"
	"encoding/json"
	"time"

	"dashbord/modules/deploy/domain/delivery"
	"github.com/tp-life/workbench/broker"
)

// ReadCheckRun 接收 ctx（预检上下文）、project（项目标识）、id（平台运行号）、commit 和 digest（本机归档来源及摘要）。
// 返回所属项目核实的运行或统一错误。缺少能力、被撤权或协议漂移均阻止本次确认，不缓存也不降级为无检查的请求。
func (r ProjectReader) ReadCheckRun(ctx context.Context, project string, id int64, commit, digest string) (delivery.CheckRun, error) {
	var empty delivery.CheckRun
	if r.bus == nil || ctx.Err() != nil {
		return empty, delivery.ErrRunEvidence
	}
	raw, err := json.Marshal(map[string]any{"project": project, "run": id, "commit": commit, "sha256": digest})
	if err != nil {
		return empty, delivery.ErrRunEvidence
	}
	reply, err := r.bus.CallLocal(ctx, broker.BuiltinCaller("deploy"), "projects.deployment_ci.v1", json.RawMessage(raw))
	data, ok := reply.([]byte)
	if !ok || err != nil || ctx.Err() != nil {
		return empty, delivery.ErrRunEvidence
	}
	// 平台编号在进程间消息中为整数，页面投影另转字符串，避免前端舍入后显示成不同运行。
	var wire struct {
		Project    string    `json:"project"`
		Digest     string    `json:"sha256"`
		Passed     bool      `json:"passed"`
		Provider   string    `json:"provider"`
		Run        int64     `json:"run"`
		Workflow   int64     `json:"workflow"`
		Attempt    int       `json:"attempt"`
		Branch     string    `json:"branch"`
		Commit     string    `json:"commit"`
		Updated    time.Time `json:"updated"`
		BranchHead bool      `json:"branch_head"`
		Matched    *bool     `json:"matched"`
		Revision   string    `json:"revision"`
	}
	if json.Unmarshal(data, &wire) != nil || wire.Matched == nil || !wire.Passed || wire.Project != project || wire.Digest != digest {
		return empty, delivery.ErrRunEvidence
	}
	return delivery.CheckRun{Provider: wire.Provider, Run: wire.Run, Workflow: wire.Workflow, Attempt: wire.Attempt, Branch: wire.Branch,
		Commit: wire.Commit, Updated: wire.Updated, Matched: *wire.Matched, BranchHead: wire.BranchHead, Revision: wire.Revision}, nil
}
