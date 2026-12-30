// 实验室工具链仅由随应用构建的可信适配器登记。外部文件只提交语言、源码和用例，不能修改镜像、挂载、探测命令或资源上限。
package infrastructure

import (
	_ "embed"
	"fmt"
	"strings"

	"dashbord/modules/practice/domain"
)

// labToolchain 描述一个封闭的执行协议。commands 接收已校验文件集，返回构建、运行、可选测试的参数数组，缺失必需入口时上层拒绝执行。
type labToolchain struct {
	language, image, version, probe string
	commands                        func(domain.LabSource) ([]string, []string, []string)
}

// 工具链顺序也是环境目录的顺序。标签用于本机发现，启动时仍绑定镜像摘要，不拉取远端依赖。
var labToolchains = []labToolchain{
	{"go", "golang:1.25-bookworm", "lab-v1", "go version", basicCommands},
	{"python", "python:3.13-slim-bookworm", "lab-v1", "python3 --version", basicCommands},
	{"javascript", "node:24-bookworm-slim", "lab-v1", "node --version", basicCommands},
	{"typescript", "node:24-bookworm-slim", "lab-v2", `node -e 'process.exit(typeof require("node:module").stripTypeScriptTypes === "function" ? 0 : 1)'`, basicCommands},
	{"java", "eclipse-temurin:21-jdk-jammy", "lab-v2", "javac -version && java -version", javaCommands},
	{"cpp", "gcc:14-bookworm", "lab-v2", "g++ --version", nativeCommands},
	{"rust", "rust:1-bookworm", "lab-v2", "rustc --version && command -v cc", nativeCommands},
	{"sql", "python:3.13-slim-bookworm", "lab-v2", `python3 -I -c 'import sqlite3; print(sqlite3.sqlite_version)'`, sqlCommands},
	{"shell", "debian:bookworm-slim", "lab-v2", "/bin/bash --version", shellCommands},
}

// findToolchain 接收领域语言号，返回对应适配器及是否支持。必须同时有领域入口、环境探测与实现，部分登记不会执行。
func findToolchain(language string) (labToolchain, bool) {
	for _, tool := range labToolchains {
		if tool.language == language && domain.LabEntry(language) != "" && tool.commands != nil && tool.probe != "" && tool.image != "" {
			return tool, true
		}
	}
	return labToolchain{}, false
}

// javaCommands 接收 Java 文件集，返回单次编译、主类及断言入口，无外部访问。禁用注解处理器，限制编译和运行堆，给虚拟机自身保留余量。
func javaCommands(src domain.LabSource) (build, run, tests []string) {
	build = []string{"javac", "-J-Xmx256m", "-J-XX:ActiveProcessorCount=1", "-proc:none", "-encoding", "UTF-8", "-d", ".", "--release", "21"}
	run = []string{"java", "-Xmx256m", "-XX:ActiveProcessorCount=1", "-cp", ".", "Main"}
	for _, f := range src.Files {
		build = append(build, f.Name)
		// 类名由已核对的文件名截取得到，只作为位置参数。测试失败立即停止，不把后续未运行的案例计为通过。
		if strings.HasPrefix(f.Name, "Test") {
			if tests == nil {
				tests = []string{"/bin/sh", "-ec", `for c do java -Xmx256m -XX:ActiveProcessorCount=1 -ea -cp . "$c"; done`, "tests"}
			}
			tests = append(tests, strings.TrimSuffix(f.Name, ".java"))
		}
	}
	return
}

// nativeCommands 接收 C++ 或 Rust 文件集，返回预编译的入口与独立测试命令。测试编译计入构建时限，各测试进程共用一次单测时限。
// 用户输入只以位置参数传递。C++ 头文件由源码包含，测试与主程序分别链接公共实现。Rust 以每个测试文件为独立 crate 根。
func nativeCommands(src domain.LabSource) (build, run, tests []string) {
	var helpers, checks []string
	for _, f := range src.Files[1:] {
		if src.Language == "cpp" && !strings.HasSuffix(f.Name, ".cpp") {
			continue
		}
		if strings.HasPrefix(f.Name, "test_") {
			checks = append(checks, f.Name)
		} else if src.Language == "cpp" {
			helpers = append(helpers, f.Name)
		}
	}
	// 编译器命令由服务端固定。辅助文件先放入位置参数，循环只遍历已核对的测试文件，避免通配符误选编译产物。
	script := `set -eu
g++ -std=c++20 -O0 -o /tmp/program main.cpp`
	if src.Language == "rust" {
		script = `set -eu
rustc --edition=2021 -o /tmp/program main.rs`
	}
	// 仅拼接由本实现生成的参数编号，不拼接任何文件名或源代码。
	var common strings.Builder
	for index := range helpers {
		common.WriteString(fmt.Sprintf(` "${%d}"`, index+1))
	}
	script += common.String()
	for n := range checks {
		pos := len(helpers) + n + 1
		if src.Language == "rust" {
			script += fmt.Sprintf("\nrustc --edition=2021 --test -o /tmp/check%d \"${%d}\"", n, pos)
		} else {
			script += fmt.Sprintf("\ng++ -std=c++20 -O0 -o /tmp/check%d \"${%d}\"", n, pos) + common.String()
		}
		if tests == nil {
			tests = []string{"/bin/sh", "-ec", `for binary do "$binary"; done`, "tests"}
		}
		tests = append(tests, fmt.Sprintf("/tmp/check%d", n))
	}
	build = append([]string{"/bin/sh", "-c", script, "build"}, helpers...)
	build = append(build, checks...)
	return build, []string{"/tmp/program"}, tests
}

// shellCommands 接收 Bash 文件集，返回每个文件的语法检查、主程序和独立测试。禁用登录脚本，不使用宿主 Shell，测试须以非零状态报告失败。
func shellCommands(src domain.LabSource) (build, run, tests []string) {
	build = []string{"/bin/sh", "-ec", `for f do /bin/bash --noprofile --norc -n "$f"; done`, "check"}
	run = []string{"/bin/bash", "--noprofile", "--norc", "main.sh"}
	for _, f := range src.Files {
		build = append(build, f.Name)
		if strings.HasPrefix(f.Name, "test_") {
			if tests == nil {
				tests = []string{"/bin/sh", "-ec", `for f do /bin/bash --noprofile --norc -e "$f"; done`, "tests"}
			}
			tests = append(tests, f.Name)
		}
	}
	return
}

// 内存库驱动作为固定资源编入宿主，只在隔离容器内通过解释器的独立模式运行，提交者不能替换驱动。
//
//go:embed lab_sql.py
var labSQL string

// sqlCommands 接收练习库文件集，返回结构预检、查询和可选断言入口。使用同一份有序文件清单，不读取外部数据库或主机目录。
func sqlCommands(src domain.LabSource) (build, run, tests []string) {
	var names []string
	check := false
	for _, f := range src.Files[1:] {
		names = append(names, f.Name)
		check = check || strings.HasPrefix(f.Name, "test_")
	}
	// args 接收固定阶段名称，返回独立参数数组。-I 排除当前目录及用户扩展对标准库加载的影响。
	args := func(mode string) []string { return append([]string{"python3", "-I", "-c", labSQL, mode}, names...) }
	if check {
		tests = args("test")
	}
	return args("build"), args("run"), tests
}
