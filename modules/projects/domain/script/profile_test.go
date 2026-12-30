// 运行配置规则回归，以固定身份验证跨设备版本合并和便携输入边界。
package script

import (
	"slices"
	"testing"
)

// TestProfileHeads 接收 t（测试上下文），无返回值。相同输入重复生成、乱序修改或删除掩盖并发分支时失败。
func TestProfileHeads(t *testing.T) {
	base := Revision{ProjectID: "p", ProfileID: "29ce3574-17c1-4104-a7f5-4253bca23722", Definition: &Profile{Name: "测试", Program: "go", Dir: ".", Kind: "task", Timeout: 30, Success: []int{0}}}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	changed := *base.Definition
	changed.Timeout = 45
	a, b := base, base
	a.Parents = []string{base.ID()}
	b.Parents = []string{base.ID()}
	a.Definition = &changed
	b.Definition = nil
	heads := Heads([]Revision{b, base, a, a})
	if len(heads) != 2 || !slices.Contains(heads, a.ID()) || !slices.Contains(heads, b.ID()) {
		t.Fatal(heads)
	}
	merged := a
	merged.Parents = heads
	if err := merged.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := Heads([]Revision{merged, b, base, a}); !slices.Equal(got, []string{merged.ID()}) {
		t.Fatal(got)
	}
}

// TestProfilePortable 接收 t（测试上下文），无返回值。检测便携定义是否错误放行凭据、越界目录或无效策略。
func TestProfilePortable(t *testing.T) {
	base := Profile{Name: "检查", Program: "go", Args: []string{"test", "./..."}, Dir: "web", Kind: "task", Timeout: 30, Success: []int{0, 2}, Pattern: "^FAIL"}
	if err := base.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"--token", "private-value"}, {"--config=/home/user/key"}, {"X_PASSWORD=plain"}, {"--path", "~/private"}, {"a\nb"}} {
		bad := base
		bad.Args = args
		if bad.Validate() == nil {
			t.Fatal("接受不安全参数")
		}
	}
	for _, dir := range []string{"/tmp", "../other", "a/../b", "C:\\\\secret"} {
		bad := base
		bad.Dir = dir
		if bad.Validate() == nil {
			t.Fatal("接受越界目录")
		}
	}
	base.Kind = "service"
	if base.Validate() == nil {
		t.Fatal("服务不应静默继承短任务策略")
	}
}
