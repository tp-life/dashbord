// 阅读定位仅依赖本模块的消息与临时目录，不导入任何项目业务代码或测试工具。
package codelab

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestBoundReader 输入 t（测试上下文），无返回值。目录漂移、项目错位、范围越界或重复绑定仍能打开时失败。
func TestBoundReader(t *testing.T) {
	ref := ProjectRef{ID: "p", LocalDir: t.TempDir()}
	repo := CodelabRepo{ID: "r", Source: "project", ProjectID: ref.ID, LocalDir: ref.LocalDir, Subdir: "src"}
	target := readerTarget{ProjectID: ref.ID, File: "src/example.txt", Line: 1}
	if boundReader(ref, []CodelabRepo{repo}, target) != repo.ID {
		t.Fatal("有效绑定未识别")
	}
	if boundReader(ref, []CodelabRepo{repo, repo}, target) != "" {
		t.Fatal("绑定不唯一")
	}
	other := ref
	other.LocalDir = t.TempDir()
	if boundReader(other, []CodelabRepo{repo}, target) != "" {
		t.Fatal("绑定目录已变化")
	}
	target.File = "src-copy/example.txt"
	if boundReader(ref, []CodelabRepo{repo}, target) != "" {
		t.Fatal("跨出阅读范围")
	}
	target.ProjectID = "another"
	target.File = "src/example.txt"
	if boundReader(ref, []CodelabRepo{repo}, target) != "" {
		t.Fatal("选择了错误的项目")
	}
}

// TestReaderRechecksAccess 接收 t（*testing.T，隔离仓库和数据库），无返回值。
// 正常请求须返回唯一仓库。第二次解析时若已撤权，应拒绝返回标识，即使本机文件和能力消息完全相同。
func TestReaderRechecksAccess(t *testing.T) {
	const file = "src/example [1].txt"
	dir := writeTestRepoFiles(t, map[string]string{file: "first\nsecond\n"})
	// git 接收 args（字符串序列，夹具命令），返回去除换行的输出。隔离用户配置与签名，失败时直接终止。
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_LITERAL_PATHSPECS=1"}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("创建阅读样本失败 %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q")
	git("add", "--", file)
	git("-c", "user.name=Reader", "-c", "user.email=reader@example.invalid", "commit", "-qm", "sample")
	target := readerTarget{ProjectID: "p", Head: git("rev-parse", "HEAD"), File: file, Line: 2}
	_, st := openTestCodelabStore(t)
	m := NewWithStore(st, t.TempDir())
	defer m.Close()
	// 只在测试开始前串行准备本模块数据。两次读取之间不写库，不需要跨越能力调用的事务或锁。
	repo, err := st.SaveCodelabRepo(CodelabRepo{DisplayName: "sample", Subdir: "src"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveCodelabRepoLocal(CodelabRepoLocal{RepoID: repo.ID, LocalDir: dir, Source: "project", ProjectID: target.ProjectID}); err != nil {
		t.Fatal(err)
	}
	m.Broker = broker.New(nil, nil)
	m.Broker.DeclareConsumer(m.ID(), projectCheckoutsV1)
	calls, allowed, revoke := 0, true, false
	// 无参数，返回当前模拟文件许可。能力调用和权限检查均在用例所在协程内顺序执行。
	m.LocalAllowed = func() bool { return allowed }
	// 模拟公开协议。接收上下文、调用方与查询消息，返回本地声明的项目快照字节或序列化错误。
	query := func(context.Context, broker.Caller, any) (any, error) {
		calls++
		if revoke && calls == 2 {
			allowed = false
		}
		return json.Marshal(map[string][]ProjectRef{"projects": {{ID: target.ProjectID, LocalDir: dir}}})
	}
	if err := m.Broker.ProvideWithLocal("projects", module.CapabilitySpec{ID: projectCheckoutsV1}, nil, query); err != nil {
		t.Fatal(err)
	}
	if id, err := m.projectReader(t.Context(), target); err != nil || id != repo.ID || calls != 2 {
		t.Fatal("有效项目未通过两次核对", id, err, calls)
	}
	calls, revoke = 0, true
	if id, err := m.projectReader(t.Context(), target); id != "" || !errors.Is(err, errReaderAccess) || calls != 2 {
		t.Fatal("读取期间撤权仍返回定位", id, err, calls)
	}
}
