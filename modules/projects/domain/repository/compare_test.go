// 端点与方向的用例不加载 Git 或宿主权限。
package repository

import "testing"

// TestCompareDirection 接收 t（测试上下文），无返回值。同名引用混用、表达式注入、可变来源反向映射错误时失败。
func TestCompareDirection(t *testing.T) {
	ends := []CompareEnd{{"commit", "HEAD"}, {"branch", "refs/heads/v1"}, {"tag", "refs/tags/v1"}, {"branch", "refs/remotes/origin/main"}, {"index", ""}, {"worktree", ""}}
	for i, left := range ends {
		for j, right := range ends {
			reverse, err := CompareDirection(left, right)
			if (err != nil) != (i == j) || reverse != (i > j && i >= 4) {
				t.Fatal(left, right, reverse, err)
			}
		}
	}
	for _, bad := range []CompareEnd{{"index", "HEAD"}, {"commit", "HEAD~1"}, {"branch", "refs/tags/v1"}, {"branch", "refs/heads/topic@{1}"}, {"tag", "refs/tags/../other"}, {"commit", "abcd"}, {"branch", "--help"}, {"worktree", "."}} {
		if bad.Check() == nil {
			t.Fatal("不能接受该比较端点", bad)
		}
	}
}
