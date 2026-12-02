package store_test

import (
	"testing"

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
}
