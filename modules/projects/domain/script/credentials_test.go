// 命令凭据检查的合成样本。所有正文仅供静态匹配，不访问外部服务。
package script

import "testing"

// TestInlineCredential 接收 t（*testing.T，规则断言上下文），无返回值。
// 常见明文形式漏报、带明文的默认值误放行或纯变量引用被拦截时失败，日志只显示样本序号。
func TestInlineCredential(t *testing.T) {
	for i, command := range []string{
		"export SERVICE_API_TOKEN=fixture",
		"run --password 'fixture value'",
		"run --api-key=fixture",
		"run --token=\"${TOKEN:-fixture}\"",
		"read -H 'Authorization: Bearer fixture'",
		"read -H 'X-Api-Key: fixture'",
		"read https://account:fixture@example.invalid/path",
		"read 'https://example.invalid/?access_token=fixture'",
		"-----BEGIN OPENSSH PRIVATE KEY-----",
	} {
		if !HasInlineCredential(command) {
			t.Errorf("明文样本 %d 未拦截", i)
		}
	}
	for i, command := range []string{
		"make build",
		"run --password-stdin",
		"run --token \"$API_TOKEN\"",
		"export SERVICE_TOKEN=${TOKEN}",
		"read -H \"Authorization: Bearer $TOKEN\"",
		"read https://example.invalid/build",
		"run --token-file ./config",
	} {
		if HasInlineCredential(command) {
			t.Errorf("误拦截样本 %d", i)
		}
	}
}
