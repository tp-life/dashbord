// 行情复盘只测试数据选择规则，不发起真实模型请求。
package market

import (
	"strings"
	"testing"
)

// TestReviewSelection 验证未分组和过期行情隔离。参数 t 为测试上下文，无返回值，违规时终止。
func TestReviewSelection(t *testing.T) {
	b := BoardQuotes{Starred: true, Items: []Quote{{Name: "甲", Price: 1}, {Name: "乙", Price: 2, Group: "其他"}, {Name: "丙"}}}
	group := ""
	text, n := reviewMaterial(b, &group)
	if n != 1 || !strings.Contains(text, "甲") || strings.Contains(text, "乙") {
		t.Fatal(text)
	}
	b.Stale = true
	if _, n := reviewMaterial(b, nil); n != 0 {
		t.Fatal("不能基于失效快照生成复盘")
	}
}
