// 本机命令执行器的认证入口只接收单次输入，调用者无法通过该接口读回已保存的密码。
package cmdkit

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"time"

	"dashbord/modules/hostkit/internal/sudoinput"
)

// SudoInput 是认证提供者可写的原生句柄，不能从 JSON 还原或跨命令使用。
type SudoInput = sudoinput.Input

// SudoSource 在本机执行前按请求上下文解析一次认证。输入写入后不返回任何凭据。
type SudoSource = sudoinput.Source

// NewAuthorizedRunner 接收 source（按请求授权的本机输入端口），返回命令执行器，无错误。
// 初始化不读取凭据，不要求能力提供者已经启动。每次需要提权时再查询当前授权。
func NewAuthorizedRunner(source SudoSource) Runner {
	return &execRunner{source: source, look: map[string]bool{}}
}

// prepare 接收 ctx（命令上下文）及 c（命令参数），返回最终程序、参数、标准输入、输出脱敏值或错误。
// 普通命令与已具备权限的进程不读取口令。拒绝授权、取消或读取异常时禁止启动命令。
func (r *execRunner) prepare(ctx context.Context, c Cmd) (string, []string, string, string, error) {
	var password string
	if c.Sudo && os.Geteuid() != 0 {
		var err error
		password, err = sudoinput.Resolve(ctx, r.source)
		if err != nil {
			return "", nil, "", "", err
		}
	}
	// 命令自带输入时，不能把密码和正文拼在同一条管道。免密规则可能按命令区分，
	// 也可能在探测之后变化。只允许单独的认证进程接收密码，实际命令始终以非交互模式启动。
	if password != "" && c.Stdin != "" {
		if err := validateSudo(ctx, password); err != nil {
			return "", nil, "", "", err
		}
	}
	name, args, stdin, mask := buildCommand(c, password)
	return name, args, stdin, mask, nil
}

// validateSudo 接收 ctx（操作上下文）及 password（单次认证值），返回取消、超时或认证错误。
// 先沿用系统现有授权，无授权时只验证一次。禁用认证缓存的设备上后续命令会安全失败，禁止重发正文或密码。
func validateSudo(ctx context.Context, password string) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil {
		return nil
	}
	cmd := exec.CommandContext(ctx, "sudo", "-S", "-p", "", "-v")
	cmd.Stdin = strings.NewReader(password + "\n")
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrSudoRequired
	}
	return nil
}
