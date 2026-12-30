// 本机容器联验。仅运行随测试提供的固定程序，未预置镜像时明确跳过，不下载任何文件或接触宿主工作目录。
package infrastructure

import (
	"context"
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
)

// TestLabLocalTimeouts 接收测试上下文 t（*testing.T），无返回值。各语言都应在第一组用例触发三秒上限，
// 构建失败或提前退出均不能算作超时。样本只等待或执行有界计算，不访问磁盘、网络或外部环境。
func TestLabLocalTimeouts(t *testing.T) {
	programs := map[string]string{
		"go":         "package main\nimport \"time\"\n// main 无入参和返回值，仅等待容器时限，无外部错误。\nfunc main(){time.Sleep(15*time.Second)}",
		"python":     "import time\ntime.sleep(15)",
		"javascript": "setTimeout(console.log, 15000)",
		"typescript": "const ms: number = 15000; setTimeout(console.log, ms)",
		"java":       "// 等待超时的主类。\npublic class Main {\n// main 忽略字符串参数，无返回值，中断时上抛异常。\npublic static void main(String[] args) throws InterruptedException {Thread.sleep(15000);} }",
		"cpp":        "#include <thread>\n#include <chrono>\n// main 无入参，等待后返回零，没有外部依赖。\nint main(){std::this_thread::sleep_for(std::chrono::seconds(15));return 0;}",
		"rust":       "// main 无入参和返回值，等待超时，无外部错误。\nfn main(){std::thread::sleep(std::time::Duration::from_secs(15));}",
		"shell":      "sleep 15",
		// SQLite 没有休眠函数，累加前只保留当前递推值，避免先命中内存或输出上限。
		"sql": "WITH RECURSIVE n(x) AS (VALUES(0) UNION ALL SELECT x+1 FROM n WHERE x<1000000000) SELECT max(x) FROM n",
	}
	for _, tool := range labToolchains {
		// 子用例接收独立测试上下文，无返回值。只允许缺少本机环境时跳过，登记新语言时必须补上样本。
		t.Run(tool.language, func(t *testing.T) {
			code := programs[tool.language]
			if code == "" {
				t.Fatal("没有对应的时限样本")
			}
			checkLabLimit(t, tool.language, code, "超过单步时限")
		})
	}
}

// checkLabLimit 接收测试上下文 t、语言 language、样本 code 和期望诊断 reason（三者均为字符串），无返回值。
// 仅在实际运行阶段超限且下一组未执行时通过，避免把构建超时、启动失败或输出截断误认为时间限制生效。
func checkLabLimit(t *testing.T, language, code, reason string) {
	t.Helper()
	env := LabEnvironmentFor(t.Context(), language)
	if env.Version == "" {
		t.Skip(env.Reason)
	}
	src := domain.LabSource{Title: reason, Language: language,
		Files: []domain.LabFile{{Name: domain.LabEntry(language), Text: code}},
		Cases: []domain.LabCase{{Check: true}, {Check: true}},
	}
	result, err := RunLab(t.Context(), src, env.Version, false)
	if err != nil || result.Evidence.Status != "limit" || result.Evidence.Passed != 0 || len(result.Cases) != 1 ||
		result.Cases[0].Err != reason || len(result.Cases[0].Out) > 65536 {
		t.Fatalf("%s 未按限制停止，状态 %s，执行 %d 组，构建诊断 %s，错误 %v", language, result.Evidence.Status, len(result.Cases), result.Build.Err, err)
	}
}

// TestLabLocalLimits 接收测试上下文 t（*testing.T），没有返回值。验证单流输出上限与执行中撤销。
// 运行被错误计为通过、限额失效或本次容器未被清除都会报告失败。
func TestLabLocalLimits(t *testing.T) {
	checkLabLimit(t, "shell", "printf '%070000d' 1", "输出超过单流 64 KiB 上限")
	box, err := OpenLabBox(t.Context(), "shell")
	if err != nil {
		t.Fatal(err)
	}
	defer box.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan LabOutput, 1)
	// 使用运行标记同步测试与执行进程。只有在容器内开始执行后才取消，避免只验证到启动前取消。
	// 异步任务无参数与返回值，唯一的终态通过带缓冲的通道传回，测试失败提前退出也不阻塞。
	go func() {
		done <- box.Work(ctx, 12*time.Second, nil, "/bin/sh", "-c", "touch started; sleep 15")
	}()
	deadline := time.Now().Add(6 * time.Second)
	for box.Work(t.Context(), time.Second, nil, "/bin/sh", "-c", "test -f started").Status != "" {
		if time.Now().After(deadline) {
			t.Fatal("未观察到执行开始")
		}
		time.Sleep(100 * time.Millisecond)
	}
	cancel()
	if got := <-done; got.Status != "stopped" {
		t.Fatal("主动取消后状态错误", got.Status)
	}
	box.Close()
	// 只按自己取得的随机名称检查，不清理或断言其他任务。命令执行失败不能视为容器已不存在。
	remaining := box.engine.command(t.Context(), 3*time.Second, nil, "ps", "--all", "--filter", "name="+box.name, "--format", "{{.Names}}")
	if remaining.Status != "" || strings.TrimSpace(remaining.Out) != "" {
		t.Fatal("无法确认本次容器已移除", remaining)
	}
}

// TestLabLocalTypeScriptBuild 接收测试上下文 t（*testing.T），无返回值。用带类型标注和顶层异常的
// 示例确认只构建时不执行程序，再加入无法擦除的枚举语法，辅助文件漏检或错误归类都会导致测试失败。
func TestLabLocalTypeScriptBuild(t *testing.T) {
	env := LabEnvironmentFor(t.Context(), "typescript")
	if env.Version == "" {
		t.Skip(env.Reason)
	}
	src := domain.LabSource{Title: "仅构建", Language: "typescript",
		Files: []domain.LabFile{{Name: "main.ts", Text: "const label: string = '禁止执行'; throw new Error(label)"}},
		Cases: []domain.LabCase{{Check: true}},
	}
	built, err := RunLab(t.Context(), src, env.Version, true)
	if err != nil || built.Evidence.Status != "built" || built.Unit != nil || len(built.Cases) != 0 {
		t.Fatal("类型标注预检失败或构建执行了程序", built, err)
	}
	// 入口未引用辅助文件，要求所有文件各自预检，不能靠实际执行时载入模块来发现错误。
	src.Files = append(src.Files, domain.LabFile{Name: "extra.ts", Text: "enum Direction { Up, Down }"})
	rejected, err := RunLab(t.Context(), src, env.Version, true)
	if err != nil || rejected.Evidence.Status != "compile" || !strings.Contains(rejected.Build.Err, "extra.ts") {
		t.Fatal("没有定位到不支持的辅助文件", rejected, err)
	}
}
