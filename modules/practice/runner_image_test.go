// 旧题型与实验室共用本机 Go 隔离环境。本用例不依赖在线题库、个人记录或宿主 Go 路径。
package practice

import (
	"testing"

	"dashbord/modules/practice/infrastructure"
)

// TestLegacyGoImage 接收测试上下文 t（*testing.T），无返回值。真实镜像缺失时显式跳过，
// 其余环境、构建、序列化、样例比较或版本绑定异常均由测试失败报告。
func TestLegacyGoImage(t *testing.T) {
	env := infrastructure.LabEnvironmentFor(t.Context(), "go")
	if env.Version == "" {
		t.Skip(env.Reason)
	}
	meta, err := ParseMetaData(`{"name":"increment","params":[{"name":"x","type":"integer"}],"return":{"type":"integer"}}`)
	if err != nil {
		t.Fatal(err)
	}
	const solution = "// increment 接收整数 x，返回后继整数。样本数值均在 int 范围内，无外部错误。\nfunc increment(x int) int {return x+1}"
	cases := []TestCase{{Input: "-2", Expected: "-1"}, {Input: "4", Expected: "5"}}
	result, err := RunCases(t.Context(), "", "", meta, solution, cases, RunOptions{})
	if err != nil || result == nil || !result.CompileOK || !result.PassedAll || result.PassedCount != 2 || result.Runner != env.Version {
		t.Fatalf("旧题型在当前镜像中未通过，结果 %+v，错误 %v", result, err)
	}
}
