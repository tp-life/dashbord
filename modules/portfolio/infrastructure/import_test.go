// 进口样例只包含虚拟成交，按交割单与交易所常见列分别核对，不使用个人账单。
package infrastructure

import "testing"

// TestStatements 输入测试上下文，检查分列时钟、费用组成、原始行号与交易所时区。任一映射出错即失败。
func TestStatements(t *testing.T) {
	req := ImportRequest{Account: "a", Source: "样本", Zone: "Asia/Shanghai", Currency: "CNY", Data: []byte("成交日期,成交时间,操作,证券代码,成交数量,成交均价,佣金,过户费,印花税,成交编号\n20260102,09:31:00,买入,cn:sh600519,100,10,5,0.03,0,A1")}
	r, err := ParseImport(req)
	if err != nil || len(r.Issues) > 0 || len(r.Batch.Entries) != 1 {
		t.Fatal(err, r)
	}
	e := r.Batch.Entries[0]
	if e.Row != 2 || e.At.UTC().Hour() != 1 || e.Fee != "5.03" || e.Kind != "buy" {
		t.Fatal(e)
	}
	req.Currency = "USDT"
	req.Data = []byte("Date(UTC),Pair,Side,Price,Quantity,Trade ID\n2026-01-02 09:00:00,BNBUSDT,BUY,10,2,3")
	r, err = ParseImport(req)
	if err != nil || len(r.Issues) > 0 || r.Batch.Entries[0].At.UTC().Hour() != 9 || r.Batch.Entries[0].Kind != "buy" {
		t.Fatal(err, r)
	}
}
