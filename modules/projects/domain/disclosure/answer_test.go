// 纯文本分段只识别约定的独立标题，不能因回答引用原文或省略栏目而悄悄删除证据。
package disclosure

import "testing"

// TestSplitAnswer 以 t（*testing.T）检查换行、旧式回答、缺失栏目及异常顺序，无返回值。分段丢失原文或虚构缺口时失败。
func TestSplitAnswer(t *testing.T) {
	for _, example := range []struct{ raw, inference, gaps, suggestion string }{
		{"需跟进[资料2]\r\n【证据缺口】\r\n 未给日期 \r\n【建议】\r\n联系负责人", "需跟进[资料2]", "未给日期", "联系负责人"},
		{"尚未提供依据", "尚未提供依据", "", ""},
		{"引文中的【建议】保持原样\n【建议】\n待核实", "引文中的【建议】保持原样", "", "待核实"},
		{"【证据缺口】\n未提及\n【证据缺口】\n补充", "", "未提及\n【证据缺口】\n补充", ""},
		{"【建议】\n核对\n【证据缺口】\n【建议】", "", "", "核对\n【证据缺口】\n【建议】"},
	} {
		inference, gaps, suggestion := SplitAnswer(example.raw)
		if inference != example.inference || gaps != example.gaps || suggestion != example.suggestion {
			t.Fatalf("分段与原文不符 %q => %q %q %q", example.raw, inference, gaps, suggestion)
		}
	}
}
