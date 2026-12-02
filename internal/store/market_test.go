package store_test

import (
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestMarketWatchlist(t *testing.T) {
	st := openTestStore(t)
	for _, r := range []string{"cn:sh600519", "cn:sz300750", "cn:sh000001"} {
		if _, err := st.AddMarketWatch(store.MarketWatch{Ref: r, Board: store.MarketBoardCN, Name: r}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.AddMarketWatch(store.MarketWatch{Ref: "bn:spot:BTCUSDT", Board: store.MarketBoardCrypto, Name: "BTC"}); err != nil {
		t.Fatal(err)
	}
	// Starring twice is a no-op.
	if _, err := st.AddMarketWatch(store.MarketWatch{Ref: "cn:sh600519", Board: store.MarketBoardCN}); err != nil {
		t.Fatal(err)
	}
	if err := st.ReorderMarketWatch(store.MarketBoardCN, []string{"cn:sh000001", "cn:sh600519"}); err != nil {
		t.Fatal(err)
	}
	list, err := st.ListMarketWatch(store.MarketBoardCN)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, w := range list {
		got = append(got, w.Ref)
	}
	want := []string{"cn:sh000001", "cn:sh600519", "cn:sz300750"}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
	if err := st.RemoveMarketWatch("cn:sh600519"); err != nil {
		t.Fatal(err)
	}
	if all, _ := st.ListMarketWatch(""); len(all) != 3 {
		t.Fatalf("want 3 left, got %d", len(all))
	}
	s, _ := st.GetMarketSettings()
	if s.UpColor != "red" {
		t.Fatalf("default up colour %q", s.UpColor)
	}
	if err := st.SaveMarketSettings(store.MarketSettings{UpColor: "green"}); err != nil {
		t.Fatal(err)
	}
	if s, _ := st.GetMarketSettings(); s.UpColor != "green" {
		t.Fatalf("saved up colour %q", s.UpColor)
	}
	if _, err := st.AddMarketWatch(store.MarketWatch{Ref: "hk:00700", Board: store.MarketBoardHK, Name: "腾讯控股", Group: "核心"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddMarketWatch(store.MarketWatch{Ref: "us:AAPL", Board: store.MarketBoardUS, Name: "苹果"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SetMarketWatchGroup("us:AAPL", "科技"); err != nil {
		t.Fatal(err)
	}
	if err := st.RenameMarketWatchGroup(store.MarketBoardUS, "科技", "AI"); err != nil {
		t.Fatal(err)
	}
	usList, err := st.ListMarketWatch(store.MarketBoardUS)
	if err != nil || len(usList) != 1 || usList[0].Group != "AI" {
		t.Fatalf("usList = %+v, %v", usList, err)
	}
	if err := st.SaveMarketSettings(store.MarketSettings{
		UpColor: "red",
		Ticker:  store.TickerSettings{Boards: "cn,hk,us,bad", Groups: []string{" AI ", "AI", ""}, MoversOnly: true},
	}); err != nil {
		t.Fatal(err)
	}
	ms, err := st.GetMarketSettings()
	if err != nil || ms.Ticker.Boards != "cn,hk,us" || !ms.Ticker.MoversOnly || len(ms.Ticker.Groups) != 1 || ms.Ticker.Groups[0] != "AI" {
		t.Fatalf("settings = %+v, %v", ms, err)
	}
}

func TestMarketNotesAndAlerts(t *testing.T) {
	s := openTestStore(t)
	n, err := s.CreateNote(store.Note{Title: "茅台", Content: "关注理由"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.LinkMarketNote("cn:sh600519", n.ID); err != nil {
		t.Fatal(err)
	}
	_ = s.LinkMarketNote("cn:sh600519", n.ID) // idempotent
	list, err := s.ListMarketNotes("cn:sh600519")
	if err != nil || len(list) != 1 || list[0].Title != "茅台" || list[0].Excerpt == "" {
		t.Fatalf("notes = %+v, %v", list, err)
	}
	counts, _ := s.MarketNoteCounts()
	if counts["cn:sh600519"] != 1 {
		t.Fatalf("counts = %v", counts)
	}
	if _, err := s.DeleteNote(n.ID); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.ListMarketNotes("cn:sh600519"); len(list) != 0 {
		t.Fatalf("deleted note still listed: %+v", list)
	}

	if _, err := s.SaveMarketAlert(store.MarketAlert{Ref: "bn:spot:BTCUSDT", Kind: "bogus", Value: 1}); err == nil {
		t.Fatal("bad kind accepted")
	}
	a, err := s.SaveMarketAlert(store.MarketAlert{Ref: "bn:spot:BTCUSDT", Name: "BTC", Kind: store.AlertPriceAbove, Value: 100000})
	if err != nil || !a.Enabled {
		t.Fatalf("alert = %+v, %v", a, err)
	}
	ok, err := s.FireMarketAlert(a.ID, 100001, time.Now())
	if err != nil || !ok {
		t.Fatalf("fire = %v, %v", ok, err)
	}
	if ok, _ := s.FireMarketAlert(a.ID, 100002, time.Now()); ok {
		t.Fatal("fired twice")
	}
	got, _ := s.GetMarketAlert(a.ID)
	if got.Enabled || got.TriggeredAt == nil || got.TriggeredPrice != 100001 {
		t.Fatalf("after fire = %+v", got)
	}
	got.Enabled = true
	re, err := s.SaveMarketAlert(*got)
	if err != nil || !re.Enabled || re.TriggeredAt != nil {
		t.Fatalf("re-armed = %+v, %v", re, err)
	}
	if err := s.DeleteMarketAlert(a.ID); err != nil {
		t.Fatal(err)
	}
}
