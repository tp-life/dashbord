// README 的授权单位是已提交文档中的一段连续行。文件类型和提交归属由仓库适配器确认。
package disclosure

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"dashbord/modules/hostkit/safetext"
)

// ReadmeRange 使用从一开始、两端均包含的行号。用户不能指定其他路径或 Git 对象。
type ReadmeRange struct {
	From int `json:"from"`
	To   int `json:"to"`
}

// Extract 接收 raw（完整 README 字节），返回带实际行范围的预览文字，范围无效、疑似密钥或文本超限时返回错误。
// 先排除整个文件中的密钥块和二进制，再逐行检查选段，避免仅截取密钥中间行绕过首尾标志。
func (r ReadmeRange) Extract(raw []byte) (string, error) {
	invalid := errors.New("请核对 README.md 行范围及内容，最多 80 行、4000 字节")
	if r.From < 1 || r.To < r.From || r.To-r.From >= 80 || len(raw) > 256<<10 || !utf8.Valid(raw) {
		return "", invalid
	}
	text := strings.ReplaceAll(string(raw), "\r\n", "\n")
	if strings.ContainsAny(text, "\x00\r") || strings.Contains(text, "-----BEGIN") || strings.Contains(text, "-----END") {
		return "", invalid
	}
	// 末行换行符不额外产生空白行。短文档允许按默认上限选择，发送内容中明确标注实际结束行。
	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	end := min(r.To, len(lines))
	if r.From > end {
		return "", invalid
	}
	selected := strings.Join(lines[r.From-1:end], "\n")
	if len(selected) > 4000 || strings.TrimSpace(selected) == "" || safetext.Clean(selected) != selected {
		return "", invalid
	}
	return fmt.Sprintf("README.md（第 %d 至 %d 行）\n%s", r.From, end, selected), nil
}
