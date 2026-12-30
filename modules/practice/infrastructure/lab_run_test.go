// 本文件只验证容器协议与固定样本。模拟客户端不解释收到的命令或用户文件，真实镜像验证另行标记。
package infrastructure

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dashbord/modules/practice/domain"
)

// labFixture 接收测试上下文，返回模拟客户端的日志地址。创建一个不接收请求的本机套接字，避免测试访问系统服务或继承真实凭据。
func labFixture(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("本机适配器仅支持 Unix 套接字")
	}
	home, err := os.MkdirTemp("/tmp", "pq-lab-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	dir := filepath.Join(home, ".docker", "run")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sock, err := net.Listen("unix", filepath.Join(dir, "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sock.Close() })
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	t.Setenv("DOCKER_HOST", "tcp://invalid")
	t.Setenv("LAB_PRIVATE", "private")
	// 只按照固定参数模拟结果。遇到继承宿主配置、错误的隔离参数或未知指令立即失败；严禁在宿主解释工作区源码。
	script := `#!/bin/sh
set -eu
test -z "${LAB_PRIVATE:-}${DOCKER_HOST:-}"
test "$1" = --host
test "$3" = --config
log="$0.log"
shift 4
printf '%s\n' "$*" >> "$log"
case "$1" in
image) printf 'sha256:%064d\n' 0 ;;
run) case "$*" in
 *--pull=never*--network=none*--read-only*--cap-drop=ALL*--user=65534:65534*--pids-limit=64*--memory=512m*--cpus=1*--tmpfs*sha256:*) exit 0 ;;
 *) exit 2 ;;
 esac ;;
rm) exit 0 ;;
exec)
 case "$*" in
 *NoNewPrivs*) test ! -f "$0.deny" ;;
 *"tar -xf"*) cat >/dev/null ;;
 *"cat /sys/fs/cgroup/memory.peak") echo 1048576 ;;
 *"python3 -m py_compile"*) test ! -f "$0.compile" ;;
 *"python3 -m unittest"*) echo OK ;;
 *"python3 main.py") cat ;;
 *"javac -J-Xmx"*|*"g++ -std=c++20"*|*"rustc --edition=2021"*|*"--norc -n"*|*" build schema.sql test_main.sql") echo built ;;
 *"tests TestMain"|*"tests /tmp/check0"|*"tests test_main.sh") echo OK ;;
 *" test schema.sql test_main.sql") cat ;;
 *" -cp . Main"|*"work /tmp/program"|*"--norc main.sh"|*" run schema.sql test_main.sql") cat ;;
 *"large-output") head -c 70000 /dev/zero ;;
 *"slow-operation") exec sleep 3 ;;
 *) exit 3 ;;
 esac ;;
*) exit 4 ;;
esac
`
	client := filepath.Join(home, "docker")
	if err = os.WriteFile(client, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	return client
}

// TestLabProtocol 接收测试上下文，无返回值。输入隔离、预检、超限、单测、结果分类或清理指令不符合协议时失败。
func TestLabProtocol(t *testing.T) {
	client := labFixture(t)
	ctx := t.Context()
	src := domain.LabSource{Title: "原样返回", Language: "python", Files: []domain.LabFile{{Name: "main.py", Text: "私人源码"}, {Name: "test_echo.py"}}, Cases: []domain.LabCase{{Input: "x\r\n", Expected: "x", Check: true}, {Input: "y", Expected: "y", Check: true}}}
	ver := LabEnvironmentFor(ctx, src.Language).Version
	if ver == "" {
		t.Fatal("没有获取模拟镜像")
	}
	// run 接收希望得到的状态和构建标记，返回本次结果，错误或输入标识不一致时中止。
	run := func(status string, build bool) LabResult {
		t.Helper()
		r, err := RunLab(ctx, src, ver, build)
		if err != nil || r.Evidence.Status != status || r.Evidence.Digest != src.Digest() || r.Evidence.Runner != ver {
			t.Fatal(status, r, err)
		}
		return r
	}
	if r := run("built", true); r.Unit != nil || len(r.Cases) != 0 {
		t.Fatal("只构建却执行了测试")
	}
	if r := run("passed", false); r.Unit == nil || r.Unit.Out != "OK\n" || r.Peak != 1024 || r.Evidence.Passed != 2 {
		t.Fatal(r)
	}
	src.Cases[1].Check = false
	run("observed", false)
	src.Cases[0].Expected = "x "
	run("failed", false)
	if err := os.WriteFile(client+".compile", nil, 0600); err != nil {
		t.Fatal(err)
	}
	run("compile", false)
	if _, err := RunLab(ctx, src, ver+"-old", false); err == nil {
		t.Fatal("过期镜像仍可用")
	}
	if err := os.WriteFile(client+".deny", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := RunLab(ctx, src, ver, false); err == nil {
		t.Fatal("未预检就上传文件")
	}
	record, err := os.ReadFile(client + ".log")
	log := string(record)
	if err != nil || strings.Count(log, "rm --force --volumes") != 7 || strings.Count(log, "tar -xf") != 5 || strings.Contains(log, "私人源码") {
		t.Fatal("清理次数、输入或上传不符", err, log)
	}
	engine, err := localEngine()
	if err != nil {
		t.Fatal(err)
	}
	if r := engine.command(ctx, time.Second, nil, "exec", "large-output"); r.Status != "limit" || len(r.Out) != 65536 {
		t.Fatal("输出限制未生效", r.Status, len(r.Out))
	}
	if r := engine.command(ctx, 40*time.Millisecond, nil, "exec", "slow-operation"); r.Status != "limit" {
		t.Fatal(r)
	}
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if r := engine.command(stopped, time.Second, nil, "exec", "slow-operation"); r.Status != "stopped" {
		t.Fatal(r)
	}
}

// TestLabLocalImages 接收测试上下文，无返回值。按语言检测真实本机服务，缺失时显式跳过；可用时须在受限容器中构建并返回正确输出。
func TestLabLocalImages(t *testing.T) {
	programs := map[string]string{
		"go":         "package main\nimport \"fmt\"\n// main 无参数，输出固定整数，输出错误由外层比较识别。\nfunc main(){fmt.Println(5)}",
		"python":     "print(5)",
		"javascript": "console.log(5)",
		"typescript": "const value: number = 5; console.log(value)",
		"java":       "// 验证主类入口，不读取参数。执行成功时输出 5。\npublic class Main {\n// 命令行参数未使用，无返回值或外部访问。\npublic static void main(String[] args){ System.out.println(5); } }",
		"cpp":        "#include <iostream>\n// 无参数，输出固定样例，正常返回零。\nint main(){std::cout<<5;return 0;}",
		"rust":       "// 无参数或返回值，向标准输出写入固定样例。\nfn main(){println!(\"5\");}",
		"shell":      "# 核对容器中的固定输出。\necho 5",
		"sql":        "-- 仅验证练习库。\nSELECT 5;",
	}
	for language, program := range programs {
		t.Run(language, func(t *testing.T) {
			env := LabEnvironmentFor(t.Context(), language)
			if env.Version == "" {
				t.Skip(env.Reason)
			}
			src := domain.LabSource{Title: "环境验证", Language: language, Files: []domain.LabFile{{Name: domain.LabEntry(language), Text: program}}, Cases: []domain.LabCase{{Expected: "5", Check: true}}}
			r, err := RunLab(t.Context(), src, env.Version, false)
			if err != nil || r.Evidence.Status != "passed" {
				t.Fatal(err, r)
			}
		})
	}
}

// TestCacheProjectImage 接收测试上下文，无返回值。仅使用仓内固定测试样本，真实镜像不可用时明确跳过，不生成学习成绩。
func TestCacheProjectImage(t *testing.T) {
	sample, err := os.ReadFile("testdata/cache_reference.go")
	if err != nil {
		t.Fatal(err)
	}
	course := domain.CacheCourse()
	source := domain.LabSource{Language: "go", Files: []domain.LabFile{{Name: "main.go", Text: domain.CacheDriver}, {Name: "cache.go", Text: string(sample)}}}
	var tasks []string
	for i, m := range course {
		tasks = append(tasks, m.Requirement)
		source.Task = strings.Join(tasks, "\n")
		source.Cases = append(source.Cases, m.Case)
		for _, mode := range []string{"教程", "挑战", "独立"} {
			source.Title = "缓存服务 · " + m.Title + " · " + mode
			work := domain.CacheWork{Version: 1, Stage: i + 1, Mode: mode, Reflection: "样本复盘"}
			if err := work.Validate(source); err != nil {
				t.Fatal(i, mode, err)
			}
			if err := source.Validate(); err != nil {
				t.Fatal(err)
			}
		}
	}
	env := LabEnvironmentFor(t.Context(), "go")
	if env.Version == "" {
		t.Skip(env.Reason)
	}
	r, err := RunLab(t.Context(), source, env.Version, false)
	if err != nil || r.Evidence.Status != "passed" || r.Evidence.Passed != 8 {
		t.Fatal(err, r)
	}
}
