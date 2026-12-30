// 本机服务将命令交给通用执行器，仓储只在执行器请求提权时填入认证。
package localsvc

import (
	"errors"

	"dashbord/modules/hostkit/cmdkit"
)

// 命令与执行端口由通用基础库定义，不携带业务设置。
type (
	Cmd    = cmdkit.Cmd
	Runner = cmdkit.Runner
)

// ErrSudoRequired 表示系统无法取得本次命令需要的权限。
var ErrSudoRequired = cmdkit.ErrSudoRequired

// ErrUnsupported 表示当前服务类型不支持该动作。
var ErrUnsupported = errors.New("该类型的服务不支持此操作")

// newExecRunner 接收 source（本模块的认证写入函数），返回命令执行器，构造时不读取凭据，无错误。
func newExecRunner(source cmdkit.SudoSource) Runner { return cmdkit.NewAuthorizedRunner(source) }
