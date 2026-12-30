// 通用文本窗口始终先对完整内容脱敏，避免从密钥或凭据行的中间开始截取时漏过过滤。
package safetext

import (
	"crypto/sha256"
	"fmt"
	"strings"
)

// Window 接收原文 raw、来源版本 version（string）、一基行号 line 与字符上限 limit（int）。
// 返回连续脱敏文字与原件指纹。越界或空白返回空值，不访问存储、不抛出错误。
func Window(raw, version string, line, limit int) (string, string) {
	if line < 1 || line > 1_000_000 || limit < 1 || len(raw) > 4<<20 {
		return "", ""
	}
	text := Clean(raw)
	for i := 1; i < line; i++ {
		_, tail, ok := strings.Cut(text, "\n")
		if !ok {
			return "", ""
		}
		text = tail
	}
	// 从原行首开始按字符截取，不分配整篇的字符数组。指纹覆盖未选区域，改版即需重新授权。
	n := 0
	for i := range text {
		if n == limit {
			text = text[:i]
			break
		}
		n++
	}
	if strings.TrimSpace(text) == "" {
		return "", ""
	}
	return text, fmt.Sprintf("%x", sha256.Sum256([]byte(version+"\x00"+raw)))
}
