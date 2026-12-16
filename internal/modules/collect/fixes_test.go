package collect

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

// callAPI sends a JSON request to the module and decodes the JSON answer.
func callAPI(t *testing.T, h http.Handler, method, path, body string, want int) map[string]any {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
	if rec.Code != want {
		t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body.String())
	}
	out := map[string]any{}
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return out
}

func TestReviewShuffleAndOldItems(t *testing.T) {
	m, h := newTestModule(t, nil)
	old := time.Now().AddDate(-1, 0, 0)
	want := map[string]bool{}
	for i := range 4 {
		it, _, err := m.st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: fmt.Sprintf("https://old.dev/%d", i), CreatedAt: &old})
		if err != nil {
			t.Fatal(err)
		}
		want[it.ID] = true
	}
	if _, _, err := m.st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: "https://new.dev"}); err != nil {
		t.Fatal(err)
	}
	pick := func(q string) string {
		return callAPI(t, h, "GET", "/collect/review"+q, "", 200)["item"].(map[string]any)["id"].(string)
	}
	if pick("") != pick("") {
		t.Fatal("the daily pick must be stable")
	}
	cur, seen := pick(""), map[string]bool{}
	for range 60 {
		next := pick("?shuffle=1&exclude=" + cur)
		if next == cur || !want[next] {
			t.Fatalf("shuffle returned %s after %s", next, cur)
		}
		seen[next], cur = true, next
	}
	if len(seen) != 4 {
		t.Fatalf("shuffle reached %d of 4 items", len(seen))
	}
}

func TestMergeKeepsSnapshotAndNotes(t *testing.T) {
	m, h := newTestModule(t, nil)
	mk := func(note string) *store.CollectItem {
		it, _, err := m.st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: "https://a.dev", Note: note})
		if err != nil {
			t.Fatal(err)
		}
		return it
	}
	src, dst := mk("b"), mk("a")
	_ = m.st.SaveCollectSnapshot(src.ID, "<p>body</p>")
	_ = m.st.AddCollectDerivedNote(src.ID, "n1")
	callAPI(t, h, "POST", "/collect/items/"+dst.ID+"/merge", `{"target":"`+dst.ID+`"}`, 400)
	out := callAPI(t, h, "POST", "/collect/items/"+src.ID+"/merge", `{"target":"`+dst.ID+`"}`, 200)
	if out["note"] != "a\nb" || out["has_snapshot"] != true || len(out["note_links"].([]any)) != 1 {
		t.Fatalf("merged: %v", out)
	}
	callAPI(t, h, "GET", "/collect/items/"+src.ID, "", 404)
}

type brokenPages struct{ fakePages }

func (*brokenPages) ExtractPage(context.Context, string) (string, error) {
	return "", errors.New("站点拒绝访问")
}

func TestCreateReportsSnapshotError(t *testing.T) {
	m, h := newTestModule(t, nil)
	m.Pages = &brokenPages{}
	out := callAPI(t, h, "POST", "/collect/items", `{"kind":"link","url":"https://a.dev","snapshot":true}`, 200)
	if out["snapshot_error"] != "站点拒绝访问" || out["item"].(map[string]any)["id"] == "" {
		t.Fatalf("create: %v", out)
	}
}
