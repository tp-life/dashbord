// 项目控制台只使用内存和临时目录验证读取边界，不启动子进程、编辑器或系统终端。
package projects

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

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
