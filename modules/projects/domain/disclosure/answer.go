// 项目助手的模型回复是未受信任的纯文本。分段只影响阅读顺序，不赋予操作能力或改变资料范围。
package disclosure

import "strings"

// SplitAnswer 接收 text（已过滤的模型回答），返回推断、证据缺口、建议三个字符串，无错误。
// 仅承认独占一行且顺序正确的标题，正文引述、重复或逆序标题保留为普通文字。
// 即使模型未遵循格式也保留原文供用户核对，缺省栏目为空，不能代替模型宣称资料充分。
func SplitAnswer(text string) (inference, gaps, suggestion string) {
	var sections [3][]string
	index := 0
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		switch strings.TrimSpace(line) {
		case "【证据缺口】":
			if index == 0 {
				index = 1
				continue
			}
		case "【建议】":
			if index < 2 {
				index = 2
				continue
			}
		}
		sections[index] = append(sections[index], line)
	}
	return strings.TrimSpace(strings.Join(sections[0], "\n")), strings.TrimSpace(strings.Join(sections[1], "\n")), strings.TrimSpace(strings.Join(sections[2], "\n"))
}
