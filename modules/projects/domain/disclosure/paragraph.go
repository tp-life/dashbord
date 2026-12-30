// 复盘润色只接受手工填写的单段草稿。不能自动选择报告中的事实、设备回执和资料索引。
package disclosure

import (
	"errors"
	"strings"

	"dashbord/modules/hostkit/safetext"
)

// Paragraph 接收 field（人工栏目名）和 raw（待处理文本），返回可核对的原段落或范围错误。
// 润色后用户可能替换原文，故含被过滤内容或超出长度的段落整段拒绝，不能用脱敏占位符覆盖原始信息。
func Paragraph(field, raw string) (string, error) {
	if field != "reflection" && field != "next" {
		return "", errors.New("仅支持润色人工反思或下一步")
	}
	text := strings.TrimSpace(strings.ReplaceAll(raw, "\r\n", "\n"))
	if len(text) == 0 || len(text) > 6000 || strings.Count(text, "\n") >= 60 {
		return "", errors.New("请填写待润色的段落，最多 6000 字节、60 行")
	}
	if safetext.Clean(text) != text {
		return "", errors.New("这段文字含可能敏感或过长的内容，请调整后再预览")
	}
	return text, nil
}
