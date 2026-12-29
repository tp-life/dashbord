// 用固定日期核对归因桥接、已结周期和单账户资金流，避免依赖当天的汇率。
package domain

import (
	"testing"
	"time"
)

// TestBridge 输入测试上下文，检查仓位部分出售与外币净资产变动。任何分量不守恒即失败。
func TestBridge(t *testing.T) {
	x := trade("buy", "10", "10")
	x.Industry = "消费"
	deposit := x
	deposit.Kind = "deposit"
	deposit.Amount = "200"
	deposit.Ref = ""
	y := trade("sell", "5", "12")
	y.At = y.At.Add(time.Hour)
	income := deposit
	income.Kind = "interest"
	income.At = y.At
	income.Amount = "1"
	l := Ledger{Entries: []Entry{deposit, x, y, income}}
	a := Point{At: x.At, Base: "CNY", Prices: map[string]string{x.Ref: "10"}, Rates: map[string]string{"USD": "7"}, Source: "账单"}
	b := Point{At: y.At, Base: "CNY", Prices: map[string]string{x.Ref: "14"}, Rates: map[string]string{"USD": "8"}, Source: "账单"}
	vs, err := l.Analyze([]Point{a, b}, nil, "CNY")
	if err != nil || len(vs) != 2 {
		t.Fatal(err)
	}
	br := vs[1].Attribution
	if vs[1].Profit != "448" || br == nil || len(br.Rows) != 1 || br.Rows[0].Net.String() != "240" || br.FX.String() != "200" || br.Interest.String() != "8" || br.Residual.cmp(zero) != 0 {
		t.Fatal(vs, br)
	}
	z := y
	z.At = z.At.Add(time.Minute)
	p := replay(t, "fifo", x, y, z).Positions["a/us:TEST/USD/"]
	if len(p.Cycles) != 1 || p.Cycles[0].Profit.String() != "20" {
		t.Fatal(p)
	}
	l.Points = []Point{a, b}
	if points, err := l.Range("CNY", "Pacific/Auckland", "2025-01-02", "2025-01-02"); err != nil || len(points) != 2 {
		t.Fatal(points, err)
	}
}

// TestTransferScope 输入测试上下文，检查转移既不创造收益也不抹掉单账户转出前的涨幅，失败终止。
func TestTransferScope(t *testing.T) {
	x := trade("opening", "10", "10")
	y := trade("transfer", "10", "")
	y.To = "b"
	y.At = y.At.Add(time.Hour)
	l := Ledger{Accounts: map[string]Account{"a": {ID: "a"}, "b": {ID: "b"}}, Entries: []Entry{x, y}}
	pts := []Point{{At: x.At, Base: "USD", Source: "对账", Prices: map[string]string{x.Ref: "10"}}, {At: y.At, Base: "USD", Source: "对账", Prices: map[string]string{x.Ref: "12"}}}
	for _, scope := range [][]string{nil, {"a"}, {"a", "a", "b"}} {
		vs, err := l.Analyze(pts, scope, "USD")
		if err != nil || vs[1].Profit != "20" {
			t.Fatal(err, vs)
		}
	}
}

// TestHedge 输入测试上下文，核对双向平仓与逐仓保证金边界，负保证金和超平应阻断。
func TestHedge(t *testing.T) {
	x := trade("open", "2", "100")
	x.Mode, x.MarginMode, x.Settlement, x.Multiplier, x.Side, x.Amount = "hedge", "isolated", "linear", "2", "long", "20"
	y := x
	y.Side = "short"
	close := y
	close.Kind = "close"
	close.Price = "90"
	close.Qty = "1"
	close.Amount = ""
	p := replay(t, "average", x, y, close)
	if p.Cash["a/USD"].Balance.String() != "20" || p.Positions["a/us:TEST/USD/short"].Margin.String() != "10" {
		t.Fatal(p)
	}
	m := x
	m.Kind = "margin"
	m.Amount = "-21"
	if _, err := (Ledger{Entries: []Entry{x, m}}).Replay(""); err == nil {
		t.Fatal("负保证金未阻断")
	}
}
