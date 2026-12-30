// 配置对照的公开结果只含合法变量名和变化类型，空值也属于有效输入。
package delivery

import (
	"reflect"
	"testing"
)

// TestCompareEntries 接收 t（*testing.T，测试上下文），无返回值。非法名、文件名、排序或空值处理偏离约定时失败。
func TestCompareEntries(t *testing.T) {
	before := map[string]string{"A": "", "B": "old-secret", "STABLE": "same", "bad/key": "secret"}
	after := map[string]string{"B": "new-secret", "C": "", "STABLE": "same"}
	want := []Change{{"变量", "A", "移除"}, {"变量", "B", "变更"}, {"变量", "C", "新增"}, {"变量", "", "移除"}}
	if got := CompareEntries("变量", before, after, true); !reflect.DeepEqual(got, want) {
		t.Fatal("环境变量的差异或脱敏结果错误")
	}
	files := CompareEntries("文件", nil, map[string]string{"TOKEN": "private"}, false)
	if !reflect.DeepEqual(files, []Change{{"文件", "", "新增"}}) {
		t.Fatal("文件名不得展示")
	}
}
