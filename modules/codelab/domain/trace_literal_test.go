// C 字面量只参与边界定位，不提供调用候选。以最小样本保护常见空字符、转义引号和续行。
package domain

import (
	"slices"
	"testing"
)

// TestTraceCLiterals 接收测试上下文 t，无返回值。误计字符串中的调用、行号偏移或接受未闭合字面量时失败。
func TestTraceCLiterals(t *testing.T) {
	raw := []byte(`char c = '\0';
const char *text = "提示 \"fake() { \
}";
void writeValue(void) { if (c == '\0') update(); }`)
	f, err := InspectFunction(".c", raw, "writeValue")
	if err != nil || f.Line != 4 || !slices.Equal(f.Calls, []string{"update"}) {
		t.Fatal(f, err)
	}
	for _, suffix := range []string{"\n'broken", "\n\"broken\n\""} {
		if _, err = InspectFunction(".c", append(raw, suffix...), "writeValue"); err == nil {
			t.Fatal("接受未闭合字面量")
		}
	}
}
