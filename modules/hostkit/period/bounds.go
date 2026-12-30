// Package period 提供无业务依赖的时间区间运算，统一处理当地日历边界与夏令时。
package period

import "time"

// Previous 接收 from、to（time.Time，左闭右开区间），返回上一相邻区间的起点，无错误。
// 自然月、季度和七个日历日按当地日期回退，避免跨月天数变化及夏令时导致重叠。自定义区间按相同时长回退。
func Previous(from, to time.Time) time.Time {
	if from.Day() == 1 {
		for _, months := range []int{1, 3} {
			if from.AddDate(0, months, 0).Equal(to) {
				return from.AddDate(0, -months, 0)
			}
		}
	}
	if from.AddDate(0, 0, 7).Equal(to) {
		return from.AddDate(0, 0, -7)
	}
	return from.Add(-to.Sub(from))
}

// Contains 接收 t、from、to（time.Time，事件时刻和起止边界），返回时刻是否在区间内，无错误。
// 相邻区间共享的边界归后一区间，空区间和倒置区间不包含任何时刻。
func Contains(t, from, to time.Time) bool { return !t.Before(from) && t.Before(to) }
