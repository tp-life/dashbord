// 本机服务独占设备提权设置。其他模块只能通过受限的原生能力为正在准备的命令提供一次认证输入。
package localsvc

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	"dashbord/modules/hostkit/cmdkit"
)

// sudoInputV1 是服务方声明的进程内协议。没有 JSON 路由，返回值不含密码、命令或配置。
const sudoInputV1 = "local.sudo_input.v1"

// provideSudoInput 接收 ctx（执行上下文）、caller（内核身份）和 arg（执行器提供的原生只写槽）。
// 成功始终返回空回执，失败返回拒绝、取消、读取或写入错误。此接口不接收也不执行命令。
func (m *Module) provideSudoInput(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	// 总线已检查设备执行权限和模块状态。限制编译期调用来源，不能只信任外部提交的调用者名称。
	if !caller.Internal || caller.Kind != module.KindBuiltin {
		return nil, broker.ErrCapabilityDenied
	}
	switch caller.ID {
	case "deploy", "frp", "shell":
	default:
		return nil, broker.ErrCapabilityDenied
	}
	input, ok := arg.(cmdkit.SudoInput)
	if !ok {
		return nil, broker.ErrCapabilityDenied
	}
	return nil, m.st.fillSudoInput(ctx, input)
}

// fillSudoInput 接收 ctx（执行上下文）及 input（只写输入槽），返回中止、读取或无效输入错误。
// 本模块自身的运行器与受权外部运行器共用读取逻辑，不向宿主或其他模块提供明文访问器。
func (s *Store) fillSudoInput(ctx context.Context, input cmdkit.SudoInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// 单键只读，不需要事务。每次执行重新读取，清空或更换口令后无需重建主机档案。
	// 读取结束后才填写输入，不在数据库连接上等待外部操作。底层错误可能包含设置内容，不能透传。
	settings, err := s.loadLocalSettings()
	if err != nil {
		return errors.New("无法读取本机提权设置")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return input.Set(settings.SudoPassword)
}
