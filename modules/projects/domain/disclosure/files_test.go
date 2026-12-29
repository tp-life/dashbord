// 仓库候选必须可原样用于显示和精确定位，测试仅验证相对路径规则。
package disclosure

import "testing"

// TestAllowedPath 接收测试上下文，检查隐藏文件、凭据及路径歧义；无返回值，判断有误时失败。
func TestAllowedPath(t *testing.T) {
	for _, path := range []string{"", ".", ".env.local", "src/.hidden/a", "src/secrets.json", "id_rsa", "client.pem", "a/../b", "a//b", "app\n.go", "../test", ":(glob)*", "/etc/hosts", "keys/app", "config.yaml", "app/.git/config"} {
		if AllowedPath(path) {
			t.Errorf("不应允许 %q", path)
		}
	}
	for _, path := range []string{"README.md", "src/main.go", "docs/功能 说明.md", "[example].tsx"} {
		if !AllowedPath(path) {
			t.Errorf("应允许 %q", path)
		}
	}
}
