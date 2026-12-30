// 部署按本机操作的上下文向宿主申请一次性认证。远端 SSH 不使用此能力。
package records

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/cmdkit"
)

// SudoInputV1 是部署消费的原生能力名称，输入只包含执行器的临时写入口。
const SudoInputV1 = "local.sudo_input.v1"

// NewSudoSource 接收 b（属于当前工作台的总线），返回按次授权的函数，无装配错误。
// 不依赖提供者注册顺序，授权与读取推迟至本机执行器实际准备提权时。
func NewSudoSource(b *broker.Broker) cmdkit.SudoSource {
	// 接收 ctx（本机操作上下文）和 input（只写认证槽），返回本次授权、超时或读取错误。
	return func(ctx context.Context, input cmdkit.SudoInput) error {
		if b == nil {
			return nil
		}
		// 限制本机凭据查询的等待时间，不延长上游截止时间。禁止自动重试，避免越过用户撤权。
		ctx, cancel := context.WithTimeout(ctx, broker.DefaultTimeout)
		defer cancel()
		_, err := b.CallLocal(ctx, broker.BuiltinCaller("deploy"), SudoInputV1, input)
		// 独立发行版可沿用系统免密配置。显式停用和拒绝授权时不能改走免密执行。
		if broker.IsUnavailable(err) && !errors.Is(err, module.ErrModuleDisabled) {
			return nil
		}
		return err
	}
}
