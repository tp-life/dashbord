// 固定样本验证真实现金与成本不变量，测试不会连接交易服务。
package domain

import (
	"fmt"
	"testing"
	"time"
)

// trade 输入方向、数量、价格，返回同秒成交样本，无错误。
func trade(k, q, p string) Entry {
	return Entry{Account: "a", Ref: "us:TEST", Currency: "USD", Kind: k, Qty: q, Price: p, At: time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)}
}

// replay 输入测试上下文、成本法和有效记录，返回核算结果，异常终止当前测试。
func replay(t *testing.T, m string, es ...Entry) Projection {
	t.Helper()
	p, err := (Ledger{Entries: es}).Replay(m)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// TestCostAndFlow 输入测试上下文，核对两种成本法、最终清仓和精确尾差，失败由测试框架报告。
func TestCostAndFlow(t *testing.T) {
	es := []Entry{trade("buy", "100", "10"), trade("buy", "100", "20"), trade("sell", "100", "25")}
	for _, m := range []string{"average", "fifo"} {
		p := replay(t, m, es...)
		pos := p.Positions["a/us:TEST/USD/"]
		want := "1500/1000/5"
		if m == "fifo" {
			want = "2000/1500/5"
		}
		if fmt.Sprint(pos.Cost.String(), "/", pos.Realized.String(), "/", pos.Diluted) != want {
			t.Fatal(pos)
		}
		p = replay(t, m, append(es, trade("sell", "99.999999999999999999", "25"), trade("sell", "0.000000000000000001", "25"))...)
		pos = p.Positions["a/us:TEST/USD/"]
		// 同秒成交不会合并，清仓后成本线断开，防止下一次建仓沿用已结清的均价。
		if len(pos.Trace) != 5 || pos.Trace[0].Average != "10" || pos.Trace[1].Average != "15" || pos.Trace[4].Average != "" || pos.Trace[4].Price != "25" {
			t.Fatal(pos.Trace)
		}
		if pos.Realized.String() != "2000" || pos.Cost.String() != "0" || pos.Net.String() != "0" {
			t.Fatal(pos)
		}
	}
	if _, err := (Ledger{Entries: es[2:]}).Replay("fifo"); err == nil {
		t.Fatal("允许超卖")
	}
}

// TestEvents 输入测试上下文，核对未确认事件、拆合、异币费、划转和对账，无外部错误。
func TestEvents(t *testing.T) {
	x := trade("buy", "6", "10")
	x.Fee = "2"
	x.FeeCurrency = "HKD"
	x.FeeRate = "0.125"
	d := trade("dividend", "", "")
	d.Amount = "5"
	d.Tax = "1"
	d.External = "d"
	d.Source = "bill"
	if _, err := (Ledger{Entries: []Entry{x, d}}).Replay("fifo"); err == nil {
		t.Fatal("计入未确认派息")
	}
	d.Confirmed = true
	split := trade("split", "2", "")
	split.Confirmed = true
	split.External = "s"
	split.Source = "bill"
	tr := trade("transfer", "4", "")
	tr.To = "b"
	cash := trade("transfer", "", "")
	cash.Ref = ""
	cash.To = "b"
	cash.Amount = "3"
	p := replay(t, "average", x, d, split, tr, cash)
	a, b := p.Positions["a/us:TEST/USD/"], p.Positions["b/us:TEST/USD/"]
	if a.Qty.String() != "8" || b.Qty.String() != "4" || a.Cost.Add(b.Cost).String() != "60.25" || p.Cash["a/HKD"].Balance.String() != "-2" || p.Cash["a/USD"].Balance.Add(p.Cash["b/USD"].Balance).String() != "-56" || p.Cash["a/USD"].Flow.Add(p.Cash["b/USD"].Flow).String() != "0" {
		t.Fatal(p)
	}
}

// TestContractsAndValuation 输入测试上下文，验证线性、反向合约和资金费，禁止将名义本金计入资产或默认美元汇率。
func TestContractsAndValuation(t *testing.T) {
	x := trade("open", "2", "100")
	x.Mode = "net"
	x.MarginMode = "cross"
	x.Settlement = "linear"
	x.Multiplier = "1"
	x.Side = "long"
	x.Currency = "USDT"
	y := x
	y.Kind = "close"
	y.Qty = "1"
	y.Price = "200"
	z := x
	z.Kind = "funding"
	z.Amount = "-1"
	// 强平价来自交易所同一时点的记录，资金费入账后不得展示旧权益和旧强平价。
	risk := x
	risk.Kind, risk.Price, risk.Mark, risk.Index, risk.Source, risk.Available = "risk", "50", "120", "122", "交易所对账单", "-3"
	const key = "a/us:TEST/USDT/long"
	cash := trade("deposit", "", "")
	cash.Ref, cash.Currency, cash.Amount = "", "USDT", "200"
	if changed := replay(t, "average", x, risk, cash).Positions[key]; changed.RiskAt != "" || changed.Available != "" {
		t.Fatal("账户入金后沿用了旧全仓权益")
	}
	held := replay(t, "average", x, risk).Positions[key]
	if held == nil || held.ContractMark != "120" || held.RiskSource != risk.Source || held.Liquidation != "50" || held.Available != "-3" {
		t.Fatal(held)
	}
	if after := replay(t, "average", x, risk, z).Positions[key]; after.Liquidation != "" || after.RiskAt != "" || after.ContractMark != "" {
		t.Fatal(after)
	}
	p := replay(t, "average", x, y, z)
	if p.Cash["a/USDT"].Balance.String() != "99" {
		t.Fatal(p)
	}
	l := Ledger{Entries: []Entry{x, y, z}}
	pt := Point{At: x.At, Source: "fixture", Base: "USD", Prices: map[string]string{x.Ref: "200"}}
	vs, err := l.Analyze([]Point{pt}, nil, "USD")
	if err != nil || vs[0].Equity != "" || len(vs[0].Missing) == 0 {
		t.Fatal(vs, err)
	}
	pt.Rates = map[string]string{"USDT": "1"}
	vs, err = l.Analyze([]Point{pt}, nil, "USD")
	if err != nil || vs[0].Equity != "199" {
		t.Fatal(vs, err)
	}
	x.Settlement = "inverse"
	x.Currency = "BTC"
	y.Currency = "BTC"
	p = replay(t, "average", x, y)
	if p.Cash["a/BTC"].Balance.String() != "0.005" {
		t.Fatal(p)
	}
}

// TestAdjustedReturn 输入测试上下文，验证资金流剔除、基准差和最大回撤，错误由断言报告。
func TestAdjustedReturn(t *testing.T) {
	a := trade("opening", "10", "10")
	b := trade("deposit", "", "")
	b.Amount = "100"
	b.At = a.At.Add(24 * time.Hour)
	l := Ledger{Entries: []Entry{a, b}}
	var pts []Point
	for i, price := range []string{"10", "12", "10"} {
		pts = append(pts, Point{At: a.At.Add(time.Duration(i) * 24 * time.Hour), Base: "USD", Prices: map[string]string{a.Ref: price}, Source: "fixture", Benchmark: "Test", Index: "100"})
	}
	v, err := l.Analyze(pts, nil, "USD")
	if err != nil || v[1].Profit != "20" || v[1].Relative != "0.2" || v[2].Drawdown != "-0.090909090909090909" || DailyRisk(v).Sharpe == nil {
		t.Fatal(v, err)
	}
}

// TestMarks 输入测试上下文，核对估值时点和原币未实现损益，不允许旧截面替代新交易后的估值。断言失败即终止。
func TestMarks(t *testing.T) {
	e := trade("buy", "2", "10")
	p := replay(t, "average", e)
	pt := Point{At: e.At.Add(-time.Second), Prices: map[string]string{e.Ref: "12"}, Source: "fixture"}
	l := Ledger{Entries: []Entry{e}, Points: []Point{pt}}
	p.ApplyMarks(l)
	pos := p.Positions["a/us:TEST/USD/"]
	if pos.Mark != "" {
		t.Fatal("沿用了交易前估值")
	}
	l.Points[0].At = e.At
	p.ApplyMarks(l)
	if pos.Unrealized != "4" || pos.Mark != "12" {
		t.Fatal(pos)
	}
}

// TestMoneyWeighted 输入测试上下文，验证单年投资、途中新入金、撤资多次换向与不明确解。数值越界或错误宣称唯一解时失败。
func TestMoneyWeighted(t *testing.T) {
	a := trade("opening", "10", "10")
	b := trade("deposit", "", "")
	b.Amount = "100"
	b.At = a.At.Add(365 * 24 * time.Hour)
	l := Ledger{Entries: []Entry{a, b}}
	pts := []Point{{At: a.At, Base: "USD", Source: "样本", Prices: map[string]string{a.Ref: "10"}}, {At: b.At, Base: "USD", Source: "样本", Prices: map[string]string{a.Ref: "11"}, ExitFees: map[string]string{a.Ref: "2"}}}
	vs, err := l.Analyze(pts, nil, "USD")
	if err != nil {
		t.Fatal(err)
	}
	result := MoneyWeighted(vs)
	if result.Rate == nil || *result.Rate < 0.09999999 || *result.Rate > 0.10000001 {
		t.Fatal(result)
	}
	l.Points = pts
	p, err := l.Replay("")
	if err != nil {
		t.Fatal(err)
	}
	p.ApplyMarks(l)
	if pos := p.Positions["a/us:TEST/USD/"]; pos.BreakEven != "10.2" || pos.Unrealized != "10" {
		t.Fatal(pos)
	}
	vs[1].flows = []externalFlow{{a.At.Add(time.Hour), one}, {a.At.Add(2 * time.Hour), zero.Sub(one)}}
	if MoneyWeighted(vs).Rate != nil {
		t.Fatal("多次变号不应宣称唯一收益率")
	}
}

// TestPendingCompanyEvent 输入测试上下文，核对待核权益不计现金、重复禁止、原子确认及原始痕迹。失败由断言报告。
func TestPendingCompanyEvent(t *testing.T) {
	e := trade("dividend", "", "")
	e.Pending = true
	e.Source = "交割单"
	e.External = "D1"
	e.ID = "a1"
	e.Amount = "20"
	j := Journal{"a": {ID: "a", Actor: "本机", At: e.At, Account: &Account{ID: "a", Kind: "stock", Name: "账户"}, Entries: []Entry{e}}}
	l, err := j.Project("a")
	if err != nil || len(l.Pending) != 1 || len(l.Entries) != 0 {
		t.Fatal(l, err)
	}
	e.ID = "a2"
	e.Pending = false
	e.Confirmed = true
	b := Batch{ID: "b", Actor: "本机", At: e.At, Parents: []string{"a"}, Entries: []Entry{e}}
	j["b"] = b
	if _, err = j.Project("b"); err == nil {
		t.Fatal("待核与到账重复登记")
	}
	b.Reason = "核实到账"
	b.Reverse = []string{"a1"}
	j["b"] = b
	l, err = j.Project("b")
	if err != nil || len(l.Pending) != 0 || len(l.Entries) != 1 || len(l.History) != 2 {
		t.Fatal(l, err)
	}
	p, err := l.Replay("average")
	if err != nil || p.Cash["a/USD"].Balance.String() != "20" {
		t.Fatal(p, err)
	}
}
