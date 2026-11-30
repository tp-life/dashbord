package store_test

import (
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

func TestActivityCRUD(t *testing.T) {
	st := openTestStore(t)
	var seqs []int64
	for i, sev := range []string{"info", "error", "ok"} {
		a, err := st.AddActivity(store.Activity{Type: "t", Module: []string{"deploy", "local", "deploy"}[i], Severity: sev, Title: "x" + sev,
			Link: &store.ActivityLink{Module: "deploy", Tab: "hosts", Ref: "h1"}})
		if err != nil {
			t.Fatal(err)
		}
		seqs = append(seqs, a.Seq)
	}
	if seqs[0] >= seqs[1] || seqs[1] >= seqs[2] {
		t.Fatalf("seq not increasing: %v", seqs)
	}

	list, err := st.ListActivity(store.ActivityFilter{})
	if err != nil || len(list) != 3 || list[0].Seq != seqs[2] || list[0].Link == nil || list[0].Link.Ref != "h1" || list[0].Read {
		t.Fatalf("list = %+v %v", list, err)
	}
	if list, _ := st.ListActivity(store.ActivityFilter{Module: "deploy", Before: seqs[2]}); len(list) != 1 || list[0].Seq != seqs[0] {
		t.Fatalf("filtered = %+v", list)
	}
	if list, _ := st.ListActivity(store.ActivityFilter{Severity: "error"}); len(list) != 1 || list[0].Module != "local" {
		t.Fatalf("severity = %+v", list)
	}
	if after, _ := st.ActivityAfter(seqs[0], 10); len(after) != 2 || after[0].Seq != seqs[1] {
		t.Fatalf("after = %+v", after)
	}

	if n, _ := st.UnreadActivityCount(); n != 3 {
		t.Fatalf("unread = %d", n)
	}
	if _, err := st.MarkActivityRead(seqs[0], []int64{seqs[2]}); err != nil {
		t.Fatal(err)
	}
	if n, _ := st.UnreadActivityCount(); n != 1 {
		t.Fatalf("unread after mark = %d", n)
	}

	if err := st.ClearActivity(); err != nil {
		t.Fatal(err)
	}
	a, _ := st.AddActivity(store.Activity{Type: "t", Module: "m", Severity: "info", Title: "after clear"})
	if a.Seq <= seqs[2] {
		t.Fatalf("seq reused after clear: %d", a.Seq)
	}
}

func TestActivityTruncatesAndPrunes(t *testing.T) {
	st := openTestStore(t)
	a, err := st.AddActivity(store.Activity{Type: "t", Module: "m", Severity: "info", Title: strings.Repeat("标", 400), Detail: strings.Repeat("d", 5000)})
	if err != nil {
		t.Fatal(err)
	}
	if len([]rune(a.Title)) != 301 || len([]rune(a.Detail)) != 2001 {
		t.Fatalf("not truncated: %d %d", len([]rune(a.Title)), len([]rune(a.Detail)))
	}

	if _, err := st.AddActivity(store.Activity{At: time.Now().Add(-40 * 24 * time.Hour), Type: "old", Module: "m", Severity: "info", Title: "old"}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err := st.AddActivity(store.Activity{Type: "t", Module: "m", Severity: "info", Title: "n"}); err != nil {
			t.Fatal(err)
		}
	}
	// 7 rows: the old one goes by age, then only the 3 newest are kept.
	n, err := st.PruneActivity(30*24*time.Hour, 3)
	if err != nil {
		t.Fatal(err)
	}
	list, _ := st.ListActivity(store.ActivityFilter{})
	if n != 4 || len(list) != 3 {
		t.Fatalf("pruned %d, left %d", n, len(list))
	}
	for _, a := range list {
		if a.Type == "old" {
			t.Fatal("old entry survived")
		}
	}
}
