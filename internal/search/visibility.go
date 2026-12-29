// 宿主查询上下文传递单次可见范围，避免在并发查询之间共享当前令牌。
package search

import "context"

// visibilityKey 隔离上下文键，防止外部输入用同名字符串替换授权函数。
type visibilityKey struct{}

// WithVisibility 接受上下文及只读模块判定函数，返回派生上下文，无异常。嵌套授权只能进一步收窄。
func WithVisibility(ctx context.Context, allowed func(string) bool) context.Context {
	// 合并已有范围和本次范围，输入模块标识，缺少新规则时拒绝，无异常。
	return context.WithValue(ctx, visibilityKey{}, func(id string) bool { return allowed != nil && allowed(id) && ModuleVisible(ctx, id) })
}

// ModuleVisible 接收上下文和模块标识，返回工具调用是否可访问该模块，无异常。普通面板仍由宿主开关管理。
func ModuleVisible(ctx context.Context, id string) bool {
	check, ok := ctx.Value(visibilityKey{}).(func(string) bool)
	return !ok || check(id)
}
