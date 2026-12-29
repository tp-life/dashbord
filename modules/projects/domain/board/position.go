// Package board 定义项目看板的相邻定位规则，不依赖存储、传输协议或界面筛选。
package board

import (
	"errors"
	"iter"
)

// Step 为新位置预留整数间隙，旧版连续编号和同步产生的同号位置仍可正常参与排序。
const Step = 1024

// Card 是参与定位的任务标识与位置。位置相同时按项目内唯一编号排序。
type Card struct {
	ID    string
	Order int
}

// ErrRange 表示现有排序值不允许继续生成各端均可精确表达的新位置。
var ErrRange = errors.New("位置超出范围")

// Place 取左邻位置 left（int，列首为零）、移动项 moving（Card）和右侧顺序流 right
// （iter.Seq2[Card,error]，不包含移动项），返回需要写入的卡片，首项始终为移动项。
// 读取失败或位置超界时丢弃全部计算结果，调用方必须中止本次写入。
func Place(left int, moving Card, right iter.Seq2[Card, error]) ([]Card, error) {
	const limit = 1<<53 - 1
	if left < 0 || left >= limit {
		return nil, ErrRange
	}
	// 没有右邻时追加到真实列尾，接近安全整数上界时只占用一个空位。
	moving.Order = left + min(Step, limit-left)
	writes := []Card{moving}
	for card, err := range right {
		if err != nil {
			return nil, err
		}
		if card.Order < left || card.Order > limit {
			return nil, ErrRange
		}
		// 通常只消费第一张相邻卡。存在空位时取中点，为后续插入留出空间。
		if len(writes) == 1 {
			writes[0].Order = left + max(1, (card.Order-left)/2)
		}
		// 旧数据可能存在重复位置或连续编号，仅让碰撞区间依次后移，遇到空位立即停止读取。
		prev := writes[len(writes)-1].Order
		if card.Order > prev {
			break
		}
		if prev >= limit {
			return nil, ErrRange
		}
		card.Order = prev + 1
		writes = append(writes, card)
	}
	return writes, nil
}
