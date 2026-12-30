// 项目控制台只使用内存和临时目录验证读取边界，不启动子进程、编辑器或系统终端。
package projects

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// TestConsoleRunScope 接收 t（*testing.T），无返回值。用独立取消信号代替进程，归属错位、日志泄漏或误停时失败。
func TestConsoleRunScope(t *testing.T) {
	_, s := openTestProjectsStore(t)
	a, err := s.CreateProject(Project{Name: "当前项目"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateProject(Project{Name: "另一个项目"})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(s)
	defer m.Close()
	router := chi.NewRouter()
	m.Mount(router)
	first, stop := context.WithCancel(t.Context())
	defer stop()
	second, other := context.WithCancel(t.Context())
	defer other()
	// 未启动后台协程，直接装配内存索引。退出前移除模拟任务，关闭模块时无需等待不存在的进程。
	m.runs.byID["a"] = &ScriptRun{RunInfo: RunInfo{ID: "a", ProjectID: a.ID, Status: "running"}, cancel: stop}
	m.runs.byID["b"] = &ScriptRun{RunInfo: RunInfo{ID: "b", ProjectID: b.ID, Status: "running"}, cancel: other}
	defer clear(m.runs.byID)
	_, _ = m.runs.byID["a"].Write([]byte("第一条日志\n"))
	// 接收 method（HTTP 方法）、suffix（运行路径后缀）、code（预期响应码），无返回值。失败时不得夹带日志正文。
	check := func(method, suffix string, code int) {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(method, "/projects-hub/script-runs/a"+suffix, nil))
		if w.Code != code || strings.Contains(w.Body.String(), "第一条日志") != (code == 200 && method == http.MethodGet) {
			t.Fatalf("%s %s 意外响应 %d", method, suffix, w.Code)
		}
	}
	// 不论哪个项目出现在前面，重复参数都不能取得读取或停止权。连同编码后的同名参数一起核对。
	for _, query := range []string{"", "?project=" + b.ID, "?project=" + a.ID + "&project=" + b.ID,
		"?project=" + b.ID + "&project=" + a.ID, "?project=" + a.ID + "&%70roject=" + a.ID} {
		check(http.MethodGet, query, 404)
		check(http.MethodPost, "/stop"+query, 404)
	}
	check(http.MethodPost, "/stop?project="+a.ID+"&project=%zz", 400)
	for _, offset := range []string{"", "-1", "-0", "%2B1", "abc", "0&since=1", "%zz", "9223372036854775808"} {
		check(http.MethodGet, "?project="+a.ID+"&since="+offset, 400)
	}
	check(http.MethodGet, "?project="+a.ID, 200)
	check(http.MethodGet, "?project="+a.ID+"&since=0", 200)
	if first.Err() != nil || second.Err() != nil {
		t.Fatal("读取或错位请求误停了任务")
	}
	check(http.MethodPost, "/stop?project="+a.ID, 200)
	if first.Err() == nil || second.Err() != nil {
		t.Fatal("没有只停止所选任务")
	}
	// 预览后任务被淘汰，即使随后重新出现同名定义，第一次失败也必须已经消费重跑票据。
	token := m.replays.check("", [32]byte{1}, time.Now())
	w := httptest.NewRecorder()
	m.replayConsole(w, httptest.NewRequest(http.MethodPost, "/", nil), a, "", "missing", token)
	if token == "" || w.Code != 409 || m.replays.check(token, [32]byte{1}, time.Now()) != "" {
		t.Fatal("任务失效后仍可复用重跑批准")
	}
}

// TestConsoleTailBoundary 接收 t（*testing.T），无返回值。淘汰恰好一行时不能丢失下一行，坏字节替换后位置必须一致。
func TestConsoleTailBoundary(t *testing.T) {
	tail := consoleTail{data: []byte("abc\n" + strings.Repeat("x\n", (maxScriptOutput-4)/2))}
	tail.appendChunk([]byte("def\n"))
	if tail.start != 4 || len(tail.data) != maxScriptOutput {
		t.Fatal("恰好达到保留上限时多丢了一行")
	}
	run := &ScriptRun{}
	_, _ = run.Write([]byte{0xff, '\n'})
	_, text, cursor, cut := run.consoleOutput(0)
	if cut || text != "�\n" || cursor != int64(len(text)) {
		t.Fatal("无效编码破坏了字节游标")
	}
	// 操作系统可能合并相邻的管道写入。逐字节写入强制覆盖控制序列、中文和表情的每个分片边界。
	for _, b := range []byte("\x1b[32m中🙂\x1b[0m\r") {
		_, _ = run.Write([]byte{b})
		if _, out, next, reset := run.consoleOutput(cursor); out != "" || next != cursor || reset {
			t.Fatal("未完成的行提前改变了可读位置")
		}
	}
	_, _ = run.Write([]byte{'\n'})
	_, out, next, reset := run.consoleOutput(cursor)
	if reset || out != "中🙂\n" || next != cursor+int64(len(out)) {
		t.Fatal("分片字符、控制序列或回车改变了脱敏游标")
	}
}

// TestConsoleLogIsolation 接收 t（测试上下文），无返回值。跨块敏感字段未隐藏、切换丢失游标、输出超限或影响任务时失败。
func TestConsoleLogIsolation(t *testing.T) {
	a := &ScriptRun{RunInfo: RunInfo{Status: "running"}}
	b := &ScriptRun{RunInfo: RunInfo{Status: "running"}}
	_, _ = a.Write([]byte("开始\nAuthori"))
	_, first, cursor, cut := a.consoleOutput(0)
	if first != "开始\n" || cut || cursor != int64(len(first)) {
		t.Fatal("半行或偏移错误")
	}
	_, _ = b.Write([]byte("另一个任务\n"))
	_, _ = a.Write([]byte("zation: Bearer hidden-value\nsrc/main.go:7: warning\n"))
	info, next, end, cut := a.consoleOutput(cursor)
	if info.Status != "running" || cut || strings.Contains(next, "hidden-value") || strings.Contains(next, "另一个任务") || !consoleContainsLocation(next, "src/main.go", 7) || consoleContainsLocation(next, "main.go", 7) {
		t.Fatal("任务隔离、脱敏或文件边界错误")
	}
	_, _ = a.Write([]byte("-----BE"))
	_, _ = a.Write([]byte("GIN PRIVATE KEY-----\nsecret-body\n"))
	_, hidden, _, _ := a.consoleOutput(end)
	if strings.Contains(hidden, "secret-body") {
		t.Fatal("泄漏多行密钥")
	}
	_, _ = b.Write([]byte(strings.Repeat(strings.Repeat("测", 400)+"\n", 1000)))
	_, tail, _, cut := b.consoleOutput(0)
	if !cut || len(tail) > maxScriptOutput || !strings.HasPrefix(tail, "测") {
		t.Fatal("长日志未按完整行截断")
	}
}

// TestConsoleLocationAndApproval 接收 t（测试上下文），无返回值。定位未提及的文件、越界、复用其他用途票据或消费两次时失败。
func TestConsoleLocationAndApproval(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.Stat(root)
	if err != nil {
		t.Fatal(err)
	}
	p := &Project{ID: "project", LocalDir: root}
	run := &ScriptRun{RunInfo: RunInfo{Dir: ".", ProjectID: p.ID}, directory: dir, binding: root, root: root}
	if err := os.WriteFile(filepath.Join(root, "demo.go"), []byte("one\ntwo\n"), 0600); err != nil {
		t.Fatal(err)
	}
	_, _ = run.Write([]byte("demo.go:2: error\n../other.go:3: warning\n"))
	if _, _, err := consoleFile(run, p, "demo.go", 2); err != nil {
		t.Fatal(err)
	}
	if _, _, err := consoleFile(run, p, "demo.go", 1); err == nil {
		t.Fatal("允许定位未选择的行")
	}
	if _, _, err := consoleFile(run, p, "../other.go", 3); err == nil {
		t.Fatal("允许越界定位")
	}
	var terminal, replay actionApprovals
	now, digest := time.Now(), [32]byte{1}
	token := terminal.check("", digest, now)
	if token == "" || replay.check(token, digest, now) != "" || terminal.check(token, digest, now) == "" || terminal.check(token, digest, now) != "" {
		t.Fatal("批准用途或单次消费错误")
	}
}
