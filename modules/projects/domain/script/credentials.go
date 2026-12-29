// 自定义命令中的常见明文凭据检查。只分析静态文本，不展开变量或调用命令解释器。
package script

import "regexp"

// 仅匹配用途明确的字段与选项。普通的 KEY、文件名、--password-stdin 等不应触发。
// 赋值、命令参数、请求头和地址共享值检查，明确区分纯变量引用与包含明文的默认值。
const sensitiveName = `(?:[[:alnum:]_]+_)?(?:token|password|passwd|secret|api[_-]?key|access[_-]?key|private[_-]?key)`
const credentialValue = `["']?([^[:space:]"';&|<>]+)`

var (
	credentialPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(?:^|[[:space:];"'?&|])` + sensitiveName + `=` + credentialValue),
		regexp.MustCompile(`(?i)(?:^|[[:space:]"'])--` + sensitiveName + `(?:=|[[:space:]]+)` + credentialValue),
		regexp.MustCompile(`(?i)\b(?:authorization:[[:space:]]*(?:bearer|basic)|x-api-key:)[[:space:]]+` + credentialValue),
		regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.-]*://[^/@[:space:]]*?:([^@/[:space:]]+)@`),
	}
	variableReference = regexp.MustCompile(`^\$(?:[A-Za-z_][A-Za-z0-9_]*|\{[A-Za-z_][A-Za-z0-9_]*\})$`)
	keyMarker         = regexp.MustCompile(`-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY-----|\b(?:gh[pousr]_[A-Za-z0-9]{30,}|github_pat_[A-Za-z0-9_]{40,}|glpat-[A-Za-z0-9_-]{20,})`)
)

// HasInlineCredential 接收 command（命令正文），返回是否含已知的明文凭据形式，无错误。
// 仅返回真假，错误、日志和同步冲突中均不应复述命中的值。规则无法识别任意编码或运行时拼接的秘密。
func HasInlineCredential(command string) bool {
	if keyMarker.MatchString(command) {
		return true
	}
	for _, pattern := range credentialPatterns {
		for _, match := range pattern.FindAllStringSubmatch(command, -1) {
			if !variableReference.MatchString(match[1]) {
				return true
			}
		}
	}
	return false
}
