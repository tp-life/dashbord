// 本文件根据不可变流水生成现金、持仓和成本分录。所有运算使用精确有理数，展示时才舍入。
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Decimal 是不可变金额值，零值代表精确的零，未知值通过独立状态表达。
type Decimal struct{ v *big.Rat }

var decimal = regexp.MustCompile("^-?[0-9]{1,24}([.][0-9]{1,18})?$")

// Parse 输入十进制文本，返回精确值。可选字段留空按零处理，超精度或指数格式拒绝。
func Parse(s string) (Decimal, error) {
	if s == "" {
		return Decimal{}, nil
	}
	if !decimal.MatchString(s) {
		return Decimal{}, errors.New("数值须为十进制，最多 24 位整数和 18 位小数")
	}
	r, _ := new(big.Rat).SetString(s)
	return Decimal{r}, nil
}

// rat 无参数，返回只读操作数。空指针映射至零，不会修改共享批次。
func (d Decimal) rat() *big.Rat {
	if d.v == nil {
		return new(big.Rat)
	}
	return d.v
}

// Add 输入增量，返回精确和，不修改原值，无错误。
func (d Decimal) Add(x Decimal) Decimal { return Decimal{new(big.Rat).Add(d.rat(), x.rat())} }

// Sub 输入减量，返回精确差，无错误。
func (d Decimal) Sub(x Decimal) Decimal { return Decimal{new(big.Rat).Sub(d.rat(), x.rat())} }

// Mul 输入系数，返回精确积，无错误。
func (d Decimal) Mul(x Decimal) Decimal { return Decimal{new(big.Rat).Mul(d.rat(), x.rat())} }

// div 输入经调用方验证非零的分母，返回精确商，零分母会触发内部不变量错误。
func (d Decimal) div(x Decimal) Decimal { return Decimal{new(big.Rat).Quo(d.rat(), x.rat())} }

// cmp 输入比较值，返回负、零、正表示小于、等于、大于，无错误。
func (d Decimal) cmp(x Decimal) int { return d.rat().Cmp(x.rat()) }

// String 无参数，返回最多十八位小数，五入时远离零，不回写分录。
func (d Decimal) String() string {
	s := strings.TrimRight(strings.TrimRight(d.rat().FloatString(18), "0"), ".")
	if s == "-0" {
		return "0"
	}
	return s
}

// MarshalJSON 无参数，返回十进制字符串编码与编码错误，避免浏览器浮点转换丢失精度。
func (d Decimal) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

var zero Decimal
var one = Decimal{big.NewRat(1, 1)}

// Lot 在划转时保留取得时间与成本，保证跨账户先进先出的历史顺序。
type Lot struct {
	At        time.Time
	Qty, Cost Decimal
	Unknown   bool
}

// CostPoint 保存当时的原始成交与变更后均价，价格空串用于非成交业务，冲销后由有效凭证重新构建。
type CostPoint struct {
	At                            time.Time
	ID, Kind, Average, Price, Qty string
}

// Position 按方向和结算币种单独核算。合约的 Cost 表示开仓计量基础，不能当成净资产。
type Position struct {
	Industry                                                                         string
	Cycles                                                                           []Cycle
	start                                                                            time.Time
	skip                                                                             bool
	baseline                                                                         Decimal
	Trace                                                                            []CostPoint
	Latest, ContractMark, Available, RiskSource, RiskAt                              string
	Account, Ref, Currency, Side, Mode, MarginMode, Settlement                       string
	Qty, Cost, Realized, Net, Fees, Dividends, Multiplier, Margin, Leverage, Funding Decimal
	BreakEven, ExitFee, MarkSource, MarkAt                                           string
	Average, Diluted, Mark, Unrealized, Index, Liquidation, Maintenance              string
	Unknown, Incomplete                                                              bool
	Lots                                                                             []Lot
}

// Cash 是同账户同币种的独立余额和归因项目，负余额只提示对账，不虚构入金。
type Cash struct {
	Interest                                 Decimal
	Account, Currency                        string
	Balance, Fee, Tax, Income, Funding, Flow Decimal
}

// Projection 为账本的临时计算结果，不参与同步。
type Projection struct {
	Cash      map[string]*Cash
	Positions map[string]*Position
	Warnings  []string
	Method    string
}

// cash 输入账户、币种，返回当前投影内可写的资金分录，首次访问从零开始，无外部错误。
func (p *Projection) cash(a, c string) *Cash {
	k := a + "/" + c
	if p.Cash[k] == nil {
		p.Cash[k] = &Cash{Account: a, Currency: c}
	}
	return p.Cash[k]
}

// position 输入账户和凭证，返回对应方向的持仓，缺失时创建空投影，不写库。
func (p *Projection) position(a string, e Entry) *Position {
	k := a + "/" + e.Ref + "/" + e.Currency + "/" + e.Side
	if p.Positions[k] == nil {
		p.Positions[k] = &Position{Account: a, Ref: e.Ref, Currency: e.Currency, Side: e.Side}
	}
	return p.Positions[k]
}

// add 输入带取得信息的批次，增加投入并按取得时点稳定排序，无返回值或外部错误。
func (p *Position) add(l Lot) {
	p.Lots = append(p.Lots, l)
	slices.SortStableFunc(p.Lots, compareLot)
	p.Qty = p.Qty.Add(l.Qty)
	p.Cost = p.Cost.Add(l.Cost)
	p.Net = p.Net.Add(l.Cost)
	p.Unknown = p.Unknown || l.Unknown
}

// compareLot 输入两个批次，返回取得时点顺序，无错误。
func compareLot(a, b Lot) int { return a.At.Compare(b.At) }

// release 输入合法的释放量和成本法，返回释放的各批次与成本。最后一笔直接取余，避免部分卖出累计舍入。
func (p *Position) release(q Decimal, method string) (out []Lot, cost Decimal, unknown bool) {
	left := q
	for i := range p.Lots {
		l := &p.Lots[i]
		take := left
		if method == "average" {
			take = l.Qty.Mul(q).div(p.Qty)
		} else if take.cmp(l.Qty) > 0 {
			take = l.Qty
		}
		part := l.Cost.Mul(take).div(l.Qty)
		out = append(out, Lot{l.At, take, part, l.Unknown})
		unknown = unknown || l.Unknown
		l.Qty = l.Qty.Sub(take)
		l.Cost = l.Cost.Sub(part)
		left = left.Sub(take)
		cost = cost.Add(part)
		if left.cmp(zero) == 0 {
			break
		}
	}
	p.Lots = slices.DeleteFunc(p.Lots, emptyLot)
	p.Qty = p.Qty.Sub(q)
	p.Unknown = false
	for _, l := range p.Lots {
		p.Unknown = p.Unknown || l.Unknown
	}
	if p.Qty.cmp(zero) == 0 {
		cost = p.Cost
		p.Net = zero
	}
	p.Cost = p.Cost.Sub(cost)
	return
}

// emptyLot 输入批次，返回是否已完全释放，无错误。
func emptyLot(l Lot) bool { return l.Qty.cmp(zero) == 0 }

// Replay 输入成本法，为空时使用已确认配置。返回可核对投影或首个阻断错误，禁止撤销后形成超卖。
func (l Ledger) Replay(method string) (Projection, error) {
	if method == "" {
		method = l.Method
		if method == "" {
			method = "average"
		}
	}
	p := Projection{Cash: map[string]*Cash{}, Positions: map[string]*Position{}, Method: method}
	if method != "average" && method != "fifo" {
		return p, errors.New("不支持的成本法")
	}
	opened := map[string]time.Time{}
	traded := map[string]bool{}
	// 全仓保证金共享账户权益。仅跟踪有交易所风险快照的仓位，避免逐笔扫描全部历史持仓。
	snapshots := map[string][]*Position{}
	for i, e := range l.Entries {
		for _, a := range []string{e.Account, e.To} {
			if a == "" {
				continue
			}
			if t, ok := opened[a]; ok {
				if (e.Kind == "opening" || e.Kind == "opening_cash") && (!e.At.Equal(t) || traded[a]) {
					return p, errors.New("期初与历史流水重叠，请跳过重叠或先冲销后重建")
				}
			} else {
				opened[a] = e.At
			}
			// 同秒真实成交不能被随后登记的期初截面重复覆盖，仅允许连续的期初分录。
			if e.Kind != "opening" && e.Kind != "opening_cash" {
				traded[a] = true
			}
		}
		if err := p.post(e); err != nil {
			return p, fmt.Errorf("有效流水第 %d 笔：%w", i+1, err)
		}
		if e.Kind == "risk" {
			pos := p.Positions[e.Account+"/"+e.Ref+"/"+e.Currency+"/"+e.Side]
			if pos != nil && pos.MarginMode == "cross" && !slices.Contains(snapshots[e.Account], pos) {
				snapshots[e.Account] = append(snapshots[e.Account], pos)
			}
		} else {
			// 其他合约的盈亏、入金及跨账户划拨均可能改变全仓权益。无法确认抵押币种相互独立时保守失效。
			for _, account := range []string{e.Account, e.To} {
				for _, pos := range snapshots[account] {
					pos.clearRisk()
				}
				delete(snapshots, account)
			}
		}
		// 只构建最终读模型的轨迹。历史估值的中间重放只需余额和数量，不生成重复图表数据。
		if !l.valuationOnly && e.Ref != "" {
			if pos := p.Positions[e.Account+"/"+e.Ref+"/"+e.Currency+"/"+e.Side]; pos != nil {
				pos.cycle(e)
			}
			if e.Kind == "transfer" {
				p.position(e.To, e).cycle(e)
			}
		}
		if !l.valuationOnly && e.Ref != "" && slices.Contains([]string{"buy", "sell", "opening", "rights", "transfer", "split", "open", "close"}, e.Kind) {
			p.position(e.Account, e).trace(e)
			if e.Kind == "transfer" {
				p.position(e.To, e).trace(e)
			}
		}
	}
	for _, v := range p.Positions {
		if v.Qty.cmp(zero) == 0 || v.Unknown {
			continue
		}
		if v.Side == "" {
			v.Average = v.Cost.div(v.Qty).String()
			v.Diluted = v.Net.div(v.Qty).String()
		} else {
			v.Average = v.contractAverage().String()
		}
	}
	for _, c := range p.Cash {
		if c.Balance.cmp(zero) < 0 {
			p.Warnings = append(p.Warnings, c.Account+" "+c.Currency+" 余额为负，请核对资金流水")
		}
	}
	slices.Sort(p.Warnings)
	return p, nil
}

// post 输入一张生效凭证，返回记账错误。分录只更改本次重建结果，任意失败由上层丢弃整个投影。
func (p *Projection) post(e Entry) error {
	var q, price, amount, fee, tax, rate Decimal
	for _, v := range []struct {
		s string
		d *Decimal
	}{{e.Qty, &q}, {e.Price, &price}, {e.Amount, &amount}, {e.Fee, &fee}, {e.Tax, &tax}, {e.FeeRate, &rate}} {
		n, err := Parse(v.s)
		if err != nil {
			return err
		}
		*v.d = n
	}
	if q.cmp(zero) < 0 || price.cmp(zero) < 0 || fee.cmp(zero) < 0 || tax.cmp(zero) < 0 || rate.cmp(zero) < 0 {
		return errors.New("数量、价格、费税及汇率不能为负")
	}
	if e.Kind != "funding" && e.Kind != "margin" && amount.cmp(zero) < 0 {
		return errors.New("请按业务方向填写正金额")
	}
	if strings.ContainsAny(e.Account+e.To+e.Ref+e.Side, "/\x00") {
		return errors.New("标识不能包含分隔符")
	}
	c := p.cash(e.Account, e.Currency)
	fc := e.FeeCurrency
	if fc == "" {
		fc = e.Currency
	}
	if !currency.MatchString(fc) {
		return errors.New("无效费用币种")
	}
	// 异币手续费只从实际扣费币种扣除一次。折入成本使用成交时点已确认的折算率。
	if fee.cmp(zero) > 0 {
		f := p.cash(e.Account, fc)
		f.Balance = f.Balance.Sub(fee)
		f.Fee = f.Fee.Add(fee)
		if fc != e.Currency {
			if rate.cmp(zero) == 0 {
				return errors.New("异币费用缺少实际折算率")
			}
			fee = fee.Mul(rate)
		}
	}
	c.Tax = c.Tax.Add(tax)
	c.Balance = c.Balance.Sub(tax)
	expense := fee.Add(tax)
	switch e.Kind {
	case "deposit", "withdraw", "opening_cash", "interest", "fx", "fee":
		if amount.cmp(zero) <= 0 {
			return errors.New("请输入正金额")
		}
		switch e.Kind {
		case "deposit", "opening_cash":
			c.Flow = c.Flow.Add(amount)
		case "withdraw":
			amount = zero.Sub(amount)
			c.Flow = c.Flow.Add(amount)
		case "interest":
			c.Interest = c.Interest.Add(amount)
			c.Income = c.Income.Add(amount)
		case "fee":
			c.Fee = c.Fee.Add(amount)
			amount = zero.Sub(amount)
		case "fx":
			if !currency.MatchString(e.Other) || e.Other == e.Currency || price.cmp(zero) <= 0 {
				return errors.New("换汇须指定另一币种与实际成交汇率")
			}
			other := p.cash(e.Account, e.Other)
			other.Balance = other.Balance.Add(amount.Mul(price))
			amount = zero.Sub(amount)
		}
		c.Balance = c.Balance.Add(amount)
		return nil
	case "transfer":
		if e.Ref == "" {
			if amount.cmp(zero) <= 0 {
				return errors.New("现金划转需指定金额")
			}
			dest := p.cash(e.To, e.Currency)
			dest.Balance = dest.Balance.Add(amount)
			dest.Flow = dest.Flow.Add(amount)
			c.Balance = c.Balance.Sub(amount)
			c.Flow = c.Flow.Sub(amount)
			return nil
		}
	}
	if strings.TrimSpace(e.Ref) == "" {
		return errors.New("缺少标的")
	}
	pos := p.position(e.Account, e)
	if e.Industry != "" {
		pos.Industry = e.Industry
	}
	pos.Fees = pos.Fees.Add(expense)
	if e.Side != "" {
		return p.contract(e, c, pos, q, price, amount, expense)
	}
	if slices.Contains([]string{"dividend", "rights", "split"}, e.Kind) && (!e.Confirmed || e.External == "" || e.Source == "") {
		return errors.New("请确认公司事件及来源编号")
	}
	gross := price.Mul(q)
	switch e.Kind {
	case "dividend":
		if amount.cmp(zero) <= 0 {
			return errors.New("缺少到账金额")
		}
		c.Balance = c.Balance.Add(amount)
		c.Income = c.Income.Add(amount)
		pos.Dividends = pos.Dividends.Add(amount.Sub(expense))
		if pos.Qty.cmp(zero) > 0 {
			pos.Net = pos.Net.Sub(amount.Sub(expense))
		}
	case "opening", "buy", "rights":
		if q.cmp(zero) <= 0 || e.Kind != "opening" && price.cmp(zero) <= 0 {
			return errors.New("请核对取得数量和价格")
		}
		if e.Kind != "opening" {
			c.Balance = c.Balance.Sub(gross)
		}
		pos.add(Lot{e.At, q, gross.Add(expense), e.Price == ""})
	case "split":
		if q.cmp(zero) <= 0 || pos.Qty.cmp(zero) <= 0 {
			return errors.New("拆合股需要持仓与正比例")
		}
		for i := range pos.Lots {
			pos.Lots[i].Qty = pos.Lots[i].Qty.Mul(q)
		}
		pos.Qty = pos.Qty.Mul(q)
	case "sell", "transfer":
		if q.cmp(zero) <= 0 || q.cmp(pos.Qty) > 0 {
			return errors.New("持仓不足，请检查缺失流水或后续依赖")
		}
		if e.Kind == "sell" && price.cmp(zero) <= 0 {
			return errors.New("卖出价格必须为正")
		}
		lots, basis, unknown := pos.release(q, p.Method)
		if e.Kind == "sell" {
			c.Balance = c.Balance.Add(gross)
			pos.Realized = pos.Realized.Add(gross.Sub(expense).Sub(basis))
			pos.Incomplete = pos.Incomplete || unknown
			if pos.Qty.cmp(zero) > 0 {
				pos.Net = pos.Net.Sub(gross.Sub(expense))
			}
		} else {
			dest := p.position(e.To, e)
			for _, l := range lots {
				dest.add(l)
			}
			if pos.Qty.cmp(zero) > 0 {
				pos.Net = pos.Net.Sub(basis)
			}
		}
	default:
		return errors.New("未知业务类型或缺少合约方向")
	}
	return nil
}

// trace 输入已成功入账的凭证，追加本次数量变化后的成本点，无返回值。转移、拆合与期初不冒充实际成交，清仓时中断成本线。
func (pos *Position) trace(e Entry) {
	pt := CostPoint{ID: e.ID, At: e.At, Qty: e.Qty, Kind: e.Kind}
	if slices.Contains([]string{"buy", "sell", "open", "close", "rights"}, e.Kind) {
		pt.Price = e.Price
	}
	if pos.Qty.cmp(zero) > 0 && !pos.Unknown {
		if pos.Side == "" {
			pt.Average = pos.Cost.div(pos.Qty).String()
		} else {
			pt.Average = pos.contractAverage().String()
		}
	}
	pos.Trace = append(pos.Trace, pt)
}
