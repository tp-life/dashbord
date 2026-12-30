// 开发环境规则用例不依赖本机工具或文件，覆盖版本边界和不可信清单输入。
package script

import "testing"

// TestEnvironmentVersions 接收 t（测试上下文），无返回值。版本冲突、无法解析或重新探测后状态不正确时报告失败。
func TestEnvironmentVersions(t *testing.T) {
	for _, tc := range []struct{ version, rule, want string }{
		{"1.23.1", ">=1.23.0", "ready"}, {"1.22.9", ">=1.23", "mismatch"},
		{"20.11.1", "v20", "ready"}, {"20.11.1", "^20.10.1", "ready"}, {"21.0.0", "^20.10.1", "mismatch"},
		{"0.3.1", "^0.2.9", "mismatch"}, {"0.0.4", "^0.0.3", "mismatch"},
		{"3.12.1", ">= 3.10, < 3.13", "ready"}, {"3.13.1", ">=3.10,<3.13", "mismatch"},
		{"21.0.0", "18 || 20", "unknown"}, {"19.1.1", "18 - 20", "unknown"},
		{"1.80.1", "stable", "unknown"}, {"3.13.2", "~=3.12", "unknown"},
	} {
		tool := ToolCheck{}
		tool.Require("manifest", tc.rule)
		tool.Evaluate("ready", tc.version)
		if tool.State != tc.want {
			t.Errorf("%s %s: %s", tc.version, tc.rule, tool.State)
		}
		tool.Evaluate("missing", "")
		if tool.Needs[0].Match != "" || tool.Version != "" {
			t.Fatal("复检沿用了旧状态")
		}
	}
}

// TestEnvironmentRequirements 接收 t（测试上下文），无返回值。多目录需求不得互相掩盖，未知来源不得泄漏或授权执行。
func TestEnvironmentRequirements(t *testing.T) {
	tool := ToolCheck{}
	tool.Require("web/package.json", ">=20")
	tool.Require(".nvmrc", "private-token-178")
	tool.Evaluate("ready", "18.0.0")
	if tool.State != "mismatch" || tool.Needs[1].Range != "需人工核对" || tool.Needs[1].Match != "unknown" {
		t.Fatal(tool)
	}
}
