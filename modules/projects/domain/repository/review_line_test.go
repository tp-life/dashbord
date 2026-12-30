// 行定位规则用例完全基于内存差异，验证上下文候选与授权位置不可互换。
package repository

import "testing"

// TestReviewLineIdentity 以 t（测试上下文）检查增删坐标、截断及行移动，无返回值，任何自动迁移均失败。
func TestReviewLineIdentity(t *testing.T) {
	file := ReviewAnchor{Version: "v1", Head: "head", Base: "base", Page: 1, Path: "new", OldPath: "old"}
	const block = " 头\n-旧行\n+新行\n 尾\n"
	rows, err := ReviewLines(file, "@@ -4,3 +5,3 @@\n"+block)
	if err != nil || len(rows) != 4 || rows[0].Anchor != nil || rows[1].Anchor.Side != "LEFT" || rows[1].Anchor.Line != 5 || rows[2].Anchor.Side != "RIGHT" || rows[2].Anchor.Line != 6 {
		t.Fatal(rows, err)
	}
	want := *rows[2].Anchor
	if got, err := FindReviewLine(rows, want); err != nil || got.Text != "新行" {
		t.Fatal(got, err)
	}
	if _, err := FindReviewLine(append(rows, rows[2]), want); err == nil {
		t.Fatal("重复位置被接受")
	}
	file.Head, file.Version = "new", "v2"
	moved, err := ReviewLines(file, "@@ -10,3 +11,3 @@\n"+block)
	if err != nil || moved[2].Anchor.Context != want.Context {
		t.Fatal("相同上下文应可提示候选")
	}
	if _, err := FindReviewLine(moved, want); err == nil {
		t.Fatal("沿用旧版本的位置")
	}
	changed, err := ReviewLines(file, "@@ -10,3 +11,3 @@\n 头\n-旧行\n+新行\n 变化\n")
	if err != nil || changed[2].Anchor.Context == want.Context {
		t.Fatal("未识别上下文变化")
	}
	for _, invalid := range []string{"@@ -1 +1 @@\n-old", "@@ -0 +0 @@\n-old\n+new", "@@ -1 +1 @@\n-old\n+new\n额外文本"} {
		if _, err := ReviewLines(file, invalid); err == nil {
			t.Fatal(invalid)
		}
	}
}
