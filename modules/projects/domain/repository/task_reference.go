// 本文件只解析提交中的任务编号。身份由项目限定，提交文本自身不能授权状态变更。
package repository

import (
	"regexp"
	"strconv"
	"strings"
)

// 排除网址路径、其他字段名和更长的数字，避免把远端议题或相似标识当作项目任务。
var explicitTask = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_/:@])task:([1-9][0-9]*)\b`)

// TaskNumbers 从 message（string，提交标题及正文）按出现顺序提取不重复的项目任务编号。
// 返回 []int，未命中返回 nil。超出本机整数范围时跳过，不截断成其他任务号，不返回错误。
func TaskNumbers(message string) []int {
	var numbers []int
	seen := make(map[int]bool)
	for _, match := range explicitTask.FindAllStringSubmatch(message, -1) {
		n, err := strconv.Atoi(match[1])
		if err == nil && !seen[n] {
			numbers = append(numbers, n)
			seen[n] = true
		}
	}
	return numbers
}

// deliveryPhrase 只识别同一行、同一短语中的交付动词。不能把另一行的普通引用或网址中的文本升级成请求。
var deliveryPhrase = regexp.MustCompile(`(?i)(?:^|[^a-z0-9_/:@])(fixes|closes)[ \t]+task:([1-9][0-9]*)\b`)

// DeliveryIntent 接收 message（原提交全文）和 number（已由用户绑定的任务编号），返回该任务唯一的请求动词。
// 溢出、只有裸编号、缺少动词或同时请求验证与关闭时都返回空串，不推测作者意图，不抛异常。
func DeliveryIntent(message string, number int) string {
	var intent string
	for _, match := range deliveryPhrase.FindAllStringSubmatch(message, -1) {
		n, err := strconv.Atoi(match[2])
		if err != nil || n != number {
			continue
		}
		verb := strings.ToLower(match[1])
		if intent != "" && intent != verb {
			return ""
		}
		intent = verb
	}
	return intent
}
