// 作业选段的领域边界用例只使用合成的脱敏文本，不需要网络、存储或模型。
package disclosure

import (
	"strings"
	"testing"
)

// TestCILogRangeExcerpt 接收 t（测试上下文），无返回值。行号偏移、静默裁剪或接受隐藏内容时报告失败。
func TestCILogRangeExcerpt(t *testing.T) {
	const log = "开始\n\n[已隐去]\n失败\n"
	got, err := (CILogRange{From: 2, To: 4}).Excerpt(log, false)
	if err != nil || got != "\n[已隐去]\n失败" {
		t.Fatal("丢失行号对应的空行或占位", err)
	}
	for _, r := range []CILogRange{{0, 1}, {3, 2}, {2, 3}, {4, 5}, {1, 121}, {1, 5001}} {
		if text, err := r.Excerpt(log, false); err == nil || text != "" {
			t.Errorf("接受无效区间 %+v", r)
		}
	}
	if _, err := (CILogRange{1, 1}).Excerpt(log, true); err == nil {
		t.Fatal("截断日志仍可外发")
	}
	if _, err := (CILogRange{4881, 5000}).Excerpt(strings.Repeat("行\n", 5000), false); err != nil {
		t.Fatal("拒绝合法末段", err)
	}
	if (CILogRange{4880, 5000}).Valid() || (CILogRange{5001, 5001}).Valid() {
		t.Fatal("行数上限失效")
	}
	// 每个汉字占三个字节。超过预算时不能自动替换成末尾的局部片段。
	full := strings.Repeat("字", 4000)
	if got, err := (CILogRange{1, 1}).Excerpt(full, false); err != nil || got != full {
		t.Fatal("误拒绝字节边界", err)
	}
	if got, err := (CILogRange{1, 1}).Excerpt(full+"!", false); err == nil || got != "" {
		t.Fatal("超预算仍返回正文")
	}
}
