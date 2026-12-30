// 固定测试输入只走模拟容器协议。核对每个扩展的入口、单测发现、缺环境降级和复用镜像时的身份隔离。
package infrastructure

import (
	"os"
	"strings"
	"testing"

	"dashbord/modules/practice/domain"
)

// TestExtendedToolchains 接收测试上下文，无返回值。协议、传递内容、清理次数或用例夹具不符合约定时停止。
func TestExtendedToolchains(t *testing.T) {
	client := labFixture(t)
	tools := LabEnvironments(t.Context(), "")
	if len(tools) != 9 {
		t.Fatal("工具链目录不完整", tools)
	}
	versions := map[string]string{}
	for _, tool := range tools {
		if tool.Version == "" || versions[tool.Language] != "" || !strings.Contains(tool.Version, "/"+tool.Language+"/sha256:") {
			t.Fatal(tool)
		}
		versions[tool.Language] = tool.Version
	}
	for _, tool := range LabEnvironments(t.Context(), "主机不允许执行") {
		if tool.Version != "" || tool.Reason == "" {
			t.Fatal("未授权仍可执行", tool)
		}
	}
	for _, row := range []struct{ lang, entry, helper, test string }{
		{"java", "Main.java", "MathUtil.java", "TestMain.java"},
		{"cpp", "main.cpp", "common.cpp", "test_main.cpp"},
		{"rust", "main.rs", "common.rs", "test_main.rs"},
		{"sql", "main.sql", "schema.sql", "test_main.sql"},
		{"shell", "main.sh", "common.sh", "test_main.sh"},
	} {
		src := domain.LabSource{Title: "工具链验证", Language: row.lang, Files: []domain.LabFile{{Name: row.entry, Text: "只经标准输入上传"}, {Name: row.helper}}, Cases: []domain.LabCase{{Input: "样例一", Expected: "样例一", Check: true}, {Input: "样例二", Expected: "样例二", Check: true}}}
		tool, ok := findToolchain(row.lang)
		if !ok || src.Validate() != nil {
			t.Fatal(row)
		}
		_, _, tests := tool.commands(src)
		if len(tests) != 0 {
			t.Fatal("普通文件被错误当作测试", row)
		}
		src.Files = append(src.Files, domain.LabFile{Name: row.test})
		result, err := RunLab(t.Context(), src, versions[row.lang], false)
		if err != nil || result.Evidence.Status != "passed" || result.Evidence.Passed != 2 || result.Unit == nil || result.Evidence.Runner != versions[row.lang] {
			t.Fatal(row.lang, err, result)
		}
		if row.lang == "sql" && result.Unit.Out != "样例一" {
			t.Fatal("SQL 断言未取得首组输入")
		}
		// 任何语言都不能通过路径、大小写重名或跨语言扩展名改变命令。
		for _, invalid := range []string{"../" + row.entry, strings.ToUpper(row.entry), "helper.go", "-flag" + row.entry} {
			src.Files[1].Name = invalid
			if src.Validate() == nil {
				t.Fatal(row.lang, invalid)
			}
		}
	}
	data, err := os.ReadFile(client + ".log")
	if err != nil || strings.Contains(string(data), "只经标准输入上传") || strings.Count(string(data), "rm --force --volumes") != 5 {
		t.Fatal("传输与清理未达要求", err)
	}
}

// TestLabNativeInputs 接收测试上下文，无返回值。C++ 头文件不单独编译，辅助实现只作为位置参数，编号达到两位时必须仍是独立参数。
func TestLabNativeInputs(t *testing.T) {
	src := domain.LabSource{Title: "文件集", Language: "cpp", Files: []domain.LabFile{{Name: "main.cpp"}, {Name: "types.hpp"}, {Name: "test_main.cpp"}}, Cases: []domain.LabCase{{}}}
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i"} {
		src.Files = append(src.Files, domain.LabFile{Name: name + ".cpp"})
	}
	if err := src.Validate(); err != nil {
		t.Fatal(err)
	}
	build, _, tests := nativeCommands(src)
	if len(tests) == 0 || len(build) != 14 || strings.Contains(strings.Join(build, " "), "types.hpp") || strings.Contains(build[2], "test_main.cpp") || !strings.Contains(build[2], `"${10}"`) {
		t.Fatal(build, tests)
	}
	if _, ok := findToolchain("unknown"); ok {
		t.Fatal("未登记语言存在解释器")
	}
}
