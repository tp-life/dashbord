// 外发过滤只使用合成字符串，不读取真实环境变量、密钥或用户目录。
package safetext

import "testing"

// TestClean 以 t（*testing.T）验证整行隐藏、终端控制符、多行密钥和正常文本；无返回值，误放或误拦均失败。
func TestClean(t *testing.T) {
	for _, raw := range []string{
		"Authorization: Basic sample", "TOK\x1b[31mEN: sample", "COOKIE: sample", "API_KEY=sample",
		"https://user:sample@host.invalid", "git fetch https://host.invalid/a?key=sample", "ghp_example123",
		"exception: /Users/example/code", "-/home/sample/repo", "file:///var/private/hidden", "C:\\Users\\demo", "a/.ssh/config",
		"-----BEGIN PRIVATE KEY-----\nexample\n-----END PRIVATE KEY-----", "a\x00b", "\xff",
	} {
		if got := Clean(raw); got != "[已隐去]" {
			t.Errorf("未过滤 %q", raw)
		}
	}
	for _, raw := range []string{"task-visible", "src/utils.ts", "项目进展", "组织/仓库", "package main", "普通文本\n后续说明"} {
		if got := Clean(raw); got != raw {
			t.Errorf("正常内容被误拦 %q", raw)
		}
	}
}
