// 源码核对的本地回归。只使用临时仓库和未连网的能力总线，不依赖消费模块的实现、测试类型或真实源码。
package codelab

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
)

// TestTraceCapability 接收测试上下文 t，无返回值。验证授权、版本、目录边界和工作区漂移，任一误报或泄漏均中止。
func TestTraceCapability(t *testing.T) {
	_, st := openTestCodelabStore(t)
	m := NewWithStore(st, t.TempDir())
	dir := filepath.Join(m.DataDir, "codelab", "sample")
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0700); err != nil {
		t.Fatal(err)
	}
	// git 接收命令参数，返回临时仓库输出；任何失败直接终止，避免空提交导致误判。
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir, "-c", "user.name=Test", "-c", "user.email=sample@example.test"}, args...)...)
		cmd.Env = []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1", "PATH=" + os.Getenv("PATH")}
		data, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatal(err, string(data))
		}
		return strings.TrimSpace(string(data))
	}
	git("init", "-q")
	file := filepath.Join(dir, "src", "main.go")
	if err := os.Symlink("main.go", filepath.Join(dir, "src", "alias.go")); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"first", "second"} {
		// 行号必须来自文件物理位置，不能受编译器指令、函数值或文本内伪调用影响。
		code := "package sample\n//line other.go:82\nfunc entry(cb func()){ " + name + "(); cb(); x.flush(); _ = \"other()\" }\n"
		if err := os.WriteFile(file, []byte(code), 0600); err != nil {
			t.Fatal(err)
		}
		git("add", ".")
		git("commit", "-qm", name)
	}
	head, base := git("rev-parse", "HEAD"), git("rev-parse", "HEAD^")
	repo, err := st.SaveCodelabRepo(CodelabRepo{RemoteURL: "https://example.test/demo", Commit: head, Subdir: "src"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCodelabRepoLocal(CodelabRepoLocal{RepoID: repo.ID, LocalDir: dir, Source: "clone"}); err != nil {
		t.Fatal(err)
	}
	b := broker.New(nil, nil)
	m.RegisterCapabilities(b)
	port := broker.Cap[traceQuery, traceReply](traceID)
	q := traceQuery{Repo: repo.ID, Head: head, Base: base, Steps: []traceLocation{{File: "src/main.go", Symbol: "entry"}}}
	if _, err := port.Invoke(t.Context(), b, "another", q); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("错误调用者得到访问权", err)
	}
	// probe 接收请求，返回总线响应。未授权应由总线明确拒绝，定位错误则应仅返回可展示的原因。
	probe := func(input traceQuery) traceReply {
		t.Helper()
		out, err := port.Invoke(t.Context(), b, "practice", input)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	out := probe(q)
	if len(out.Steps) != 1 || out.Head != head || len(out.Versions) != 2 {
		t.Fatal(out)
	}
	pt := out.Steps[0]
	if pt.Line != 3 || !pt.Readable || pt.Change != "changed" || !slices.Equal(pt.Calls, []string{"second"}) || !slices.Equal(pt.Prior, []string{"first"}) || !slices.Equal(pt.Unknown, []string{"cb", "flush"}) {
		t.Fatal(pt)
	}
	if err := os.WriteFile(file, []byte("package sample"), 0600); err != nil {
		t.Fatal(err)
	}
	if changed := probe(q); len(changed.Steps) != 1 || changed.Steps[0].Readable || !slices.Equal(changed.Steps[0].Calls, pt.Calls) {
		t.Fatal("未提交工作区不应替代原有提交", changed)
	}
	stale := q
	stale.Head = base
	if probe(stale).Reason == "" {
		t.Fatal("错误提交未拦截")
	}
	for _, bad := range []string{"../main.go", "src/alias.go", "src/../main.go", "src/missing.go", "/src/main.go"} {
		q.Steps[0].File = bad
		if got := probe(q); got.Reason == "" || len(got.Steps) > 0 || strings.Contains(got.Reason, dir) {
			t.Fatal("无效定位未拒绝或泄漏路径", bad, got)
		}
	}
	// 本机权限回调无参数，固定返回拒绝，用来模拟打开研究页后撤权。
	m.LocalAllowed = func() bool { return false }
	if _, err := port.Invoke(t.Context(), b, "practice", q); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal(err)
	}
}
