// 旗舰系统工具使用宿主自身的命令端口。业务模块使用各自的调用者身份，不能借用宿主身份。
package main

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/cmdkit"
)

// systemRunner 接收 b（当前工作台能力总线），返回系统集成的命令执行器，构造时不访问设置，无错误。
func systemRunner(b *broker.Broker) cmdkit.Runner {
	// 接收 ctx（命令上下文）和 input（本次认证写入口），返回执行授权、取消或设置读取错误。
	return cmdkit.NewAuthorizedRunner(func(ctx context.Context, input cmdkit.SudoInput) error {
		if b == nil {
			return nil
		}
		// 只允许宿主编译期工具使用，绝不透传页面的调用者名称。原生调用没有默认超时，沿用内核上限。
		ctx, cancel := context.WithTimeout(ctx, broker.DefaultTimeout)
		defer cancel()
		_, err := b.CallLocal(ctx, broker.BuiltinCaller("shell"), "local.sudo_input.v1", input)
		if broker.IsUnavailable(err) && !errors.Is(err, module.ErrModuleDisabled) {
			return nil
		}
		return err
	})
}
