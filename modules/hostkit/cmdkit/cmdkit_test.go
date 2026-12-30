// 使用普通子进程模拟免密时的输入流，不触发真实系统认证。
package cmdkit

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// TestBuildSudoKeepsPasswordOffCommandStdin 接收 t（*testing.T），无返回值。口令进入目标程序或业务正文被改写时失败。
func TestBuildSudoKeepsPasswordOffCommandStdin(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: sudo is not used")
	}
	name, args, stdin, pw := buildCommand(Cmd{Name: "cat", Sudo: true}, "pw")
	if name != "sudo" || stdin != "pw\n" || pw != "pw" {
		t.Fatalf("got %s %v stdin=%q pw=%q", name, args, stdin, pw)
	}
	// 模拟认证缓存命中时系统跳过密码行，直接启动后续命令。目标程序仍须读到文件结束。
	i := 0
	for i < len(args) && args[i] != "--" {
		i++
	}
	cmd := exec.Command(args[i+1], args[i+2:]...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("password leaked into the command's stdin: %q", out)
	}

	// 业务正文与认证使用不同进程。无论之前是否需要验证密码，目标程序只能得到业务输入。
	for _, password := range []string{"pw", ""} {
		_, args, stdin, pw = buildCommand(Cmd{Name: "tee", Args: []string{"/x"}, Stdin: "data", Sudo: true}, password)
		if stdin != "data" || pw != "" || args[0] != "-n" || args[len(args)-2] != "tee" {
			t.Fatal("目标命令的输入包含认证内容或参数被改变")
		}
	}
}
