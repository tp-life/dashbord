// 本机环境检查用例使用独立目录和隔离的 PATH，验证入口不执行仓库程序、泄漏内容或默认安装软件。
package projects

import (
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestEnvironmentCheck 接收 t（测试上下文），无返回值。虚假命令、链接、服务缺席或端口冲突被错误处理时失败。
func TestEnvironmentCheck(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := t.TempDir()
	p, err := st.CreateProject(Project{Name: "环境检查", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(dir, "executed")
	for name, body := range map[string]string{
		"node":           "#!/bin/sh\necho fake > '" + marker + "'\n",
		"Makefile":       "install:\n\techo fake > executed\n",
		"package.json":   `{"engines":{"node":">=18"},"scripts":{"install":"echo private-data"}}`,
		"go.mod":         "module example.test/demo\ngo 1.25\ntoolchain go1.25.2\n",
		"pyproject.toml": "[project]\nrequires-python = '>=3.11'\n",
		"Cargo.toml":     "[package]\nrust-version='1.88'\n",
		".env":           "SECRET=private-data",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", dir)
	if err := os.Symlink(filepath.Join(dir, ".env"), filepath.Join(dir, ".nvmrc")); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	port := listener.Addr().(*net.TCPAddr).Port
	result := taskRequest(t, st, "POST", p.ID+"/environment/check", map[string]any{"ports": []int{port, port}})
	if result.Code != 200 || strings.Contains(result.Body.String(), "private-data") || result.Header().Get("Cache-Control") != "no-store" {
		t.Fatal(result.Code, result.Body.String())
	}
	var report environmentReport
	if err := json.Unmarshal(result.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	if report.Services != nil || report.Venv != nil || len(report.Ports) != 1 || report.Ports[0].State != "busy" {
		t.Fatal(report)
	}
	if report.HostOS != runtime.GOOS || len(report.Tools) != 7 {
		t.Fatal(report.Tools)
	}
	for _, tool := range report.Tools {
		if tool.Name == "node" && (tool.State != "unknown" || tool.Reason != "unverified") {
			t.Fatal(tool)
		}
		if tool.Name == "python3" && (tool.State != "missing" || tool.Reason != "path" || len(tool.Needs) != 1 || tool.Needs[0].Range != ">=3.11") {
			t.Fatal(tool)
		}
	}
	states := map[string]string{}
	for _, file := range report.Files {
		states[file.Path] = file.State
		if file.Path == "go.mod" && file.Suggested != "Go 1.25.2" {
			t.Fatal(file)
		}
	}
	if states[".nvmrc"] != "skipped" || states["package.json"] != "review" || states["Makefile"] != "review" || states["node_modules"] != "absent" || states[".venv"] != "absent" {
		t.Fatal(states)
	}
	for _, name := range []string{marker, filepath.Join(dir, ".venv")} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Fatal("未获批准即写入", name)
		}
	}
}

// TestEnvironmentGuard 接收 t（测试上下文），无返回值。检查非法端口、缺少批准和已有虚拟环境一律不能触发修复。
func TestEnvironmentGuard(t *testing.T) {
	_, st := openTestProjectsStore(t)
	dir := t.TempDir()
	p, err := st.CreateProject(Project{Name: "环境保护", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, ".venv")
	if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		path string
		body any
		code int
	}{
		{"check", map[string]any{"ports": []int{65536}}, 400},
		{"check", map[string]any{"ports": make([]int, 13)}, 400},
		{"venv", map[string]string{}, 400},
		{"venv", map[string]string{"token": "fake"}, 409},
	} {
		got := taskRequest(t, st, "POST", p.ID+"/environment/"+tc.path, tc.body)
		if got.Code != tc.code {
			t.Fatal(tc.path, got.Code, got.Body.String())
		}
	}
	if content, err := os.ReadFile(target); err != nil || string(content) != "keep" {
		t.Fatal("已有环境被覆盖", err)
	}
}

// TestVenvApproval 接收 t（测试上下文），无返回值。模拟重复请求、解释器替换及过期预览，无需安装或调用 Python。
func TestVenvApproval(t *testing.T) {
	dir, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	python, err := os.Stat(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved := venvApproval{token: "allow", digest: "a", root: dir, python: python, expires: time.Now().Add(time.Minute)}
	ledger := environmentApprovals{pending: map[string]venvApproval{"p": saved}}
	changed := saved
	changed.python = dir
	if ledger.claim("p", "wrong").digest != "" || ledger.claim("other", saved.token).digest != "" {
		t.Fatal("票据没有绑定原项目")
	}
	first := ledger.claim("p", saved.token)
	if first.matches(changed) || !first.matches(saved) || ledger.claim("p", saved.token).matches(saved) {
		t.Fatal("解释器替换或重复授权被接受")
	}
	saved.expires = time.Now().Add(-time.Minute)
	ledger.pending["p"] = saved
	if ledger.claim("p", saved.token).digest != "" {
		t.Fatal("接受过期票据")
	}
	// 按开始顺序决定哪一次检查可提供预览，较旧请求即使最后完成也不能覆盖新票据。
	old := ledger.beginCheck("p")
	newest := ledger.beginCheck("p")
	token := ledger.finishCheck("p", newest, saved)
	if token == "" || ledger.finishCheck("p", old, saved) != "" || !ledger.claim("p", token).matches(saved) {
		t.Fatal("迟到检查覆盖了当前预览")
	}
	token = ledger.finishCheck("p", ledger.beginCheck("p"), saved)
	noPython := ledger.beginCheck("p")
	if token == "" || ledger.claim("p", token).digest != "" || ledger.finishCheck("p", noPython, venvApproval{}) != "" || len(ledger.pending) != 0 {
		t.Fatal("缺少解释器的复检没有撤销旧批准")
	}
}

// TestVenvLocationCurrent 接收 t（*testing.T，测试上下文），无返回值。只模拟目录与程序身份，不启动解释器。
// 同路径替换项目、解释器或新建目标时，不能把旧路径上的回执解释为创建成功。
func TestVenvLocationCurrent(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "project")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	python := filepath.Join(t.TempDir(), "python3")
	target := filepath.Join(dir, ".venv")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(python, []byte("fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	// 接收 path（string，本机路径），返回文件身份，读取失败终止用例。
	stat := func(path string) os.FileInfo {
		t.Helper()
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		return info
	}
	approved := venvApproval{root: stat(dir), python: stat(python)}
	created := stat(target)
	resolved, err := filepath.EvalSymlinks(dir)
	if err != nil || !venvLocationCurrent(dir, resolved, python, approved, created) {
		t.Fatal("原始位置未通过")
	}
	for _, path := range []string{target, python, dir} {
		moved := path + "-old"
		if err := os.Rename(path, moved); err != nil {
			t.Fatal(err)
		}
		if path == python {
			if err := os.WriteFile(path, []byte("fixture"), 0700); err != nil {
				t.Fatal(err)
			}
		} else if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		if venvLocationCurrent(dir, resolved, python, approved, created) {
			t.Fatal("位置变化仍被接受", path)
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(moved, path); err != nil {
			t.Fatal(err)
		}
	}
}
