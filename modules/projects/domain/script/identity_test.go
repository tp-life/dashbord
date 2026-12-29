// 自定义命令的身份边界。领域测试仅使用标识和名称，不创建本机命令或读取凭据。
package script

import "testing"

// TestScriptIdentityUpgrade 接收 t（*testing.T，断言上下文），无返回值。
// 升级后被旧消息降级、删除受阻、新建沿用同名身份或接受外部标识时失败。
func TestScriptIdentityUpgrade(t *testing.T) {
	old := []Identity{{Name: "构建"}}
	current := []Identity{{Name: "构建", ID: "已有"}}
	if CheckUpgrade(old, current) != nil || CheckUpgrade(current, old) == nil || CheckUpgrade(current, nil) != nil {
		t.Fatal("首次升级与清空应允许，旧端覆盖已有标识必须拦截")
	}
	ids, err := Assign(current, old, false)
	if err != nil || ids[0] != "" {
		t.Fatal("界面中的同名新增不得沿用旧身份")
	}
	if _, err = Assign(current, []Identity{{Name: "其他", ID: "未绑定"}}, false); err == nil {
		t.Fatal("不应允许外来身份")
	}
}
