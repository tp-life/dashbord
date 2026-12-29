// 资金加权收益按实际现金流发生时刻计算。仅统计环节近似求根，不把浮点值写入凭证或成本分录。
package domain

import (
	"math"
	"time"
)

// externalFlow 是投资者视角的收支。流入账户为投资者支出，赎回和终值为投资者收入。
type externalFlow struct {
	at    time.Time
	value Decimal
}

// MoneyReturn 区分零回报与数据不足，无法证明解唯一时只说明原因。
type MoneyReturn struct {
	Rate   *float64
	Reason string
}

// MoneyWeighted 输入同本币、时序排列的估值序列，返回实际时间按每年 365 日折算的 XIRR。缺少外部现金流换算或首尾权益时拒绝计算。
func MoneyWeighted(series []Valuation) MoneyReturn {
	if len(series) < 2 || series[0].Equity == "" || series[len(series)-1].Equity == "" {
		return MoneyReturn{Reason: "需要两个完整的首尾估值"}
	}
	first, last := series[0], series[len(series)-1]
	start, e1 := Parse(first.Equity)
	end, e2 := Parse(last.Equity)
	if e1 != nil || e2 != nil || start.cmp(zero) <= 0 || end.cmp(zero) < 0 {
		return MoneyReturn{Reason: "期初或期末净资产不满足计算条件"}
	}
	flows := []externalFlow{{first.At, zero.Sub(start)}}
	for _, v := range series[1:] {
		if v.unpricedFlow || v.Base != first.Base {
			return MoneyReturn{Reason: "缺少资金变动时的本币金额"}
		}
		flows = append(flows, v.flows...)
	}
	flows = append(flows, externalFlow{last.At, end})
	// 同时刻的入金和终值必须抵销。先用十进制合并，避免先转浮点导致小额资金流在大额转账中丢失。
	merged := make([]externalFlow, 0, len(flows))
	for _, f := range flows {
		n := len(merged)
		if n > 0 && f.at.Equal(merged[n-1].at) {
			merged[n-1].value = merged[n-1].value.Add(f.value)
		} else {
			merged = append(merged, f)
		}
	}
	// 支出都早于收入时，正折现因子下只有一次符号改变。其他序列可能多解，不以某个初值选出的根冒充唯一结果。
	positive := false
	for _, f := range merged {
		if f.value.cmp(zero) > 0 {
			positive = true
		}
		if positive && f.value.cmp(zero) < 0 {
			return MoneyReturn{Reason: "现金流多次变号，无法确认唯一年化收益"}
		}
	}
	if !positive {
		return MoneyReturn{Reason: "没有可折现的回款"}
	}
	// 对 log(1+r) 二分。贴现指数统一减去最大项，避免超长区间或接近负百分之百时溢出。
	lo, hi := -25.0, 25.0
	if presentValue(merged, lo) <= 0 || presentValue(merged, hi) >= 0 {
		return MoneyReturn{Reason: "无可确认的有限解或超出年化范围"}
	}
	for range 96 {
		mid := (lo + hi) / 2
		if presentValue(merged, mid) > 0 {
			lo = mid
		} else {
			hi = mid
		}
	}
	rate := math.Expm1((lo + hi) / 2)
	return MoneyReturn{Rate: &rate}
}

// presentValue 输入已排序的投资者现金流和对数收益率，返回等比例折现后的净额，仅用于判别符号。调用方保证列表非空。
func presentValue(flows []externalFlow, logRate float64) float64 {
	anchor := flows[0].at
	if logRate < 0 {
		anchor = flows[len(flows)-1].at
	}
	sum := 0.0
	for _, f := range flows {
		n, _ := f.value.rat().Float64()
		sum += n * math.Exp(-logRate*f.at.Sub(anchor).Hours()/(24*365))
	}
	return sum
}
