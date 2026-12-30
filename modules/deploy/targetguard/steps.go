// 远端逐步回执归目标机所有。一个实例、请求号和固定步骤唯一对应一次登记，不能据此续跑、续租或取得新的执行权。
package targetguard

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dashbord/modules/hostkit/sshkit"
)

// Step 只允许服务端交付流程定义的阶段。标识不含版本、主机、配置、命令和客户端可选路径。
type Step string

const (
	Prepare        Step = "prepare"
	Configure      Step = "configure"
	Hook           Step = "hook"
	Switch         Step = "switch"
	Activate       Step = "activate"
	Proxy          Step = "proxy"
	Verify         Step = "verify"
	Record         Step = "record"
	RestoreConfig  Step = "restore-config"
	RestoreVersion Step = "restore-version"
)

// 阶段可以跳过，但不能逆序或重复。补偿采用独立标识，不能把失败的切换或激活标成已完成。
var stepOrder = []Step{Prepare, Configure, Hook, Switch, Activate, Proxy, Verify, Record, RestoreConfig, RestoreVersion}

// ErrStepUnknown 表示无法证明当前持有者完成了本次登记。禁止据此再次发送命令。
var ErrStepUnknown = errors.New("无法核实目标机步骤回执，请按原任务号核对，勿重复提交")

// StepReceipt 只陈述可读取到的证据。未完成可能表示尚未执行、正在执行、失败或完成应答丢失。
type StepReceipt struct {
	Step      Step `json:"step"`
	Completed bool `json:"completed"`
}

// Receipt 的状态保持旧版四种取值。旧请求没有步骤信息时只显示原终态，不推导成功阶段。
type Receipt struct {
	Status string        `json:"status"`
	Steps  []StepReceipt `json:"steps"`
}

// canAdvance 接收前后两个 Step，返回是否允许正常推进，无错误。手动回滚直接准备共享路径，纯配置无需切换版本。
// 每条成功路径都经过激活和检查。代理重载包含检查，两者共用一次原子恢复决策。
func canAdvance(previous, next Step) bool {
	switch previous {
	case "":
		return next == Prepare || next == Configure
	case Prepare:
		return next == Configure
	case Configure:
		return next == Hook || next == Switch || next == Activate
	case Hook:
		return next == Switch
	case Switch:
		return next == Activate
	case Activate:
		return next == Proxy || next == Verify
	case Proxy, Verify:
		return next == Record
	}
	return false
}

// canRestore 接收 previous 和 next（Step，原操作与补偿阶段），返回是否允许转入该补偿，无错误。
// 写入和查询使用相同的补偿规则，单独出现的版本恢复不能用来证明配置已经还原。
func canRestore(previous, next Step) bool {
	switch next {
	case RestoreConfig:
		return previous == Configure || previous == Hook || previous == Activate || previous == Proxy || previous == Verify
	case RestoreVersion:
		return previous == RestoreConfig
	}
	return false
}

// Enter 接收 ctx（任务上下文）与 next（固定阶段），返回登记错误。由持有占用的交付协程串行调用。
// 前一步已成功返回才允许普通推进，登记完成与下一步占用共用一次连接往返。脚本在首次业务写入前原子建目录，
// 即使断线后调用方无法判断登记是否落盘，第二次也不能借相同键重做。虚拟本机没有目标机回执通道。
func (c *Claim) Enter(ctx context.Context, next Step) error {
	if c.client == nil {
		return nil
	}
	if c.receipt == "" || c.interrupted || c.restored || !canAdvance(c.step, next) {
		return ErrStepUnknown
	}
	return c.transition(ctx, next, true)
}

// BeginRestore 接收 ctx（补偿上下文）和 next（配置或版本恢复），返回独立登记错误。
// 首次恢复不能为上一步背书。只有配置已确认恢复后才能开始版本恢复，且恢复后不得返回发布主流程。
func (c *Claim) BeginRestore(ctx context.Context, next Step) error {
	if c.client == nil {
		return nil
	}
	if c.receipt == "" || c.interrupted || c.restored || !canRestore(c.step, next) {
		return ErrStepUnknown
	}
	return c.transition(ctx, next, next == RestoreVersion)
}

// CompleteRestore 接收 ctx（补偿上下文），返回最终补偿回执写入错误。只确认本次补偿步骤，不改变原发布终态。
func (c *Claim) CompleteRestore(ctx context.Context) error {
	if c.client == nil {
		return nil
	}
	if c.interrupted || (c.step != RestoreConfig && c.step != RestoreVersion) {
		return ErrStepUnknown
	}
	return c.transition(ctx, "", true)
}

// transition 接收 ctx（当前任务）、next（已校验的步骤或收尾空值）和 complete（是否确认前一步），返回写入错误。
// 不在超时后重连。每次都复核当前随机占用，不能凭原任务号接管其它设备的执行。调用者不得并发使用同一连接。
func (c *Claim) transition(ctx context.Context, next Step, complete bool) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	script := c.ownerScript() + "cd " + c.receipt + "\n"
	if complete && c.step != "" {
		script += "test ! -L step-" + string(c.step) + "\nmkdir step-" + string(c.step) + "/done\n"
	}
	if next != "" {
		script += "mkdir step-" + string(next) + "\n"
	}
	limit, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	out, err := c.client.RunSudoStream(limit, script+"echo "+c.owner+"\n", nil)
	if err != nil || strings.TrimSpace(out) != c.owner {
		c.interrupted = true
		return ErrStepUnknown
	}
	c.step = next
	if next == "" {
		c.restored = true
	}
	return ctx.Err()
}

// ReadReceipt 接收 ctx（查询上下文）、client（已授权目标）、id（实例标识）、request（原任务号），返回固定状态和步骤或错误。
// 只检查固定目录，先读终态再读各步，避免把并发结束的任务显示成成功但缺少最后一步。不会遍历或输出目标文件名。
func ReadReceipt(ctx context.Context, client sshkit.Target, id, request string) (Receipt, error) {
	if id == "" || client.IsLocal() || !ValidRequest(request) {
		return Receipt{}, errors.New("请核对远端实例及任务号")
	}
	names := make([]string, 0, len(stepOrder))
	for _, step := range stepOrder {
		names = append(names, string(step))
	}
	// 旧版只有终态，允许没有步骤。新版保留独立格式标志，避免步骤丢失时把空的成功记录误认为旧协议。
	script := openRegistry(location(client, id)) + fmt.Sprintf(`test ! -L request-%s
cd request-%s
test ! -L steps-v1
if test -e steps-v1; then test -d steps-v1; fi
state=accepted
for s in success failed unverified; do
  test ! -L "$s"
  if test -e "$s"; then
    test -d "$s"
    test "$state" = accepted
    state=$s
  fi
done
echo "$state"
seen=no
for step in %s; do
  dir=step-$step
  test ! -L "$dir"
  if test -e "$dir"; then
    test -d "$dir"
    seen=yes
    test ! -L "$dir/done"
    if test -e "$dir/done"; then
      test -d "$dir/done"
      echo "$step done"
    else
      echo "$step pending"
    fi
  fi
done
if test "$state" = success && test -d steps-v1; then test "$seen" = yes; fi
echo end
`, request, request, strings.Join(names, " "))
	out, err := client.RunSudoStream(ctx, script, nil)
	if err != nil || ctx.Err() != nil {
		return Receipt{}, ErrStepUnknown
	}
	return parseReceipt(out)
}

// parseReceipt 接收 out（一次目标查询的完整输出），返回白名单内的有序步骤或统一错误。
// 尾标缺失、异常状态、重复或倒序都不能当作可用证据。原始输出永不进入错误消息。
func parseReceipt(out string) (Receipt, error) {
	rows := strings.Split(strings.TrimSpace(out), "\n")
	if len(rows) < 2 || len(rows) > len(stepOrder)+2 || rows[len(rows)-1] != "end" {
		return Receipt{}, ErrStepUnknown
	}
	result := Receipt{Status: rows[0], Steps: make([]StepReceipt, 0, len(rows)-2)}
	switch result.Status {
	case "accepted", "success", "failed", "unverified":
	default:
		return Receipt{}, ErrStepUnknown
	}
	var previous Step
	completed := true
	for _, row := range rows[1 : len(rows)-1] {
		name, status, _ := strings.Cut(row, " ")
		if status != "done" && status != "pending" {
			return Receipt{}, ErrStepUnknown
		}
		// 普通步骤只可接在已完成的前驱之后。首次补偿恰好相反，要保留原步骤尚未确认的事实。
		// 读取期间若恰逢新一步登记，可能得到前后矛盾的时间切片。拒绝整份结果，禁止据此重发。
		next := Step(name)
		if next == RestoreConfig || next == RestoreVersion {
			if !canRestore(previous, next) || completed != (next == RestoreVersion) || result.Status == "success" {
				return Receipt{}, ErrStepUnknown
			}
		} else if !completed || !canAdvance(previous, next) {
			return Receipt{}, ErrStepUnknown
		}
		previous, completed = next, status == "done"
		result.Steps = append(result.Steps, StepReceipt{Step: next, Completed: completed})
	}
	if result.Status == "success" && previous != "" && (previous != Record || !completed) {
		return Receipt{}, ErrStepUnknown
	}
	return result, nil
}

// ConfirmPrepared 接收 ctx（限时核对上下文）、id（实例）和 key（确定性任务号），返回独占登记或步骤读回错误。
// 应答必须来自同一受理连接的当前所有者，且该实例只登记了第一步。无远端占用的虚拟本机不能作为自动发布凭据。
func (c *Claim) ConfirmPrepared(ctx context.Context, id, key string) error {
	if c == nil || c.client == nil || c.client.IsLocal() || c.step != Prepare || c.interrupted || c.restored || !ValidRequest(key) || c.receipt != "request-"+key || c.base != location(c.client, id) {
		return ErrStepUnknown
	}
	receipt, err := ReadReceipt(ctx, c.client, id, key)
	if err != nil || receipt.Status != "accepted" || len(receipt.Steps) != 1 || receipt.Steps[0] != (StepReceipt{Step: Prepare}) {
		c.interrupted = true
		return ErrStepUnknown
	}
	// 读回期间若旧占用被人工释放或替换，不能仅凭仍存在的历史请求目录继续操作。
	script := c.ownerScript() + fmt.Sprintf(`cd %s
test ! -L step-prepare
test -d step-prepare
test ! -L step-prepare/done
test ! -e step-prepare/done
test ! -L step-configure
test ! -e step-configure
echo %s
`, c.receipt, c.owner)
	out, err := c.client.RunSudoStream(ctx, script, nil)
	if err != nil || ctx.Err() != nil || strings.TrimSpace(out) != c.owner {
		c.interrupted = true
		return ErrStepUnknown
	}
	return nil
}
