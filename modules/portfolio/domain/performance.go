// 受保护的业绩分解只从有效凭证与已确认截面重建，计算结果不登记到通用事件或行情同步。
package domain

import (
	"errors"
	"slices"
	"time"
)

// Attribution 分列原币和账户，收益列按区间末汇率换算。交易手续费已经包含在净损益，费用列只供核对。
type Attribution struct {
	Account, Ref, Currency, Industry           string
	Realized, Floating, Dividend, Funding, Net Decimal
}

// Breakdown 保存连续两个估值之间的贡献，余额变动不能直接认作投资回报。
type Breakdown struct {
	Rows                                []Attribution
	Interest, Fees, Taxes, FX, Residual Decimal
	Missing                             []string
}

// Range 输入本币、日历时区与首尾日期，返回闭区间估值点。先按当地自然日筛选再重算基准和回撤，夏令时不按固定二十四小时切日。
func (l Ledger) Range(base, zone, from, to string) ([]Point, error) {
	if zone == "" {
		zone = "UTC"
	}
	loc, err := time.LoadLocation(zone)
	if err != nil || from != "" && to != "" && to < from {
		return nil, errors.New("报告时区或日期范围无效")
	}
	for _, day := range []string{from, to} {
		if day != "" {
			if _, err := time.Parse(time.DateOnly, day); err != nil {
				return nil, errors.New("日期格式无效")
			}
		}
	}
	var points []Point
	for _, pt := range l.Points {
		date := pt.At.In(loc).Format(time.DateOnly)
		if pt.Base == base && (from == "" || date >= from) && (to == "" || date <= to) {
			points = append(points, pt)
		}
	}
	return points, nil
}

// unrealizedAt 输入持仓和估值点，返回原币浮动损益与是否可核算。已结清的持仓不再要求提供市价。
func unrealizedAt(pos *Position, pt Point) (Decimal, bool) {
	if pos.Unknown || pos.Incomplete {
		return zero, false
	}
	if pos.Qty.cmp(zero) == 0 {
		return zero, true
	}
	price, err := Parse(pt.Prices[pos.Ref])
	if err != nil || price.cmp(zero) <= 0 {
		return zero, false
	}
	if pos.Side != "" {
		return pos.profit(pos.Qty, price, pos.Cost), true
	}
	return price.Mul(pos.Qty).Sub(pos.Cost), true
}

// breakdown 输入前后持仓、汇率截面、期间净收益和账户过滤器，返回原币损益按期末汇率分解的贡献。未知项进入待核对差额，不推定为汇兑收益。
func breakdown(prev, cur Projection, start, end Point, profit string, include func(string) bool) *Breakdown {
	if profit == "" {
		return nil
	}
	b := &Breakdown{}
	total, _ := Parse(profit)
	opening := map[string]Decimal{}
	for _, c := range prev.Cash {
		if include(c.Account) {
			opening[c.Currency] = opening[c.Currency].Add(c.Balance)
		}
	}
	for _, pos := range prev.Positions {
		if !include(pos.Account) || pos.Qty.cmp(zero) == 0 {
			continue
		}
		price, _ := Parse(start.Prices[pos.Ref])
		value := price.Mul(pos.Qty)
		if pos.Side != "" {
			value = pos.profit(pos.Qty, price, pos.Cost)
		}
		opening[pos.Currency] = opening[pos.Currency].Add(value)
	}
	// 汇率影响只计期初存量，不将期间实际换汇点差或跨范围划转强行分配给证券。
	for code, amount := range opening {
		if amount.cmp(zero) == 0 {
			continue
		}
		a, e1 := start.rate(code)
		z, e2 := end.rate(code)
		if e1 != nil || e2 != nil {
			b.Missing = append(b.Missing, code+" 汇率")
			continue
		}
		b.FX = b.FX.Add(amount.Mul(z.Sub(a)))
	}
	for key, pos := range cur.Positions {
		if !include(pos.Account) {
			continue
		}
		old := prev.Positions[key]
		if old == nil {
			old = &Position{}
		}
		f0, ok0 := unrealizedAt(old, start)
		f1, ok1 := unrealizedAt(pos, end)
		rate, err := end.rate(pos.Currency)
		if !ok0 || !ok1 || err != nil {
			b.Missing = append(b.Missing, pos.Ref+" 成本或汇率")
			continue
		}
		row := Attribution{Account: pos.Account, Ref: pos.Ref, Currency: pos.Currency, Industry: pos.Industry, Realized: pos.Realized.Sub(old.Realized).Mul(rate), Floating: f1.Sub(f0).Mul(rate), Dividend: pos.Dividends.Sub(old.Dividends).Mul(rate), Funding: pos.Funding.Sub(old.Funding).Mul(rate)}
		row.Net = row.Realized.Add(row.Floating).Add(row.Dividend).Add(row.Funding)
		b.Rows = append(b.Rows, row)
		total = total.Sub(row.Net)
	}
	for k, c := range cur.Cash {
		if !include(c.Account) {
			continue
		}
		old := prev.Cash[k]
		if old == nil {
			old = &Cash{}
		}
		rate, err := end.rate(c.Currency)
		if err != nil {
			b.Missing = append(b.Missing, c.Currency+" 现金折算")
			continue
		}
		b.Interest = b.Interest.Add(c.Interest.Sub(old.Interest).Mul(rate))
		b.Fees = b.Fees.Add(c.Fee.Sub(old.Fee).Mul(rate))
		b.Taxes = b.Taxes.Add(c.Tax.Sub(old.Tax).Mul(rate))
	}
	b.Residual = total.Sub(b.FX).Sub(b.Interest)
	slices.Sort(b.Missing)
	// 输入两条贡献，返回稳定排序，避免相同收益在多次刷新后互换。
	slices.SortStableFunc(b.Rows, func(a, c Attribution) int {
		if n := c.Net.cmp(a.Net); n != 0 {
			return n
		}
		return cmpLabel(a.Account+a.Ref, c.Account+c.Ref)
	})
	return b
}

// cmpLabel 输入两个标签，返回字典序比较值，无外部错误。
func cmpLabel(a, b string) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

// Cycle 只在从零建仓再完全结清时形成。涉及转仓或未知成本的轮次不计入胜率。
type Cycle struct {
	Start, End time.Time
	Profit     Decimal
}

// cycle 输入本次有效凭证，更新当前方向已结束的交易周期，无返回值。累计收益减去上次结清基线，部分卖出不切分周期。
func (p *Position) cycle(e Entry) {
	net := p.Realized.Add(p.Dividends).Add(p.Funding)
	if p.Qty.cmp(zero) > 0 && p.start.IsZero() {
		p.start = e.At
	}
	p.skip = p.skip || e.Kind == "transfer" || e.Kind == "opening" || p.Unknown
	if p.Qty.cmp(zero) == 0 {
		if !p.start.IsZero() && !p.skip && (e.Kind == "sell" || e.Kind == "close") {
			p.Cycles = append(p.Cycles, Cycle{p.start, e.At, net.Sub(p.baseline)})
		}
		p.start = time.Time{}
		p.skip = false
		p.baseline = net
	}
}
