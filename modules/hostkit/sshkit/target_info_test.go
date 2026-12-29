// 目标主机探测只在测试中检查脚本语法，避免访问真实公网服务。
package sshkit

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"dashbord/modules/hostkit/model"
)

// TestDetectPublicIPScriptSyntax 使用 t（测试上下文）验证平台脚本，无返回值。缺少 Bash 跳过，读写或语法错误使测试失败。
func TestDetectPublicIPScriptSyntax(t *testing.T) {
	bash, err := exec.LookPath("bash")
	if err != nil {
		t.Skip("bash not available")
	}
	p := filepath.Join(t.TempDir(), "detect.sh")
	if err := os.WriteFile(p, []byte(detectPublicIPScript), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(bash, "-n", p).CombinedOutput(); err != nil {
		t.Fatalf("bash -n: %v\n%s", err, out)
	}
}

// TestHostProjection 用 t（测试上下文）检查会话不外借凭据和可变主机引用，无返回值。字段泄漏或原数据被修改时失败。
func TestHostProjection(t *testing.T) {
	host := &model.Host{ID: "node", Host: "example.test", OSFamily: "darwin", Password: "secret", SudoPassword: "secret", KeyContent: "secret", KeyPath: "path", LocalKeyPath: "local", ManagedKeyPassphrase: "secret", JumpChain: []*model.Host{{Password: "hop"}}}
	client := &Client{host: host}
	got := client.Host()
	if got.ID != "node" || got.Host != host.Host || !got.IsDarwin() || got.Password != "" || got.KeyContent != "" || got.KeyPath != "" || got.LocalKeyPath != "" || got.SudoPassword != "" || got.ManagedKeyPassphrase != "" || got.JumpChain != nil || got.SaveHostKeyFP != nil {
		t.Fatal("主机投影泄漏凭据或缺失目标字段")
	}
	got.ID = "changed"
	if host.ID != "node" {
		t.Fatal("修改投影影响了会话")
	}
}
