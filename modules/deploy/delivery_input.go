// 部署入口对每次交付、实例变更和恢复授权只接受一份明确的 JSON 对象。解析器不保存请求内容。
package deploy

import (
	"bytes"
	"encoding/json"
	"io"
	"strings"
	"unicode/utf8"
)

// decodeDeliveryInput 接收 body（io.Reader，入口已限制长度）、target（any，指向新请求结构）及 strict（bool，是否拒绝未知字段）。
// 返回能否唯一解释本次操作，读取或格式错误返回 false。失败时只允许用已读出的确认号撤权，不得执行任何业务动作。
func decodeDeliveryInput(body io.Reader, target any, strict bool) bool {
	// HTTP 的小报文限制由各入口保留。再对解压后的实时消息设上限，多读一个字节用于识别超长正文。
	const maxSize = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(body, maxSize+1))
	if err != nil || len(raw) > maxSize || !utf8.Valid(raw) {
		return false
	}
	// 先按原协议解码，保留旧版入口对扩展字段的兼容性。赋值成功也不能证明字段只出现一次。
	input := json.NewDecoder(bytes.NewReader(raw))
	if strict {
		input.DisallowUnknownFields()
	}
	if input.Decode(target) != nil {
		return false
	}
	// 单独检查键名，避免后一项静默覆盖前一项或把两份批次参数合并为新的操作。
	keys := json.NewDecoder(bytes.NewReader(raw))
	keys.UseNumber()
	first, err := keys.Token()
	if err != nil || first != json.Delim('{') || !uniqueDeliveryFields(keys, '{', false, 1) {
		return false
	}
	_, err = keys.Token()
	return err == io.EOF
}

// uniqueDeliveryFields 接收 d（*json.Decoder，位于开括号后）、open（json.Delim，容器类型）、
// identifiers（bool，键是否为实例标识）和 depth（int，当前层级）。返回本层及子层是否无歧义，格式错误或嵌套过深返回 false。
func uniqueDeliveryFields(d *json.Decoder, open json.Delim, identifiers bool, depth int) bool {
	// 协议只用浅层对象和列表，限制兼容字段的递归深度，避免一份小报文消耗过多栈空间。
	if depth > 16 {
		return false
	}
	seen := make(map[string]struct{})
	for d.More() {
		var name string
		if open == '{' {
			key, err := d.Token()
			field, ok := key.(string)
			if err != nil || !ok {
				return false
			}
			// 结构体按大小写不敏感匹配字段，版本表则按原始实例键精确匹配，不能合并两个不同目标。
			name = field
			if !identifiers {
				name = strings.ToLower(strings.ToUpper(field))
			}
			if _, duplicate := seen[name]; duplicate {
				return false
			}
			seen[name] = struct{}{}
		}
		value, err := d.Token()
		if err != nil {
			return false
		}
		if next, ok := value.(json.Delim); ok && !uniqueDeliveryFields(d, next, depth == 1 && name == "expected_versions", depth+1) {
			return false
		}
	}
	end, err := d.Token()
	return err == nil && (open == '{' && end == json.Delim('}') || open == '[' && end == json.Delim(']'))
}
