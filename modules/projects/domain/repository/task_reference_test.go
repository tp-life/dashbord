// 本文件固定提交文本的显式引用边界，避免旧议题语法误触任务。
package repository

import (
	"slices"
	"testing"
)

// TestTaskNumbers 通过 t（*testing.T）检查旧语法、边界、重复及溢出，无返回值，结果不符则失败。
func TestTaskNumbers(t *testing.T) {
	msg := "fixes #1 关闭 #2 #3 subtask:4 /task:5 task:6a task:0 task:99999999999999999999999\n关联task:7, closes TASK:8 fixes task:7 task:123"
	if got := TaskNumbers(msg); !slices.Equal(got, []int{7, 8, 123}) {
		t.Fatalf("解析到意外任务号 %v", got)
	}
}
