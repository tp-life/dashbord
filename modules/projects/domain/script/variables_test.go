// 分层变量的领域用例只使用内存映射，避免依赖宿主环境和实际密钥。
package script

import (
	"slices"
	"testing"
)

// TestProfileVariablePrecedence 接收 t（测试上下文），无返回值。来源顺序错误、遗漏显式空值、别名失效后回退或越权注入时失败。
func TestProfileVariablePrecedence(t *testing.T) {
	p := Profile{Kind: "task", Name: "演示", Program: "sh", Dir: ".", Timeout: 10, Success: []int{0}, Env: []string{"A"}, Refs: map[string]string{"A": "B"}}
	if err := p.Validate(); err != nil {
		t.Fatal(err)
	}
	in := VariableLayers{System: map[string]string{"A": "a", "B": "b"}, Project: map[string]string{"A": "project", "B": "ref"}, Device: map[string]string{"A": "device"}, Tree: map[string]string{"A": "tree"}, Temporary: map[string]string{"A": ""}}
	values, rows, err := p.Variables(in)
	if err != nil || len(values) != 1 || len(rows) != 1 || !rows[0].Empty || !rows[0].Present || !rows[0].Tree || !rows[0].Device || !slices.Equal(rows[0].Overridden, []string{"系统", "项目", "运行配置引用 项目.B", "设备", "工作树"}) {
		t.Fatal("临时空值没有遮盖前序来源")
	}
	in.Temporary, in.Tree, in.Device = nil, nil, nil
	values, _, err = p.Variables(in)
	if err != nil || values["A"] != "ref" || len(values) != 1 {
		t.Fatal("别名解析错误或泄漏被引用项")
	}
	delete(in.System, "B")
	delete(in.Project, "B")
	_, rows, err = p.Variables(in)
	if err != nil || RequireVariables(rows) == nil {
		t.Fatal("失效别名不应取同名值")
	}
	in.Temporary = map[string]string{"PATH": "untrusted"}
	if _, _, err = p.Variables(in); err == nil {
		t.Fatal("临时输入越过声明范围")
	}
	for _, ref := range []string{"A", "a=b", "~/key", "/tmp/key", ""} {
		p.Refs["A"] = ref
		if p.Validate() == nil {
			t.Fatal("接受非法凭据引用")
		}
	}
}
