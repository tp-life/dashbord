// 差异选择回归不需要真实仓库。使用固定双侧坐标，检查选行方向、跨块偏移与行尾语义。
package repository

import (
	"strings"
	"testing"
)

// TestSelectPatch 接收 t（测试环境），无返回值。选择改变无关行、跳过块后偏移错误或接受伪造行号时终止。
func TestSelectPatch(t *testing.T) {
	const header = "diff --git a/a b/a\nindex 123..456 100644\n--- a/a\n+++ b/a\n"
	raw := header + "@@ -1,2 +1,3 @@\n a\n+b\n c\n@@ -12,3 +13,3 @@\n x\n-old\n+new\n z\n"
	patch, err := ParseFilePatch(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range []struct {
		ids    []int
		staged bool
		body   string
	}{
		{[]int{2, 3}, false, "@@ -12,3 +12,3 @@\n x\n-old\n+new\n z\n"},
		{[]int{3}, false, "@@ -12,3 +12,4 @@\n x\n old\n+new\n z\n"},
		{[]int{1, 3}, true, "@@ -1,3 +1,2 @@\n a\n-b\n c\n@@ -13,3 +12,2 @@\n x\n-new\n z\n"},
	} {
		got, err := patch.Select(item.ids, item.staged)
		if err != nil || !strings.HasSuffix(got, item.body) {
			t.Fatal(item, got, err)
		}
	}
	for _, ids := range [][]int{nil, {0}, {1, 1}, {3, 4}} {
		if _, err = patch.Select(ids, false); err == nil {
			t.Fatal("接受无效行", ids)
		}
	}
	if _, err = ParseFilePatch(strings.TrimSuffix(raw, " z\n")); err == nil {
		t.Fatal("接受截断补丁")
	}
	eof, err := ParseFilePatch(header + "@@ -1 +1 @@\n-old\n" + missingLF + "\n+new\n" + missingLF + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = eof.Select([]int{2}, false); err == nil {
		t.Fatal("未拒绝缺少换行导致的隐式拼接")
	}
	if got, err := eof.Select([]int{1, 2}, false); err != nil || strings.Count(got, missingLF) != 2 {
		t.Fatal(got, err)
	}
}
