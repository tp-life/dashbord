// 组合分析只采用用户确认的原始价格与同一时点的汇率。缺少任何必要输入都不以零填充。
package domain

import (
	"errors"
	"math"
	"slices"
	"time"
)

// Point 是用户确认的估值截面，价格按标的键、汇率按原币键提供。指数必须使用同一起点和报告币种。
type Point struct {
	At                             time.Time
	Base, Source, Benchmark, Index string
	Prices, Rates                  map[string]string
	ExitFees                       map[string]string
}

// Valuation 保护估值截面和资金流口径，空字符串表示缺少可比条件。
type Valuation struct {
	Attribution                                                                *Breakdown
	flows                                                                      []externalFlow
	unpricedFlow                                                               bool
	At                                                                         time.Time
	Base, Source, Benchmark, Index, Equity, Profit, Return, Drawdown, Relative string
	Missing                                                                    []string
	Allocation                                                                 map[string]Decimal
}

// Analyze 输入估值点、账户范围与报告币种。返回按时间排序的估值，重复时点、格式或币种错误阻止计算。
func (l Ledger) Analyze(points []Point, accounts []string, base string) ([]Valuation, error) {
	if base != "CNY" && base != "USD" {
		return nil, errors.New("请选择人民币或美元")
	}
	selected := map[string]bool{}
	for _, id := range accounts {
		if _, ok := l.Accounts[id]; !ok {
			return nil, errors.New("账户范围无效")
		}
		selected[id] = true
	}
	include := func(a string) bool { return len(selected) == 0 || selected[a] || selected[l.Accounts[a].Parent] }
	slices.SortStableFunc(points, comparePoint)
	var out []Valuation
	var last time.Time
	var previous, bench Decimal
	factor, peak := one, one
	comparable := true
	benchmark := ""
	var prior Projection
	var priorPoint Point
	var partial Ledger
	partial.Method = l.Method
	partial.valuationOnly = true
	cursor := 0
	for _, pt := range points {
		if pt.Base != base {
			continue
		}
		if pt.Source == "" || !pt.At.After(last) {
			return nil, errors.New("估值时刻重复或缺少来源")
		}
		v := Valuation{At: pt.At, Source: pt.Source, Base: base, Index: pt.Index, Benchmark: pt.Benchmark, Allocation: map[string]Decimal{}}
		var flow, equity Decimal
		knownFlow := true
		// 外部流量必须有成交时的实际折算率。区间内部有资金变动而无同刻估值时仍可列出盈亏，但不伪造时间加权回报。
		for cursor < len(l.Entries) && !l.Entries[cursor].At.After(pt.At) {
			e := l.Entries[cursor]
			partial.Entries = append(partial.Entries, e)
			cursor++
			if last.IsZero() {
				continue
			}
			amount, _ := Parse(e.Amount)
			switch e.Kind {
			case "deposit", "withdraw", "opening_cash":
				if !include(e.Account) {
					continue
				}
				if e.Kind == "withdraw" {
					amount = zero.Sub(amount)
				}
			case "transfer":
				if include(e.Account) == include(e.To) {
					continue
				}
				if e.Ref != "" {
					// 证券跨范围按划转时市值计外部流量，不能直接拿取得成本代替当时公允价值。
					price, err := Parse(pt.Prices[e.Ref])
					qty, _ := Parse(e.Qty)
					if !e.At.Equal(pt.At) || err != nil || price.cmp(zero) <= 0 {
						knownFlow = false
						continue
					}
					amount = price.Mul(qty)
				}
				if include(e.Account) {
					amount = zero.Sub(amount)
				}
			case "opening":
				if include(e.Account) {
					knownFlow = false
				}
				continue
			default:
				continue
			}
			if !e.At.Equal(pt.At) {
				comparable = false
			}
			if e.Currency != base {
				if !e.At.Equal(pt.At) {
					knownFlow = false
					continue
				}
				r, err := pt.rate(e.Currency)
				if err != nil {
					knownFlow = false
					continue
				}
				amount = amount.Mul(r)
			}
			v.flows = append(v.flows, externalFlow{e.At, zero.Sub(amount)})
			flow = flow.Add(amount)
		}
		v.unpricedFlow = !knownFlow
		p, err := partial.Replay("")
		if err != nil {
			return nil, err
		}
		for _, c := range p.Cash {
			if !include(c.Account) || c.Balance.cmp(zero) == 0 {
				continue
			}
			rate, err := pt.rate(c.Currency)
			if err != nil {
				v.Missing = append(v.Missing, c.Currency+" 汇率")
				continue
			}
			x := c.Balance.Mul(rate)
			equity = equity.Add(x)
			v.Allocation[c.Currency] = v.Allocation[c.Currency].Add(x)
		}
		for _, pos := range p.Positions {
			if !include(pos.Account) || pos.Qty.cmp(zero) == 0 {
				continue
			}
			price, err := Parse(pt.Prices[pos.Ref])
			if err != nil || price.cmp(zero) <= 0 {
				v.Missing = append(v.Missing, pos.Ref+" 价格")
				continue
			}
			rate, err := pt.rate(pos.Currency)
			if err != nil {
				v.Missing = append(v.Missing, pos.Currency+" 汇率")
				continue
			}
			value := price.Mul(pos.Qty)
			// 合约名义价值不是账户资产，现金已经包括已结算盈亏，故只再计入未实现部分。
			if pos.Side != "" {
				value = pos.profit(pos.Qty, price, pos.Cost)
			}
			value = value.Mul(rate)
			equity = equity.Add(value)
			v.Allocation[pos.Ref] = v.Allocation[pos.Ref].Add(value)
		}
		idx, err := Parse(pt.Index)
		if err != nil || idx.cmp(zero) < 0 {
			return nil, errors.New("基准指数无效")
		}
		if len(v.Missing) == 0 {
			v.Equity = equity.String()
			if last.IsZero() {
				benchmark = pt.Benchmark
				bench = idx
			} else {
				if knownFlow && out[len(out)-1].Equity != "" {
					v.Profit = equity.Sub(previous).Sub(flow).String()
				}
				if !knownFlow || previous.cmp(zero) <= 0 {
					comparable = false
				}
				if comparable {
					factor = factor.Mul(equity.Sub(flow).div(previous))
					if factor.cmp(peak) > 0 {
						peak = factor
					}
				}
			}
			if comparable && (!last.IsZero() || equity.cmp(zero) > 0) {
				v.Return = factor.Sub(one).String()
				v.Drawdown = factor.div(peak).Sub(one).String()
				if benchmark != "" && benchmark == pt.Benchmark && idx.cmp(zero) > 0 && bench.cmp(zero) > 0 {
					v.Relative = factor.Sub(idx.div(bench)).String()
				}
			}
			previous = equity
		} else {
			comparable = false
			slices.Sort(v.Missing)
		}
		if !last.IsZero() {
			v.Attribution = breakdown(prior, p, priorPoint, pt, v.Profit, include)
		}
		prior, priorPoint = p, pt
		last = pt.At
		out = append(out, v)
	}
	return out, nil
}

// rate 输入原币，返回换算为报告币的正汇率。稳定币也必须提供独立来源，未知时失败。
func (pt Point) rate(c string) (Decimal, error) {
	if c == pt.Base {
		return one, nil
	}
	r, err := Parse(pt.Rates[c])
	if err != nil || r.cmp(zero) <= 0 {
		return zero, errors.New("缺少有效汇率")
	}
	return r, nil
}

// comparePoint 输入两个估值点，返回时序比较结果，无错误。
func comparePoint(a, b Point) int { return a.At.Compare(b.At) }

// Risk 是按完整日频净值估计的风险统计，收益率单位为一，基准利率和最低目标均取零。
type Risk struct {
	Volatility, Sharpe, Sortino *float64
	Reason                      string
}

// DailyRisk 输入估值序列，返回年化波动、夏普及索提诺或不可用原因。浮点仅用于展示统计，绝不回写金额。
func DailyRisk(vs []Valuation) Risk {
	if len(vs) < 3 {
		return Risk{Reason: "至少需要三个完整日估值"}
	}
	var last, sum, squares, down float64
	for i, v := range vs {
		d, err := Parse(v.Return)
		if err != nil || v.Return == "" {
			return Risk{Reason: "缺少净值或现金流前后估值"}
		}
		n, _ := d.Add(one).rat().Float64()
		if i > 0 {
			if last <= 0 || v.At.Sub(vs[i-1].At) != 24*time.Hour {
				return Risk{Reason: "需要连续等间隔日估值和正期初净值"}
			}
			r := n/last - 1
			sum += r
			squares += r * r
			if r < 0 {
				down += r * r
			}
		}
		last = n
	}
	n := float64(len(vs) - 1)
	mean := sum / n
	vol := math.Sqrt(math.Max(0, (squares-sum*mean)/(n-1)) * 365)
	if math.IsInf(vol, 0) || math.IsNaN(vol) {
		return Risk{Reason: "超出统计范围"}
	}
	out := Risk{Volatility: &vol}
	if vol > 0 {
		x := mean * 365 / vol
		out.Sharpe = &x
	} else {
		out.Reason = "波动率为零"
	}
	if down > 0 {
		x := mean * math.Sqrt(365*n/down)
		out.Sortino = &x
	} else {
		out.Reason += " 无下行波动"
	}
	return out
}

// ApplyMarks 输入完整有效账本，更新临时投影，无返回值。截面早于最后一笔相关交易或成本缺失时留空，避免把旧价格当作当前收益。
// 同时点存在不同本币的估值时按批次顺序取最后一次明确确认的原币价格，不做二次汇率折算。
func (p *Projection) ApplyMarks(l Ledger) {
	last := map[string]time.Time{}
	for _, e := range l.Entries {
		if e.Ref != "" && e.At.After(last[e.Ref]) {
			last[e.Ref] = e.At
		}
	}
	marks := map[string]Point{}
	for _, pt := range l.Points {
		for ref := range pt.Prices {
			if !pt.At.Before(last[ref]) && !pt.At.Before(marks[ref].At) {
				marks[ref] = pt
			}
		}
	}
	// 同一标的跨账户时无法从一个总费用推算每个账户的费税，拒绝重复分摊。
	counts := map[string]int{}
	for _, pos := range p.Positions {
		if pos.Side == "" && pos.Qty.cmp(zero) > 0 {
			counts[pos.Ref]++
		}
	}
	for _, pos := range p.Positions {
		pt, ok := marks[pos.Ref]
		if !ok || pos.Qty.cmp(zero) == 0 {
			continue
		}
		price, err := Parse(pt.Prices[pos.Ref])
		if err != nil || price.cmp(zero) <= 0 {
			continue
		}
		pos.Mark = price.String()
		pos.MarkAt = pt.At.Format(time.RFC3339Nano)
		pos.MarkSource = pt.Source
		if pos.Unknown {
			continue
		}
		value := price.Mul(pos.Qty).Sub(pos.Cost)
		if pos.Side != "" {
			value = pos.profit(pos.Qty, price, pos.Cost)
		}
		pos.Unrealized = value.String()
		// 只对显式输入的全部剩余股数预计卖出总费税给出保本价。合约的保证金、资金费与现货净投入不可混算。
		if raw := pt.ExitFees[pos.Ref]; raw != "" && counts[pos.Ref] == 1 && pos.Side == "" && !pos.Incomplete {
			if cost, err := Parse(raw); err == nil && cost.cmp(zero) >= 0 {
				pos.ExitFee = cost.String()
				pos.BreakEven = pos.Net.Add(cost).div(pos.Qty).String()
			}
		}
	}
}
