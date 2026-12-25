package market

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

func TestParseRef(t *testing.T) {
	ok := map[string]Ref{
		"cn:SH600519":            {Raw: "cn:sh600519", Exchange: exCN, Kind: kindStock, Symbol: "sh600519"},
		"cn:sz399006":            {Raw: "cn:sz399006", Exchange: exCN, Kind: kindIndex, Symbol: "sz399006"},
		"hk:00700":               {Raw: "hk:00700", Exchange: exHK, Kind: kindStock, Symbol: "hk00700"},
		"hk:hsi":                 {Raw: "hk:HSI", Exchange: exHK, Kind: kindIndex, Symbol: "hkHSI"},
		"us:aapl":                {Raw: "us:AAPL", Exchange: exUS, Kind: kindStock, Symbol: "usAAPL"},
		"us:brk.b":               {Raw: "us:BRK.B", Exchange: exUS, Kind: kindStock, Symbol: "usBRK.B"},
		"us:.ixic":               {Raw: "us:.IXIC", Exchange: exUS, Kind: kindIndex, Symbol: "us.IXIC"},
		"bn:spot:btcusdt":        {Raw: "bn:spot:BTCUSDT", Exchange: exBN, Kind: kindSpot, Symbol: "BTCUSDT"},
		"okx:perp:BTC-USDT-SWAP": {Raw: "okx:perp:BTC-USDT-SWAP", Exchange: exOKX, Kind: kindPerp, Symbol: "BTC-USDT-SWAP"},
		" okx:spot:eth-usdt ":    {Raw: "okx:spot:ETH-USDT", Exchange: exOKX, Kind: kindSpot, Symbol: "ETH-USDT"},
	}
	for in, want := range ok {
		got, err := ParseRef(in)
		if err != nil || got != want {
			t.Errorf("ParseRef(%q) = %+v, %v; want %+v", in, got, err, want)
		}
	}
	for _, in := range []string{"", "cn:600519", "cn:sh60051", "hk:700", "hk:007000", "us:", "us:AAPL.OQ.X", "bn:spot:BTC/USDT", "okx:perp:BTC-USDT", "okx:spot:BTC-USDT-SWAP", "bn:futures:BTCUSDT", "cn:sh600519:x"} {
		if _, err := ParseRef(in); err == nil {
			t.Errorf("ParseRef(%q) should fail", in)
		}
	}
}

func TestOKXEquivalent(t *testing.T) {
	r, _ := ParseRef("bn:perp:ETHUSDC")
	o, ok := r.okxEquivalent()
	if !ok || o.Raw != "okx:perp:ETH-USDC-SWAP" {
		t.Fatalf("got %+v %v", o, ok)
	}
	if b, q := splitBinance("FDUSDUSDT"); b != "FDUSD" || q != "USDT" {
		t.Fatalf("split FDUSDUSDT = %s %s", b, q)
	}
}

func TestParseTencentQuote(t *testing.T) {
	line := `v_sh600519="1~贵州茅台~600519~1483.31~1481.06~1470.58~24722~14075~10639~1483.30~1~1483.21~1~1483.08~10~1483.01~1~1483.00~17~1484.00~12~1484.19~9~1484.21~1~1484.36~1~1484.50~6~~20261202130421~2.25~0.15~1494.74~1462.00~1483.31/24722/3650546117~24722~365055~0.20~22.57~~1494.74~1462.00~2.21~18542.59~18542.59~6.84~1629.17~1332.95~1.16~1~1476.61~21.57~22.52~~~-0.07~365054.6117~0.0000~0~   A~GP-A~9.94~0.57~3.51~30.29~26.74~1539.98~1151.01~2.82~2.55~14.14~1250081601~1250081601~1.69~7.97~1250081601~~~7.17~-0.28~~CNY~0~___D__F__N~1485.00~-10~"`
	q, ok := parseTencentQuote(line)
	if !ok {
		t.Fatal("not parsed")
	}
	if q.Ref != "cn:sh600519" || q.Name != "贵州茅台" || q.Kind != kindStock || q.Price != 1483.31 || q.PrevClose != 1481.06 ||
		q.ChangePct != 0.15 || q.Amount != 3650546117 || q.PE != 22.57 || q.LimitUp != 1629.17 || q.MarketCap != 18542.59e8 {
		t.Fatalf("unexpected quote %+v", q)
	}
	if want := time.Date(2026, 12, 2, 13, 4, 21, 0, shanghai); !q.Time.Equal(want) {
		t.Fatalf("time %v", q.Time)
	}
	if _, ok := parseTencentQuote(`v_pv_none_match="1";`); ok {
		t.Fatal("garbage parsed")
	}

	hkLine := `v_hk00700="100~腾讯控股~00700~343.000~350.000~347.200~19214254.0~0~0~343.000~0~0~0~0~0~0~0~0~0~343.000~0~0~0~0~0~0~0~0~0~19214254.0~2026/12/02 15:12:54~-7.000~-2.00~351.400~339.000~343.000~19214254.0~6596253447.488~0~12.53~~0~0~3.54~31187.7718~31187.7718~TENCENT~1.55~633.700~333.000~0.80~18.50~0~0~0~0~0~11.34~2.21~0.21~100~-42.23~1.66~GP~19.38~10.24~-7.99~-14.59~-21.76~9092644829.00~9092644829.00~11.30~5.315~343.300~-36.62~HKD~1~30";`
	hkq, ok := parseTencentQuote(hkLine)
	if !ok || hkq.Ref != "hk:00700" || hkq.Exchange != exHK || hkq.Kind != kindStock || hkq.Price != 343 || hkq.Turnover != 0.21 || hkq.PE != 12.53 || hkq.Amount != 6596253447.488 {
		t.Fatalf("unexpected hk quote %+v (ok=%v)", hkq, ok)
	}

	usLine := `v_usAAPL="200~苹果~AAPL.OQ~351.19~354.00~350.99~38480745~0~0~351.60~200~0~0~0~0~0~0~0~0~351.64~440~0~0~0~0~0~0~0~0~~2026-12-01 16:00:01~-2.81~-0.79~351.72~348.45~USD~38480745~13499968488~0.26~39.11~~39.11~~0.92~51003.71309~51035.56997~Apple Inc.~8.98~360.83~242.57~-240~45.53~0.30~51035.56997~29.63~0.60~GP~142.26~34.61~-0.45~3.89~9.85~14532182000~14523110878~0.80~39.11~1.07~350.82~~~~~";`
	usq, ok := parseTencentQuote(usLine)
	if !ok || usq.Ref != "us:AAPL" || usq.Exchange != exUS || usq.Kind != kindStock || usq.Price != 351.19 || usq.Turnover != 0.26 || usq.PE != 39.11 || usq.fullCode != "AAPL.OQ" {
		t.Fatalf("unexpected us quote %+v (ok=%v)", usq, ok)
	}
	if code, tag := splitUSSuffix("brk.b.n"); code != "BRK.B" || tag != "纽交所" {
		t.Fatalf("splitUSSuffix = %s %s", code, tag)
	}
}

func TestCleanName(t *testing.T) {
	if got := cleanName("五 粮 液"); got != "五粮液" {
		t.Fatalf("got %q", got)
	}
	if got := cleanName("万　科Ａ"); got != "万科Ａ" {
		t.Fatalf("got %q", got)
	}
}

func TestSessionStatus(t *testing.T) {
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, shanghai) }
	today := at(2, 10, 0)
	cases := []struct {
		now   time.Time
		quote time.Time
		want  string
	}{
		{at(2, 9, 0), time.Time{}, statusPre},
		{at(2, 9, 20), time.Time{}, statusAuction},
		{at(2, 10, 0), today, statusOpen},
		{at(2, 12, 0), today, statusLunch},
		{at(2, 14, 59), today, statusOpen},
		{at(2, 15, 1), today, statusClosed},
		{at(2, 10, 0), at(1, 15, 0), statusHoliday}, // no quote today after the open
		{at(5, 10, 0), time.Time{}, statusHoliday},  // Saturday
	}
	for _, c := range cases {
		if got := sessionStatus(c.now, c.quote); got != c.want {
			t.Errorf("sessionStatus(%v) = %s, want %s", c.now, got, c.want)
		}
	}
	if got := hkSessionStatus(at(2, 11, 50), today); got != statusOpen {
		t.Errorf("hk 11:50 = %s, want open", got)
	}
	if got := hkSessionStatus(at(2, 12, 30), today); got != statusLunch {
		t.Errorf("hk 12:30 = %s, want lunch", got)
	}
	if got := hkSessionStatus(at(2, 15, 30), today); got != statusOpen {
		t.Errorf("hk 15:30 = %s, want open", got)
	}
	nyAt := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, newYork) }
	if got := usSessionStatus(nyAt(2, 8, 0), time.Time{}); got != statusPre {
		t.Errorf("us 08:00 ET = %s, want pre", got)
	}
	if got := usSessionStatus(nyAt(2, 10, 0), nyAt(2, 9, 55)); got != statusOpen {
		t.Errorf("us 10:00 ET = %s, want open", got)
	}
	if got := usSessionStatus(nyAt(2, 16, 5), nyAt(2, 16, 0)); got != statusPost {
		t.Errorf("us 16:05 ET = %s, want post", got)
	}
	if got := usSessionStatus(nyAt(2, 20, 5), nyAt(2, 16, 0)); got != statusClosed {
		t.Errorf("us 20:05 ET = %s, want closed", got)
	}
}

func TestCacheStaleOnError(t *testing.T) {
	c := newCache()
	v, _, stale, err := c.get("k", time.Hour, func() (any, error) { return 1, nil })
	if v != 1 || stale || err != nil {
		t.Fatal(v, stale, err)
	}
	v, _, stale, err = c.get("k", 0, func() (any, error) { return nil, errors.New("down") })
	if v != 1 || !stale || err == nil {
		t.Fatalf("want stale 1, got %v %v %v", v, stale, err)
	}
	if v, _, _, err := c.get("other", 0, func() (any, error) { return nil, errors.New("down") }); v != nil || err == nil {
		t.Fatal("want error without value")
	}
}

func TestDownsample(t *testing.T) {
	in := make([]float64, 241)
	for i := range in {
		in[i] = float64(i)
	}
	out := downsample(in, 60)
	if len(out) != 60 || out[0] != 0 || out[59] != 240 {
		t.Fatalf("got %d points, ends %v %v", len(out), out[0], out[len(out)-1])
	}
}

func TestParseTencentBook(t *testing.T) {
	f := make([]string, 50)
	for i := range f {
		f[i] = "0"
	}
	f[7], f[8] = "200", "100"
	f[9], f[10] = "10.01", "5" // 买1
	f[11], f[12] = "10.00", "7"
	f[19], f[20] = "10.02", "3" // 卖1
	line := `v_sh600000="` + strings.Join(f, "~") + `";`
	b, ok := parseTencentBook(line)
	if !ok {
		t.Fatal("not parsed")
	}
	if len(b.Bids) != 2 || b.Bids[0].P != 10.01 || b.Bids[1].V != 7 {
		t.Fatalf("bids = %+v", b.Bids)
	}
	if len(b.Asks) != 1 || b.Asks[0].P != 10.02 || b.Asks[0].V != 3 {
		t.Fatalf("asks = %+v", b.Asks)
	}
	if b.Outer != 200 || b.Inner != 100 {
		t.Fatalf("outer/inner = %v/%v", b.Outer, b.Inner)
	}
}

func TestEmRef(t *testing.T) {
	cases := map[string]string{"1/600519": "cn:sh600519", "0/000858": "cn:sz000858", "0/830799": "cn:bj830799", "0/920001": "cn:bj920001", "0/300750": "cn:sz300750"}
	for in, want := range cases {
		m := 0
		if in[0] == '1' {
			m = 1
		}
		if got := emRef(m, in[2:]); got != want {
			t.Errorf("emRef(%s) = %s, want %s", in, got, want)
		}
	}
	if emSecID("sh600519") != "1.600519" || emSecID("sz000001") != "0.000001" {
		t.Error("emSecID")
	}
}

func TestAlertHit(t *testing.T) {
	q := Quote{Kind: kindPerp, Price: 100, ChangePct: -5.5, FundingRate: 0.0012}
	cases := []struct {
		kind  string
		value float64
		want  bool
	}{
		{AlertPriceAbove, 99, true},
		{AlertPriceAbove, 101, false},
		{AlertPriceBelow, 100, true},
		{AlertPriceBelow, 99.9, false},
		{AlertPctAbove, 5, true},
		{AlertPctAbove, 6, false},
		{AlertPctUp, 5, false},
		{AlertPctDown, 5, true},
		{AlertPctDown, 6, false},
		{AlertFunding, 0.1, true},
		{AlertFunding, 0.2, false},
	}
	for _, c := range cases {
		if got, _ := alertHit(MarketAlert{Kind: c.kind, Value: c.value}, q); got != c.want {
			t.Errorf("%s %v: got %v", c.kind, c.value, got)
		}
	}
	qUp := Quote{Kind: kindStock, Price: 100, ChangePct: 6.2}
	if got, _ := alertHit(MarketAlert{Kind: AlertPctUp, Value: 5}, qUp); !got {
		t.Error("pct_up 5 should fire at +6.2%")
	}
	if got, _ := alertHit(MarketAlert{Kind: AlertPctDown, Value: 5}, qUp); got {
		t.Error("pct_down 5 should not fire at +6.2%")
	}
	q.Kind = kindSpot
	if got, _ := alertHit(MarketAlert{Kind: AlertFunding, Value: 0.01}, q); got {
		t.Error("funding alert fired on spot")
	}
}

func TestHostBreaker(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	b := newHostBreaker(2, 5*time.Minute)
	b.now = func() time.Time { return now }

	if !b.allow("push2.eastmoney.com") {
		t.Fatal("should allow initially")
	}
	b.recordFail("push2.eastmoney.com")
	if !b.allow("push2.eastmoney.com") {
		t.Fatal("should still allow after 1 fail")
	}
	b.recordFail("push2.eastmoney.com")
	if b.allow("push2.eastmoney.com") {
		t.Fatal("should trip after 2 fails")
	}
	if !b.allow("other.example.com") {
		t.Fatal("other host should stay open")
	}
	now = now.Add(6 * time.Minute)
	if !b.allow("push2.eastmoney.com") {
		t.Fatal("should allow half-open probe after cooldown")
	}
	b.recordFail("push2.eastmoney.com")
	if b.allow("push2.eastmoney.com") {
		t.Fatal("half-open failure should re-trip immediately")
	}
	now = now.Add(6 * time.Minute)
	if !b.allow("push2.eastmoney.com") {
		t.Fatal("should allow after second cooldown")
	}
	b.recordOK("push2.eastmoney.com")
	b.recordFail("push2.eastmoney.com")
	if !b.allow("push2.eastmoney.com") {
		t.Fatal("recordOK should reset fail count")
	}
}

func TestParseQQFlow(t *testing.T) {
	raw := []byte(`{"code":0,"msg":"ok","data":{
		"todayFundFlow":{"mainNetIn":"-162380646","superFlow":"633556260","bigFlow":"-795936906","normalFlow":"162429678","smallFlow":"-49032"},
		"todayFundTrend":{"minList":[{"time":"202612020930","MainNetInflow":"-10267886"},{"time":"202612021500","MainNetInflow":"-162380646"}]},
		"historyFundFlow":{"oneDayKlineList":[{"date":"2026-12-01","mainNetIn":"-254967914"},{"date":"2026-12-02","mainNetIn":"-162380646"}]}
	}}`)
	f, err := parseQQFlow("sh600519", raw)
	if err != nil {
		t.Fatal(err)
	}
	if f.Source != "tencent" || f.Day != "2026-12-02" || f.Today.Main != -162380646 || f.Today.Huge != 633556260 || f.Today.Small != -49032 {
		t.Fatalf("unexpected flow %+v", f)
	}
	if len(f.Minute) != 2 || len(f.Daily) != 2 || f.Daily[0].Main != -254967914 {
		t.Fatalf("unexpected series minute=%d daily=%+v", len(f.Minute), f.Daily)
	}
}

func TestParseQQBoardRankAndNews(t *testing.T) {
	raw := []byte(`{"code":0,"msg":"ok","data":{"rank_list":[
		{"code":"pt01801750","name":"计算机","zdf":"3.83","lzg":{"code":"sz300366","name":"创意信息","zdf":"20.03"}}
	]}}`)
	bs, err := parseQQBoardRank(raw)
	if err != nil || len(bs) != 1 || bs[0].Code != "pt01801750" || bs[0].ChangePct != 3.83 || bs[0].Leader != "创意信息" || bs[0].LeaderPct != 20.03 {
		t.Fatalf("boards = %+v, err = %v", bs, err)
	}
	nraw := []byte(`{"code":0,"data":{"data":[
		{"title":"<b>茅台</b>快讯","url":"http://gu.qq.com/a","time":"2026-12-02 15:31:56","src":"财联社","summary":"摘要内容"}
	]}}`)
	ns, err := parseQQNews(nraw)
	if err != nil || len(ns) != 1 || ns[0].Title != "茅台快讯" || ns[0].URL != "https://gu.qq.com/a" || ns[0].Time != "2026-12-02 15:31" {
		t.Fatalf("news = %+v, err = %v", ns, err)
	}
}

func TestAggregateBreadth(t *testing.T) {
	rows := []qqRankRow{
		{Code: "sh600519", Name: "贵州茅台", Zxj: "1480", Zdf: "0.05", StockType: "GP-A"},
		{Code: "sh600001", Name: "主板涨停", Zxj: "11", Zdf: "10.00", StockType: "GP-A"},
		{Code: "sz000002", Name: "ST涨停", Zxj: "5", Zdf: "5.00", StockType: "GP-A"},
		{Code: "sz300663", Name: "ST科蓝", Zxj: "6.38", Zdf: "-19.95", StockType: "GP-A-CYB"},
		{Code: "sh688845", Name: "N傲拓", Zxj: "73.47", Zdf: "304.13", StockType: "GP-A-KCB"},
		{Code: "bj830799", Name: "北交涨停", Zxj: "20", Zdf: "29.95", StockType: "GP-A-BJ"},
		{Code: "sz000001", Name: "平盘", Zxj: "12", Zdf: "0.00", StockType: "GP-A"},
		{Code: "sz000003", Name: "微跌", Zxj: "9", Zdf: "-1.50", StockType: "GP-A"},
		{Code: "sz000004", Name: "停牌", Zxj: "0", Zdf: "0", StockType: "GP-A"},
	}
	b := aggregateBreadth(rows)
	if b.LimitUp != 3 || b.LimitDown != 1 || b.Flat != 1 || b.Up != 5 || b.Down != 2 {
		t.Fatalf("breadth = %+v", b)
	}
	if b.Buckets[10] != 1 || b.Buckets[1] != 1 || b.Buckets[-2] != 1 {
		t.Fatalf("buckets = %+v", b.Buckets)
	}
}

func TestParseSinaAndCNInfo(t *testing.T) {
	flowRaw := []byte(`[
		{"opendate":"2026-12-02","r0_net":"100","r1_net":"50","r2_net":"-20","r3_net":"-30"},
		{"opendate":"2026-12-01","r0_net":"10","r1_net":"20","r2_net":"0","r3_net":"0"}
	]`)
	f, err := parseSinaFlow("sh600519", flowRaw)
	if err != nil || f.Source != "sina" || f.Day != "2026-12-02" || f.Today.Main != 150 || len(f.Daily) != 2 || f.Daily[0].Main != 30 {
		t.Fatalf("sina flow = %+v, err = %v", f, err)
	}

	bRaw := []byte(`var S_Finance_bankuai_sinaindustry = {"new_blhy":"new_blhy,玻璃行业,19,13.3,0.3,2.31,541604,9670049,sh603601,3.78,7.42,0.27,再升科技"}`)
	bs, err := parseSinaBoards(bRaw)
	if err != nil || len(bs) != 1 || bs[0].Code != "sina:new_blhy" || bs[0].Name != "玻璃行业" || bs[0].Leader != "再升科技" {
		t.Fatalf("sina boards = %+v, err = %v", bs, err)
	}

	kRaw := []byte(`[
		{"day":"2026-11-30","open":"10","high":"12","low":"9","close":"11","volume":"1000"},
		{"day":"2026-12-01","open":"11","high":"13","low":"10","close":"12.5","volume":"2000"}
	]`)
	bars, err := parseSinaKline(kRaw, false)
	if err != nil || len(bars) != 2 || bars[0].Volume != 10 {
		t.Fatalf("sina kline = %+v, err = %v", bars, err)
	}
	wk := aggregateCandles(bars, "1w")
	if len(wk) != 1 || wk[0].Open != 10 || wk[0].Close != 12.5 || wk[0].High != 13 || wk[0].Low != 9 || wk[0].Volume != 30 {
		t.Fatalf("weekly = %+v", wk)
	}

	ciRaw := []byte(`{"announcements":[{"announcementTitle":"董事会决议公告","announcementTime":1795795200000,"adjunctUrl":"finalpage/2026-11-28/1225692814.PDF","adjunctType":"PDF"}]}`)
	anns, err := parseCNInfoNotices(ciRaw)
	if err != nil || len(anns) != 1 || anns[0].URL != "https://static.cninfo.com.cn/finalpage/2026-11-28/1225692814.PDF" || len(anns[0].Tags) != 1 {
		t.Fatalf("cninfo = %+v, err = %v", anns, err)
	}

	for _, okCode := range []string{"BK1277", "pt01801750", "pt02GN2218", "sina:new_blhy", "sina:gn_hwqc"} {
		if !boardCodeRe.MatchString(okCode) {
			t.Errorf("boardCodeRe should match %q", okCode)
		}
	}
	for _, badCode := range []string{"", "../etc", "BK12", "pt", "sina:"} {
		if boardCodeRe.MatchString(badCode) {
			t.Errorf("boardCodeRe should reject %q", badCode)
		}
	}
}

func TestNormalizeNotePeriod(t *testing.T) {
	eq, _ := ParseRef("cn:sh600519")
	cr, _ := ParseRef("bn:spot:BTCUSDT")
	if got := normalizeNotePeriod("1d", eq); got != "1d" {
		t.Fatalf("eq 1d = %q", got)
	}
	if got := normalizeNotePeriod("1h", eq); got != "intraday" {
		t.Fatalf("eq 1h = %q, want intraday", got)
	}
	if got := normalizeNotePeriod("1h", cr); got != "1h" {
		t.Fatalf("cr 1h = %q", got)
	}
	if got := normalizeNotePeriod("bad", cr); got != "intraday" {
		t.Fatalf("cr bad = %q, want intraday", got)
	}
}

func TestCacheSessionTagAndWallClock(t *testing.T) {
	c := newCache()
	now := time.Date(2026, 12, 13, 15, 5, 0, 0, shanghai)
	c.now = func() time.Time { return now }

	calls := 0
	fetch := func() (any, error) {
		calls++
		return calls, nil
	}

	// Cached under yesterday's closed tag with a 10m TTL.
	tag1 := sessionTag(now, exCN, statusClosed)
	v, _, stale, err := c.getTag("overview:cn", tag1, 10*time.Minute, fetch)
	if err != nil || stale || v != 1 || calls != 1 {
		t.Fatalf("first fetch: v=%v stale=%v err=%v calls=%d", v, stale, err, calls)
	}

	// Same tag within TTL hits cache.
	now = now.Add(2 * time.Minute)
	v, _, _, _ = c.getTag("overview:cn", tag1, 10*time.Minute, fetch)
	if v != 1 || calls != 1 {
		t.Fatalf("same tag should hit cache: v=%v calls=%d", v, calls)
	}

	// Crossing midnight changes sessionTag -> immediate refresh even if wall clock moved only 1m.
	now = time.Date(2026, 12, 14, 0, 1, 0, 0, shanghai)
	tag2 := sessionTag(now, exCN, statusPre)
	v, _, stale, err = c.getTag("overview:cn", tag2, 10*time.Minute, fetch)
	if err != nil || stale || v != 2 || calls != 2 {
		t.Fatalf("day rollover should refresh immediately: v=%v stale=%v err=%v calls=%d", v, stale, err, calls)
	}

	// Session phase change (pre -> open) within same day & TTL also refreshes immediately.
	now = time.Date(2026, 12, 14, 9, 30, 0, 0, shanghai)
	tag3 := sessionTag(now, exCN, statusOpen)
	v, _, _, _ = c.getTag("overview:cn", tag3, 10*time.Minute, fetch)
	if v != 3 || calls != 3 {
		t.Fatalf("session transition should refresh immediately: v=%v calls=%d", v, calls)
	}

	// elapsedSince handles wall-clock forward jump across system sleep.
	beforeSleep := time.Now()
	afterSleep := beforeSleep.Round(0).Add(9 * time.Hour)
	if got := elapsedSince(beforeSleep, afterSleep); got < 8*time.Hour {
		t.Fatalf("elapsedSince across sleep = %v, want >= 8h", got)
	}
}

func TestCNClientRetryAndPrimaryBreakerReset(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			// Simulate a stale keep-alive socket reset on first attempt.
			hj, ok := w.(http.Hijacker)
			if !ok {
				http.Error(w, "no hijack", http.StatusInternalServerError)
				return
			}
			conn, _, err := hj.Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	c := newCNClient()
	body, err := c.get(context.Background(), srv.URL, false)
	if err != nil || string(body) != "ok" {
		t.Fatalf("expected transparent retry after dead socket, got body=%q err=%v", body, err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}

	// Primary breaker resets cleanly on manual refresh.
	host := hostOf(srv.URL)
	c.primaryBreaker().recordFail(host)
	c.primaryBreaker().recordFail(host)
	c.primaryBreaker().recordFail(host)
	if c.primaryBreaker().allow(host) {
		t.Fatal("primary breaker should be open after 3 consecutive fails")
	}
	c.resetPrimaryBreakers()
	if !c.primaryBreaker().allow(host) {
		t.Fatal("resetPrimaryBreakers should immediately re-allow host")
	}
}

func TestFreshQuotesAndNoStoreHeader(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		price := "3200.00"
		if n >= 2 {
			price = "3300.00"
		}
		f := make([]string, 62)
		f[1], f[2], f[3], f[4], f[5] = "上证指数", "000001", price, "3190.00", "3195.00"
		f[30], f[31], f[32], f[61] = "20261214100000", "10.00", "0.31", "ZS"
		_, _ = w.Write([]byte(`v_sh000001="` + strings.Join(f, "~") + `";`))
	}))
	defer srv.Close()

	origURL := tencentQuoteURL
	tencentQuoteURL = srv.URL + "/q="
	defer func() { tencentQuoteURL = origURL }()

	m := New(nil, nil)
	r := chi.NewRouter()
	m.Mount(r)

	req1 := httptest.NewRequest(http.MethodGet, "/market/quotes?refs=cn:sh000001", nil)
	rec1 := httptest.NewRecorder()
	r.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("status = %d", rec1.Code)
	}
	if cc := rec1.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	if !strings.Contains(rec1.Body.String(), "3200") {
		t.Fatalf("first body = %s", rec1.Body.String())
	}

	// Within quoteTTL, normal request hits cache (still 3200).
	req2 := httptest.NewRequest(http.MethodGet, "/market/quotes?refs=cn:sh000001", nil)
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	if hits.Load() != 1 || !strings.Contains(rec2.Body.String(), "3200") {
		t.Fatalf("cached request: hits=%d body=%s", hits.Load(), rec2.Body.String())
	}

	// Manual fresh=1 bypasses cache and fetches latest 3300 immediately.
	req3 := httptest.NewRequest(http.MethodGet, "/market/quotes?refs=cn:sh000001&fresh=1", nil)
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	if hits.Load() != 2 || !strings.Contains(rec3.Body.String(), "3300") {
		t.Fatalf("fresh request: hits=%d body=%s", hits.Load(), rec3.Body.String())
	}
}

func TestLiveCNProviders(t *testing.T) {
	if os.Getenv("MARKET_LIVE") != "1" {
		t.Skip("set MARKET_LIVE=1 to run live network smoke tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c := &cnClient{http: &http.Client{Timeout: 10 * time.Second}, breaker: newHostBreaker(2, 5*time.Minute)}

	f, err := c.flow(ctx, "sh600519")
	if err != nil || f.Source != "tencent" || len(f.Minute) < 10 || len(f.Daily) < 5 {
		t.Fatalf("flow: src=%s min=%d daily=%d err=%v", f.Source, len(f.Minute), len(f.Daily), err)
	}
	t.Logf("flow OK: src=%s day=%s main=%.0f min=%d daily=%d", f.Source, f.Day, f.Today.Main, len(f.Minute), len(f.Daily))

	ind, src, err := c.topBoards(ctx, "2", false, 60)
	if err != nil || len(ind) < 20 {
		t.Fatalf("industries: src=%s len=%d err=%v", src, len(ind), err)
	}
	t.Logf("industries OK: src=%s len=%d top=%s(%+.2f%%)", src, len(ind), ind[0].Name, ind[0].ChangePct)

	con, src, err := c.topBoards(ctx, "3", false, 10)
	if err != nil || len(con) < 5 {
		t.Fatalf("concepts: src=%s len=%d err=%v", src, len(con), err)
	}
	t.Logf("concepts OK: src=%s len=%d top=%s(%+.2f%%)", src, len(con), con[0].Name, con[0].ChangePct)

	mems, src, err := c.boardMembers(ctx, ind[0].Code, 10)
	if err != nil || len(mems) == 0 {
		t.Fatalf("boardMembers(%s): src=%s len=%d err=%v", ind[0].Code, src, len(mems), err)
	}
	t.Logf("boardMembers(%s) OK: src=%s len=%d first=%s", ind[0].Code, src, len(mems), mems[0].Name)

	sb, src, err := c.boards(ctx, "sh600519")
	if err != nil || len(sb) == 0 {
		t.Fatalf("stock boards: src=%s len=%d err=%v", src, len(sb), err)
	}
	t.Logf("stock boards OK: src=%s len=%d first=%s(%+.2f%%)", src, len(sb), sb[0].Name, sb[0].ChangePct)

	gain, src, err := c.rankMembers(ctx, "pct", false, 10)
	if err != nil || len(gain) < 5 {
		t.Fatalf("gainers: src=%s len=%d err=%v", src, len(gain), err)
	}
	act, src2, err := c.rankMembers(ctx, "amount", false, 10)
	if err != nil || len(act) < 5 || act[0].Amount < 1e8 {
		t.Fatalf("active: src=%s len=%d amt=%.0f err=%v", src2, len(act), act[0].Amount, err)
	}
	t.Logf("rankings OK: gainers=%s(%s %.2f%%) active=%s(%s %.0f)", src, gain[0].Name, gain[0].ChangePct, src2, act[0].Name, act[0].Amount)

	b, src, err := c.breadth(ctx)
	if err != nil || b.Up+b.Down+b.Flat < 4000 {
		t.Fatalf("breadth: src=%s %+v err=%v", src, b, err)
	}
	t.Logf("breadth OK: src=%s up=%d flat=%d down=%d limitUp=%d limitDown=%d buckets=%d", src, b.Up, b.Flat, b.Down, b.LimitUp, b.LimitDown, len(b.Buckets))

	ns, err := c.qqNews(ctx, "sh600519", 1)
	if err != nil || len(ns) == 0 {
		t.Fatalf("qqNews: len=%d err=%v", len(ns), err)
	}
	t.Logf("qqNews OK: len=%d first=%s", len(ns), ns[0].Title)

	anns, src, err := c.notices(ctx, "sh600519", 1)
	if err != nil || src != "cninfo" || len(anns) == 0 {
		t.Fatalf("notices: src=%s len=%d err=%v", src, len(anns), err)
	}
	t.Logf("notices OK: src=%s len=%d first=%s (%s)", src, len(anns), anns[0].Title, anns[0].URL)

	sf, err := c.sinaFlow(ctx, "sh600519")
	if err != nil || len(sf.Daily) < 5 {
		t.Fatalf("sinaFlow: daily=%d err=%v", len(sf.Daily), err)
	}
	t.Logf("sinaFlow fallback OK: day=%s main=%.0f daily=%d", sf.Day, sf.Today.Main, len(sf.Daily))

	qp, err := c.qqProfile(ctx, "sh600519")
	if err != nil || qp.FullName == "" || len(qp.Fin) == 0 {
		t.Fatalf("qqProfile: %+v err=%v", qp, err)
	}
	t.Logf("qqProfile fallback OK: %s ind=%s fin=%d", qp.FullName, qp.Industry, len(qp.Fin))
}

func TestParseTencentQuoteFundamentals(t *testing.T) {
	cnLine := `v_sh600519="1~贵州茅台~600519~1483.31~1481.06~1470.58~24722~14075~10639~1483.30~1~1483.21~1~1483.08~10~1483.01~1~1483.00~17~1484.00~12~1484.19~9~1484.21~1~1484.36~1~1484.50~6~~20261202130421~2.25~0.15~1494.74~1462.00~1483.31/24722/3650546117~24722~365055~0.20~22.57~~1494.74~1462.00~2.21~18542.59~18542.59~6.84~1629.17~1332.95~1.16~1~1476.61~21.57~22.52~~~-0.07~365054.6117~0.0000~0~   A~GP-A~9.94~0.57~3.51~30.29~26.74~1539.98~1151.01~2.82~2.55~14.14~1250081601~1250081601~1.69~7.97~1250081601~~~7.17~-0.28~~CNY~0~___D__F__N~1485.00~-10~"`
	cnq, ok := parseTencentQuote(cnLine)
	if !ok || cnq.PB != 6.84 || cnq.DivYield != 3.51 || cnq.High52W != 1539.98 || cnq.Low52W != 1151.01 {
		t.Fatalf("cn fundamentals = %+v", cnq)
	}
	hkLine := `v_hk00700="100~腾讯控股~00700~343.000~350.000~347.200~19214254.0~0~0~343.000~0~0~0~0~0~0~0~0~0~343.000~0~0~0~0~0~0~0~0~0~19214254.0~2026/12/02 15:12:54~-7.000~-2.00~351.400~339.000~343.000~19214254.0~6596253447.488~0~12.53~~0~0~3.54~31187.7718~31187.7718~TENCENT~1.55~633.700~333.000~0.80~18.50~0~0~0~0~0~11.34~2.21~0.21~100~-42.23~1.66~GP~19.38~10.24~-7.99~-14.59~-21.76~9092644829.00~9092644829.00~11.30~5.315~343.300~-36.62~HKD~1~30";`
	hkq, ok := parseTencentQuote(hkLine)
	if !ok || hkq.High52W != 633.7 || hkq.Low52W != 333.0 {
		t.Fatalf("hk fundamentals = %+v", hkq)
	}
	usLine := `v_usAAPL="200~苹果~AAPL.OQ~351.19~354.00~350.99~38480745~0~0~351.60~200~0~0~0~0~0~0~0~0~351.64~440~0~0~0~0~0~0~0~0~~2026-12-01 16:00:01~-2.81~-0.79~351.72~348.45~USD~38480745~13499968488~0.26~39.11~~39.11~~0.92~51003.71309~51035.56997~Apple Inc.~8.98~360.83~242.57~-240~45.53~0.30~51035.56997~29.63~0.60~GP~142.26~34.61~-0.45~3.89~9.85~14532182000~14523110878~0.80~39.11~1.07~350.82~~~~~";`
	usq, ok := parseTencentQuote(usLine)
	if !ok || usq.High52W != 360.83 || usq.Low52W != 242.57 || usq.PB != 45.53 || usq.DivYield != 0.30 {
		t.Fatalf("us fundamentals = %+v", usq)
	}
}

func TestEquityMinuteKlineAdjustAndIntraday5(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/mkline"):
			_, _ = w.Write([]byte(`{"code":0,"data":{"sh600519":{"m15":[["202612241030","1500","1510","1515","1498","1200"],["202612241045","1510","1520","1525","1508","1500"]]}}}`))
		case strings.Contains(r.URL.Path, "/fqkline"):
			param := r.URL.Query().Get("param")
			if strings.HasSuffix(param, ",hfq") {
				_, _ = w.Write([]byte(`{"code":0,"data":{"sh600519":{"hfqday":[["2026-12-24","12000","12100","12200","11900","25000"]]}}}`))
			} else if strings.HasSuffix(param, ",qfq") {
				_, _ = w.Write([]byte(`{"code":0,"data":{"sh600519":{"qfqday":[["2026-12-24","1500","1510","1520","1490","25000"]]}}}`))
			} else {
				_, _ = w.Write([]byte(`{"code":0,"data":{"sh600519":{"day":[["2026-12-24","1480","1490","1500","1470","25000"]]}}}`))
			}
		case strings.Contains(r.URL.Path, "/day/query"):
			// Intentionally return days newest-first to verify chronological sorting.
			_, _ = w.Write([]byte(`{"code":0,"data":{"sh600519":{"data":[
				{"date":"20261225","prec":"1510","data":["0930 1515 10 1515000","0931 1520 25 3795000"]},
				{"date":"20261224","prec":"1490","data":["0930 1495 10 1495000","1500 1510 30 4510000"]}
			]}}}`))
		case strings.Contains(r.URL.Path, "/UsMinute/query"):
			// US intraday has no amount column -> VWAP fallback must populate Avg.
			_, _ = w.Write([]byte(`{"code":0,"data":{"usAAPL":{"data":{"date":"20261224","data":["0930 200.00 100","0931 202.00 300"]},"qt":{"usAAPL":["200","苹果","AAPL.OQ","202","199"]}}}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldMin, oldFQ, oldDay, oldUSMin := tencentMinKlineURL, tencentKlineURL, tencentDayURL, tencentUSMinuteURL
	tencentMinKlineURL = srv.URL + "/mkline"
	tencentKlineURL = srv.URL + "/fqkline"
	tencentDayURL = srv.URL + "/day/query"
	tencentUSMinuteURL = srv.URL + "/UsMinute/query"
	t.Cleanup(func() {
		tencentMinKlineURL, tencentKlineURL, tencentDayURL, tencentUSMinuteURL = oldMin, oldFQ, oldDay, oldUSMin
	})

	c := newCNClient()
	refCN, _ := ParseRef("cn:sh600519")
	ctx := context.Background()

	minBars, src, err := c.kline(ctx, refCN, "15m", "qfq", 0, 100)
	if err != nil || src != "tencent" || len(minBars) != 2 || minBars[1].Close != 1520 {
		t.Fatalf("minute kline: src=%s bars=%+v err=%v", src, minBars, err)
	}
	hfqBars, _, err := c.kline(ctx, refCN, "1d", "hfq", 0, 100)
	if err != nil || len(hfqBars) != 1 || hfqBars[0].Close != 12100 {
		t.Fatalf("hfq kline: bars=%+v err=%v", hfqBars, err)
	}
	noneBars, _, err := c.kline(ctx, refCN, "1d", "none", 0, 100)
	if err != nil || len(noneBars) != 1 || noneBars[0].Close != 1490 {
		t.Fatalf("unadjusted kline: bars=%+v err=%v", noneBars, err)
	}

	d5, err := c.intraday5(ctx, refCN)
	if err != nil || len(d5.Days) != 2 || d5.Days[0] != "2026-12-24" || d5.PrevClose != 1490 || len(d5.Points) != 4 || d5.Points[0].Price != 1495 {
		t.Fatalf("intraday5 = %+v, err=%v", d5, err)
	}

	refUS, _ := ParseRef("us:AAPL")
	usIntraday, err := c.intraday(ctx, refUS)
	if err != nil || len(usIntraday.Points) != 2 || usIntraday.Points[0].Avg != 200 || usIntraday.Points[1].Avg <= 201 {
		t.Fatalf("us intraday VWAP = %+v, err=%v", usIntraday, err)
	}
}

func TestCryptoOverviewOKXFallbackAndAICache(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/api/v3/ticker/24hr"):
			w.WriteHeader(http.StatusServiceUnavailable)
		case strings.Contains(r.URL.Path, "/api/v5/market/tickers"):
			_, _ = w.Write([]byte(`{"code":"0","msg":"","data":[
				{"instId":"BTC-USDT","last":"95000","open24h":"90000","high24h":"96000","low24h":"89000","vol24h":"100","volCcy24h":"9500000","ts":"1798000000000"},
				{"instId":"ETH-USDT","last":"3200","open24h":"3500","high24h":"3550","low24h":"3150","vol24h":"1000","volCcy24h":"3200000","ts":"1798000000000"}
			]}`))
		case strings.Contains(r.URL.Path, "/fng"):
			_, _ = w.Write([]byte(`{"data":[{"value":"62","value_classification":"Greed","timestamp":"1798000000"}]}`))
		case strings.Contains(r.URL.Path, "/global"):
			_, _ = w.Write([]byte(`{"data":{"total_market_cap":{"usd":3200000000000},"market_cap_percentage":{"btc":55.2,"eth":14.8},"market_cap_change_percentage_24h_usd":2.1}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	oldBN, oldOKX, oldFG, oldCG := binanceSpotURL, okxURL, fearGreedURL, coingeckoGlobe
	binanceSpotURL = srv.URL
	okxURL = srv.URL
	fearGreedURL = srv.URL + "/fng"
	coingeckoGlobe = srv.URL + "/global"
	t.Cleanup(func() {
		binanceSpotURL, okxURL, fearGreedURL, coingeckoGlobe = oldBN, oldOKX, oldFG, oldCG
	})

	_, st := openTestMarketStore(t)
	m := NewWithStore(st, nil)
	ov := m.cryptoOverview(context.Background())
	if ov.Source != "okx" || len(ov.Gainers) != 2 || ov.Gainers[0].Name != "BTC" || ov.Losers[0].Name != "ETH" {
		t.Fatalf("cryptoOverview fallback = %+v", ov)
	}

	// Verify local cache.db AI read persistence and pruning.
	now := time.Now().UTC().Truncate(time.Second)
	st.SaveAICache("cn:sh600519", "今日缩量整理", "test-model", now)
	txt, mdl, at, ok := st.GetAICache("cn:sh600519")
	if !ok || txt != "今日缩量整理" || mdl != "test-model" || at.IsZero() {
		t.Fatalf("GetAICache = %q %q %v %v", txt, mdl, at, ok)
	}
	st.SaveAICache("cn:sh000001", "过期解读", "test-model", now.Add(-48*time.Hour))
	st.PruneAICache(24 * time.Hour)
	if _, _, _, ok := st.GetAICache("cn:sh000001"); ok {
		t.Fatal("stale AI cache entry was not pruned")
	}
	if _, _, _, ok := st.GetAICache("cn:sh600519"); !ok {
		t.Fatal("fresh AI cache entry was pruned")
	}
}
