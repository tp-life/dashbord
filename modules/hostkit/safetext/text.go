// Package safetext 提供纯文本外发前的保守过滤，不访问磁盘、配置或业务实体。
package safetext

import (
	"regexp"
	"strings"
	"unicode/utf8"
)

// 先清理终端颜色，避免控制序列将字段名拆散。命中后舍弃整行，防止漏掉引号内的后半段。
var (
	ansi        = regexp.MustCompile("\\x1b\\[[0-?]*[ -/]*[@-~]")
	sensitive   = regexp.MustCompile(`(?i)authorization|bearer\s|cookie\b|password|passwd|passphrase|secret|credential|token|api[-_ ]?key|access[-_ ]?key|private[-_ ]?key|(?:^|[^a-z0-9_])[a-z_][a-z0-9_]*=|client[-_ ]?key|x-auth|\b(?:pwd|auth|key)["']?\s*[:=]|\b(?:gh[pousr]_|github_pat_|glpat-|sk-|xox[baprs]-|AKIA)[a-z0-9_-]{5,}|[a-z0-9+/_-]{40,}|[a-z][a-z0-9+.-]*://\S*@|[?&][^\s=]+=`)
	privatePath = regexp.MustCompile(`(?i)file://|(?:^|[^\p{L}\p{N}_./\]])(?:[a-z]:[\\/]|\\\\|~/|/[^/\s]|\.[a-z_])|/\.[a-z_]|\.(?:pem|p12|pfx|key|jks|kdbx)\b|id_(?:rsa|ed25519|ecdsa)|\.env\b|[\x00-\x08\x0b-\x1f\x7f\x{202a}-\x{202e}\x{2066}-\x{2069}]`)
)

// Clean 接受未截断的字符串，返回可预览文本。非法编码、二进制和含密钥块的整个输入均被替换，无异常。
// 不尝试对多行密钥逐行恢复，首尾标记可能分属不同的差异片段。普通文本仍需使用者核对。
func Clean(raw string) string {
	const removed = "[已隐去]"
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return removed
	}
	text := ansi.ReplaceAllString(raw, "")
	if strings.Contains(text, "-----BEGIN") || strings.Contains(text, "-----END") {
		return removed
	}
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	for i, line := range lines {
		if len(line) > 4096 || sensitive.MatchString(line) || privatePath.MatchString(line) {
			lines[i] = removed
		}
	}
	return strings.Join(lines, "\n")
}
