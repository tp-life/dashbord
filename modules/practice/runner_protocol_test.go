// 旧题运行协议与源码定位的消费方测试。隔离客户端仅返回固定样本，不在宿主编译、解释或执行用户源码。
package practice

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestLegacyGoRunProtocol 接收测试上下文 t（*testing.T），无返回值。模拟命令缺失、单步超时和用户取消。
// 使用本机临时套接字与固定脚本，验证输入版本绑定及每轮清理。任一环境错误被当作成绩或取消后继续执行则失败。
func TestLegacyGoRunProtocol(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("本机隔离仅支持 Unix 套接字")
	}
	home, err := os.MkdirTemp("/tmp", "practice-run-")
	if err != nil {
		t.Fatal(err)
	}
	// 清理函数无参数、无返回值；只删除本次测试创建的临时目录，失败报告到测试上下文。
	t.Cleanup(func() {
		if err := os.RemoveAll(home); err != nil {
			t.Error(err)
		}
	})
	t.Setenv("HOME", home)
	t.Setenv("PATH", home)
	wb := openUpgradeCopy(t, t.TempDir(), true)
	if err = wb.MigrateModule("practice", Migrations()); err != nil {
		t.Fatal(err)
	}
	m := &Module{Store: NewStore(wb)}
	cache := PracticeContentCache{Slug: "sum", MetaJSON: `{"name":"sum","params":[{"name":"x","type":"integer"}],"return":{"type":"integer"}}`, HTML: "加一", SamplesJSON: "[]"}
	if err = m.Store.SavePracticeContentCache(cache); err != nil {
		t.Fatal(err)
	}
	meta, err := ParseMetaData(cache.MetaJSON)
	if err != nil {
		t.Fatal(err)
	}
	code := "// sum 接收整数 x，返回后继整数，无外部错误。\nfunc sum(x int)int{return x+1}"
	samples := []TestCase{{Input: "2", Expected: "3"}, {Input: "2"}}
	// run 接收本次上下文 ctx 和单步时限 limit，返回原始运行结果或错误；旧路径参数即使有效也不能用于宿主执行。
	run := func(ctx context.Context, limit time.Duration) (*RunResult, error) {
		return RunCases(ctx, "/usr/bin/false", home, meta, code, samples, RunOptions{CaseTimeout: limit})
	}
	if r, e := run(t.Context(), time.Second); e == nil || r != nil {
		t.Fatal("缺失环境仍取得成绩", r, e)
	}
	dir := filepath.Join(home, ".docker", "run")
	if err = os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	sock, err := net.Listen("unix", filepath.Join(dir, "docker.sock"))
	if err != nil {
		t.Fatal(err)
	}
	defer sock.Close()
	client := filepath.Join(home, "docker")
	// 模拟隔离端的固定协议。归档直接丢弃，不将任何输入拼接到命令行或写入宿主日志。
	const script = `#!/bin/sh
set -eu
shift 4
case "$1" in
 image) printf 'sha256:%064d\n' 0 ;;
 run) exit 0 ;;
 rm) echo clean >> "$0.clean" ;;
 exec)
  case "$*" in
   *NoNewPrivs*) exit 0 ;;
   *"tar -xf"*) cat >/dev/null ;;
   *"go build"*) exit 0 ;;
   *"cat /tmp/result-"*) printf '{"result":"3"}' ;;
   *"exec /tmp/program"*)
    cat >/dev/null
    if test -f "$0.wait"; then echo ready > "$0.ready"; exec sleep 4; fi ;;
   *) exit 1 ;;
  esac ;;
 *) exit 1 ;;
esac
`
	if err = os.WriteFile(client, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	got, err := run(t.Context(), time.Second)
	if err != nil || got == nil || len(got.Cases) != 2 || !got.Cases[0].Passed || !got.Cases[1].Observed || got.PassedAll {
		t.Fatal(got, err)
	}
	samples = samples[:1]
	got, err = run(t.Context(), time.Second)
	if err != nil || !got.PassedAll {
		t.Fatal(got, err)
	}
	id := m.issueRun(runDigest(cache.Slug, code, nil, false), problemVersion(&cache, cache.MetaJSON), 1, got)
	if id == "" || m.verifiedRun(id, cache.Slug, code, nil) == nil || m.verifiedRun(id, cache.Slug, code+" ", nil) != nil || m.verifiedRun(id, cache.Slug, code, samples) != nil {
		t.Fatal("代码或输入变动后错误沿用凭据")
	}
	if err = os.WriteFile(client+".wait", nil, 0600); err != nil {
		t.Fatal(err)
	}
	timed, err := run(t.Context(), 100*time.Millisecond)
	if err != nil || len(timed.Cases) != 1 || !timed.Cases[0].TimedOut {
		t.Fatal(timed, err)
	}
	if err = os.Remove(client + ".ready"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	// 无参协程只执行一次，不访问测试断言。通道回传运行错误，取消后等待容器清理完成再删除目录。
	go func() { _, err := run(ctx, 3*time.Second); done <- err }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, err := os.Stat(client + ".ready"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			cancel()
			t.Fatal("未进入运行阶段", <-done)
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal("取消被当成错误成绩", err)
	}
	cleaned, err := os.ReadFile(client + ".clean")
	if err != nil || strings.Count(string(cleaned), "clean") != 4 {
		t.Fatal(string(cleaned), err)
	}
}

// TestResearchProbeVersion 接收测试上下文 t（*testing.T），无返回值。仅通过版本化能力模拟来源，无业务模块依赖。
// 未克隆、提交漂移、定位不一致或来源停用时拒绝引用，不将来源错误当成可保存的证据。
func TestResearchProbeVersion(t *testing.T) {
	enabled := true
	// allowed 接收提供方编号 id，返回该能力当前启用状态，串行测试中无共享写入或错误。
	allowed := func(id string) bool { return id != "codelab" || enabled }
	b := broker.New(allowed, nil)
	m := &Module{Broker: b}
	sourceTrace.Consume(b, m.ID())
	q := sourceRequest{Repo: "repo", Head: "before", Steps: []tracePosition{{File: "main.go", Symbol: "main"}}}
	v := sourceReply{Reason: "仓库未克隆"}
	// reply 接收能力调用上下文、调用方及请求，返回本次固定响应，不读文件或调用网络。
	reply := func(context.Context, broker.Caller, sourceRequest) (sourceReply, error) { return v, nil }
	if err := sourceTrace.Provide(b, "codelab", module.CapabilitySpec{Title: "源码定位", Effect: "read"}, reply); err != nil {
		t.Fatal(err)
	}
	// rejected 无参数或返回值，读取失败后不得保留任何旧位置，否则测试失败。
	rejected := func() {
		t.Helper()
		if got, err := m.researchProbe(t.Context(), q); err == nil || len(got.Steps) != 0 {
			t.Fatal(got, err)
		}
	}
	rejected()
	v = sourceReply{Head: "after", Steps: []sourcePoint{{tracePosition: q.Steps[0], Line: 4, Readable: true}}}
	rejected()
	v.Head = q.Head
	if got, err := m.researchProbe(t.Context(), q); err != nil || got.Head != q.Head {
		t.Fatal(got, err)
	}
	v.Steps[0].Symbol = "other"
	rejected()
	v.Steps[0].Symbol = "main"
	enabled = false
	rejected()
}
