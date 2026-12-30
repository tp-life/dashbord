// 认证输入的生命周期测试只使用内存样本，无需系统权限或真实设备设置。
package sudoinput

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

// TestInputLifetime 接收 t（*testing.T），无返回值。重复写入、泄露、过期后可用或撤权后仍交付时失败。
func TestInputLifetime(t *testing.T) {
	var saved Input
	// 接收上下文和输入槽，模拟提供者在一次调用内尝试重写。返回首次写入错误或测试失败。
	value, err := Resolve(t.Context(), func(_ context.Context, input Input) error {
		saved = input
		if err := input.Set("sample"); err != nil {
			return err
		}
		if saved.Set("other") == nil {
			t.Fatal("输入副本不能覆盖已写入的认证")
		}
		if raw, err := json.Marshal(input); err != nil || string(raw) != "{}" {
			t.Fatal("认证槽不能导出任何内容")
		}
		return nil
	})
	if err != nil || value != "sample" {
		t.Fatal("单次认证交付失败")
	}
	// 接收上下文和未使用的输入槽，模拟无配置时留空。离开回调后不得再填入。
	_, err = Resolve(t.Context(), func(_ context.Context, input Input) error {
		saved = input
		return nil
	})
	if err != nil || saved.Set("late") == nil {
		t.Fatal("未使用的输入槽应随调用结束而失效")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// 接收上下文和输入槽，模拟填入后操作被撤销，返回写入错误。执行器必须丢弃已填入的值。
	value, err = Resolve(ctx, func(_ context.Context, input Input) error {
		err := input.Set("sample")
		cancel()
		return err
	})
	if !errors.Is(err, context.Canceled) || value != "" {
		t.Fatal("已取消的操作不能取得认证")
	}
}
