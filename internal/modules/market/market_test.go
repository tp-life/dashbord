package market

import (
	"dashbord/internal/store"
	"errors"
	"strings"
	"testing"
	"time"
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
	if got := usSessionStatus(nyAt(2, 10, 0), nyAt(2, 9, 55)); got != statusOpen {
		t.Errorf("us 10:00 ET = %s, want open", got)
	}
	if got := usSessionStatus(nyAt(2, 16, 5), nyAt(2, 16, 0)); got != statusClosed {
		t.Errorf("us 16:05 ET = %s, want closed", got)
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
		{store.AlertPriceAbove, 99, true},
		{store.AlertPriceAbove, 101, false},
		{store.AlertPriceBelow, 100, true},
		{store.AlertPriceBelow, 99.9, false},
		{store.AlertPctAbove, 5, true},
		{store.AlertPctAbove, 6, false},
		{store.AlertFunding, 0.1, true},
		{store.AlertFunding, 0.2, false},
	}
	for _, c := range cases {
		if got, _ := alertHit(store.MarketAlert{Kind: c.kind, Value: c.value}, q); got != c.want {
			t.Errorf("%s %v: got %v", c.kind, c.value, got)
		}
	}
	q.Kind = kindSpot
	if got, _ := alertHit(store.MarketAlert{Kind: store.AlertFunding, Value: 0.01}, q); got {
		t.Error("funding alert fired on spot")
	}
}
