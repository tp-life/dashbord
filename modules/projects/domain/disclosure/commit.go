// 提交摘要只允许单行可预览标题。提交正文、作者、文件和补丁不属于这个授权范围。
package disclosure

import (
	"strings"
	"unicode"

	"dashbord/modules/hostkit/safetext"
)

// CommitSubject 接收 subject（Git 提交标题），返回是否可作为独立证据。拒绝时不抛错，也不返回截断片段。
// 先检查完整标题，避免把清理后的占位符或去掉凭据字段名的片段当作可核实资料。
func CommitSubject(subject string) bool {
	return len(subject) <= 512 && strings.TrimSpace(subject) != "" &&
		strings.IndexFunc(subject, unicode.IsControl) < 0 && safetext.Clean(subject) == subject
}
