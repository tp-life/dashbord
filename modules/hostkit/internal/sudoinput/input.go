// 包 sudoinput 隔离本机执行器的一次性认证输入。只有基础库内的执行器能取走输入，业务模块只能填入。
package sudoinput

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Input 是仅当前调用有效的写入口。复制句柄也共享同一个接收状态，字段不参与 JSON 或日志格式化。
type Input struct {
	write func(string) error
}

// Source 接收 ctx（命令上下文）及 input（本次输入槽），同步填入密码或返回授权、读取错误。
// 未设置凭据时可以留空。调用结束后不允许保留句柄给后续命令使用。
type Source func(ctx context.Context, input Input) error

// Set 接收 password（本次认证的单行输入），返回无效、多次写入或失效错误。
// 换行会把口令的一部分当成命令输入，必须在写入前拒绝。错误信息不包含原值。
func (i Input) Set(password string) error {
	if i.write == nil || strings.ContainsAny(password, "\r\n\x00") {
		return errors.New("本机认证输入无效")
	}
	return i.write(password)
}

// Resolve 接收 ctx（命令上下文）及 source（当前设备的输入提供者），返回仅供执行器本次使用的口令或错误。
// 未装配、未配置时由执行器选择无交互模式。回调在锁外执行，返回后关闭输入，即使提供方保留旧句柄也不能改写结果。
func Resolve(ctx context.Context, source Source) (string, error) {
	if err := ctx.Err(); err != nil || source == nil {
		return "", err
	}
	var mu sync.Mutex
	var password string
	var closed bool
	// 接收 value（当前授权值），返回重复或过期写入错误。锁仅覆盖内存交接，不跨越查询或命令执行。
	input := Input{write: func(value string) error {
		mu.Lock()
		defer mu.Unlock()
		if closed {
			return errors.New("本机认证输入已失效")
		}
		password, closed = value, true
		return nil
	}}
	// 调用结束后清除闭包里的引用。异常退出同样关闭输入，不吞掉提供者的异常。
	defer func() {
		mu.Lock()
		password, closed = "", true
		mu.Unlock()
	}()
	if err := source(ctx, input); err != nil {
		return "", err
	}
	mu.Lock()
	defer mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	closed = true
	return password, nil
}
