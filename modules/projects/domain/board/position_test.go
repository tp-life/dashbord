// 本文件覆盖历史连续位置和重复位置，测试不依赖 SQLite 或网络。
package board

import (
	"errors"
	"testing"
)

// TestDensePositions 由 t（*testing.T）检查局部重排，无返回值。
// 跨越首个空位、修改输入、漏掉并列项或部分读取失败后仍写入时失败。
func TestDensePositions(t *testing.T) {
	col := []Card{{ID: "b", Order: 2}, {ID: "c", Order: 2}, {ID: "d", Order: 8}}
	failed := errors.New("读取中断")
	// yield（func(Card,error) bool）按需接收相邻卡，无返回值，读完夹具后模拟读取错误。
	right := func(yield func(Card, error) bool) {
		for _, card := range col {
			if !yield(card, nil) {
				return
			}
		}
		yield(Card{}, failed)
	}
	writes, err := Place(1, Card{ID: "x"}, right)
	if err != nil || len(writes) != 3 || col[0].Order != 2 {
		t.Fatal(writes, err)
	}
	for i, id := range []string{"x", "b", "c"} {
		if writes[i].ID != id || writes[i].Order != i+2 {
			t.Fatal(writes)
		}
	}
	col = col[:2]
	if writes, err := Place(1, Card{ID: "x"}, right); !errors.Is(err, failed) || writes != nil {
		t.Fatal(writes, err)
	}
}
