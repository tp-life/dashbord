// 合约账本把逐仓和全仓、线性和反向合约分开核算。未提供风险档位时不推算强平价。
package domain

import (
	"errors"
	"time"
)

// contractAverage 无参数，返回当前正持仓的成交均价。调用方确保开仓计量和乘数为正，反向合约按倒数计量。
func (p *Position) contractAverage() Decimal {
	size := p.Qty.Mul(p.Multiplier)
	if p.Settlement == "inverse" {
		return size.div(p.Cost)
	}
	return p.Cost.div(size)
}

// exposure 输入成交张数和正价格，返回原结算资产计量额。零价不能用于反向合约。
func (p *Position) exposure(q, price Decimal) Decimal {
	size := q.Mul(p.Multiplier)
	if p.Settlement == "inverse" {
		return size.div(price)
	}
	return size.Mul(price)
}

// profit 输入平仓数量、正价格和分摊的开仓基础，返回该方向的原币盈亏，无额外错误。
func (p *Position) profit(q, price, basis Decimal) Decimal {
	result := p.exposure(q, price).Sub(basis)
	if (p.Side == "short") != (p.Settlement == "inverse") {
		return zero.Sub(result)
	}
	return result
}

// contract 输入合约凭证、结算现金、方向持仓、数量、成交价、金额和费用。返回参数缺失、模式冲突或超平错误。
func (p *Projection) contract(e Entry, c *Cash, pos *Position, q, price, amount, expense Decimal) error {
	if e.Side != "long" && e.Side != "short" {
		return errors.New("合约方向必须为多或空")
	}
	if e.Kind != "open" && pos.Qty.cmp(zero) == 0 {
		return errors.New("该方向未开仓")
	}
	if e.Kind == "open" {
		mult, err := Parse(e.Multiplier)
		if err != nil || mult.cmp(zero) <= 0 || e.Settlement != "linear" && e.Settlement != "inverse" || e.Mode != "net" && e.Mode != "hedge" || e.MarginMode != "cross" && e.MarginMode != "isolated" {
			return errors.New("请核对合约类型、乘数、仓位与保证金模式")
		}
		if pos.Qty.cmp(zero) > 0 && (pos.Multiplier.cmp(mult) != 0 || pos.Mode != e.Mode || pos.MarginMode != e.MarginMode || pos.Settlement != e.Settlement) {
			return errors.New("持仓期间不能更换合约规格")
		}
		for _, other := range p.Positions {
			if other.Account == e.Account && other.Ref == e.Ref && other.Currency == e.Currency && other.Side != "" && other.Side != e.Side && other.Qty.cmp(zero) > 0 && (e.Mode == "net" || other.Mode == "net" || other.Multiplier.cmp(mult) != 0 || other.Settlement != e.Settlement) {
				return errors.New("方向翻转请先平旧仓，双向持仓须保持相同规格")
			}
		}
		pos.Multiplier = mult
		pos.Settlement = e.Settlement
		pos.Mode = e.Mode
		pos.MarginMode = e.MarginMode
	}
	switch e.Kind {
	case "open", "close":
		if price.cmp(zero) <= 0 || q.cmp(zero) <= 0 {
			return errors.New("合约成交价与张数必须为正")
		}
		if e.Kind == "open" {
			pos.Qty = pos.Qty.Add(q)
			pos.Cost = pos.Cost.Add(pos.exposure(q, price))
			pos.Realized = pos.Realized.Sub(expense)
			pos.Margin = pos.Margin.Add(amount)
		} else {
			if q.cmp(pos.Qty) > 0 {
				return errors.New("平仓超过剩余张数")
			}
			basis := pos.Cost.Mul(q).div(pos.Qty)
			profit := pos.profit(q, price, basis)
			c.Balance = c.Balance.Add(profit)
			pos.Realized = pos.Realized.Add(profit.Sub(expense))
			pos.Margin = pos.Margin.Mul(pos.Qty.Sub(q)).div(pos.Qty)
			pos.Cost = pos.Cost.Sub(basis)
			pos.Qty = pos.Qty.Sub(q)
		}
	case "funding":
		c.Balance = c.Balance.Add(amount)
		c.Funding = c.Funding.Add(amount)
		pos.Funding = pos.Funding.Add(amount)
	case "margin":
		pos.Margin = pos.Margin.Add(amount)
		if pos.Margin.cmp(zero) < 0 {
			return errors.New("保证金不足")
		}
	case "leverage":
		if e.Leverage == "" {
			return errors.New("未指定杠杆")
		}
	case "risk":
		if e.Source == "" || price.cmp(zero) <= 0 {
			return errors.New("实际强平价需明确来源")
		}
		// 只录入同一份交易所风险快照。指数价和标记价必须为正，可用权益允许因负债为负。
		for _, raw := range []string{e.Latest, e.Mark, e.Index} {
			if raw != "" {
				if n, err := Parse(raw); err != nil || n.cmp(zero) <= 0 {
					return errors.New("最新价、标记价和指数价必须为正")
				}
			}
		}
		if _, err := Parse(e.Available); err != nil {
			return errors.New("可用权益格式无效")
		}
		pos.RiskSource = e.Source
		pos.RiskAt = e.At.Format(time.RFC3339Nano)
		pos.Latest = e.Latest
		pos.ContractMark = e.Mark
		pos.Index = e.Index
		pos.Available = e.Available
		pos.Liquidation = price.String()
		pos.Maintenance = e.Amount
	default:
		return errors.New("不支持该合约动作")
	}
	if e.Leverage != "" {
		v, err := Parse(e.Leverage)
		if err != nil || v.cmp(zero) <= 0 {
			return errors.New("杠杆必须为正")
		}
		pos.Leverage = v
	}
	if e.Kind != "risk" {
		// 后续仓位与资金费变动会使上一份强平及权益参数失效，原始快照保留在流水。
		pos.clearRisk()
	}
	return nil
}

// clearRisk 清除仓位当前展示的风险值。无参数、返回值和错误，原始对账单保留在凭证中供复核。
func (pos *Position) clearRisk() {
	pos.RiskSource = ""
	pos.RiskAt = ""
	pos.Latest = ""
	pos.ContractMark = ""
	pos.Index = ""
	pos.Available = ""
	pos.Liquidation = ""
	pos.Maintenance = ""
}
