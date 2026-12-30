// Package textkit 提供不依赖任何业务协议的文本和字符串集合运算。
package textkit

import (
	"encoding/json"
	"strings"
)

// Compact 接收 values（多个 string），返回去除两端空白及空项后的新切片，无错误。
func Compact(values ...string) []string {
	out := make([]string, 0, len(values))
	for _, v := range values {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// Preview 接收 raw（string）及 limit（int，最多字符数），返回单行预览，无错误。按字符截取，避免切开多字节内容。
func Preview(raw string, limit int) string {
	if limit <= 0 {
		return ""
	}
	s := strings.TrimSpace(strings.ReplaceAll(raw, "\n", " "))
	n := 0
	for i := range s {
		if n == limit {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

// Strings 接收 raw（string，JSON 数组或逗号分隔文本），返回字符串列表。数组格式损坏时返回空，避免按分隔符误解析。
func Strings(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" {
		return nil
	}
	if !strings.HasPrefix(raw, "[") {
		return Compact(strings.Split(raw, ",")...)
	}
	var values []string
	if json.Unmarshal([]byte(raw), &values) != nil {
		return nil
	}
	return values
}

// ContainsAll 接收 values、required（[]string），返回忽略大小写和首尾空格后是否包含全部必需项，无错误。
func ContainsAll(values, required []string) bool {
	if len(required) == 0 {
		return true
	}
	set := make(map[string]bool, len(values))
	for _, v := range values {
		set[strings.ToLower(strings.TrimSpace(v))] = true
	}
	for _, v := range required {
		if !set[strings.ToLower(strings.TrimSpace(v))] {
			return false
		}
	}
	return true
}
