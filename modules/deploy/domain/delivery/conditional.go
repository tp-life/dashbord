// 条件发布只为一个已核实的目标和一份已核实的包建立一次性准入窗口。提交时间、设备和账号变化不能制造第二次执行机会。
package delivery

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"strconv"
	"time"
)

// ConditionalPlan 保留本机授权时的完整绑定。执行设备是当前进程的随机标识，仅界面展示机器名。
type ConditionalPlan struct {
	Device, Host, Instance, Artifact, Digest string
	Environment                              Environment
	Run                                      CheckRun
	From                                     time.Time
}

// StartWindow 是允许开始一次远端写入的期限。工作已开始后继续按原流程收尾，不能因窗口过期丢失回执。
const StartWindow = 5 * time.Minute

// ExecutionKey 无参数，返回跨设备可复算的任务号或证据不足错误。标识只用于防重，不能代替执行权限。
// 本机归档编号、启动时间、账号、确认令牌和授权设备可能不同；同一实例对同一成功运行和包最多接收一次。
// 使用确定顺序的 JSON 数组处理字段边界，摘要截取后采用自定义 UUID 版本以兼容原任务号协议。
func (p ConditionalPlan) ExecutionKey() (string, error) {
	r := p.Run
	if p.Device == "" || p.Host == "" || p.Instance == "" || p.Artifact == "" || p.Environment.RequiresConfirmation() ||
		p.From.IsZero() || !r.Matched || !r.BranchHead || r.Provider != "github" || r.Attempt != 1 ||
		r.Validate(r.Run, r.Commit) != nil {
		return "", ErrAutomationUnavailable
	}
	id := strconv.FormatInt(r.Run, 10)
	if _, err := RunNumber(id, r.Commit, p.Digest); err != nil {
		return "", ErrAutomationUnavailable
	}
	raw, err := json.Marshal([]string{"deploy.conditional.v1", p.Environment.ProjectID, p.Environment.ID, p.Host, p.Instance,
		r.Provider, r.Branch, strconv.FormatInt(r.Workflow, 10), id, r.Commit, p.Digest})
	if err != nil {
		return "", ErrAutomationUnavailable
	}
	sum := sha256.Sum256(raw)
	sum[6] = (sum[6] & 0x0f) | 0x80
	sum[8] = (sum[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", sum[:4], sum[4:6], sum[6:8], sum[8:10], sum[10:16]), nil
}

// Grant 无参数，返回仅供执行前最终比对的本机许可。调用者必须先核实用户确已一次性批准原计划，无外部副作用。
func (p ConditionalPlan) Grant() AutomaticGrant {
	return AutomaticGrant{Device: p.Device, Project: p.Environment.ProjectID, Environment: p.Environment.ID, Instance: p.Instance,
		Branch: p.Run.Branch, Check: strconv.FormatInt(p.Run.Workflow, 10), From: p.From, Until: p.From.Add(StartWindow), Plan: p}
}

// CheckScheduled 接收 now（执行设备当前时刻），返回是否仍可新签发或领取许可的错误。拒绝补跑过去窗口与长期常驻意图。
func (p ConditionalPlan) CheckScheduled(now time.Time) error {
	if !now.Before(p.From) || p.From.After(now.Add(24*time.Hour)) {
		return ErrAutomationUnavailable
	}
	_, err := p.ExecutionKey()
	return err
}
