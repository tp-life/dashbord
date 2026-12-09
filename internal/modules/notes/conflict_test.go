package notes

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

func putNote(h http.Handler, id, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPut, "/api/notes/"+id, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestUpdateWithBaseDetectsConflict(t *testing.T) {
	_, st, h := newTestModule(t)
	n, err := st.CreateNote(store.Note{Title: "标题", Content: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	base, _ := json.Marshal(n.UpdatedAt)

	// Matching base: applied, and the reply carries the new version for the next edit.
	rec := putNote(h, n.ID, `{"content":"v2 phone","base_updated_at":`+string(base)+`}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("matching base = %d %s", rec.Code, rec.Body)
	}
	var after struct {
		UpdatedAt time.Time `json:"updated_at"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &after)

	// Stale base (the note changed since): refused, content untouched.
	rec = putNote(h, n.ID, `{"content":"v3 stale","base_updated_at":`+string(base)+`}`)
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"note_conflict"`) {
		t.Fatalf("stale base = %d %s", rec.Code, rec.Body)
	}
	cur, _ := st.GetNote(n.ID)
	if cur.Content != "v2 phone" {
		t.Fatalf("content = %q after refused update", cur.Content)
	}

	// The version from the last reply works; no base keeps the old last-write-wins behaviour.
	next, _ := json.Marshal(after.UpdatedAt)
	if rec = putNote(h, n.ID, `{"content":"v4","base_updated_at":`+string(next)+`}`); rec.Code != http.StatusOK {
		t.Fatalf("fresh base = %d %s", rec.Code, rec.Body)
	}
	if rec = putNote(h, n.ID, `{"content":"v5"}`); rec.Code != http.StatusOK {
		t.Fatalf("no base = %d %s", rec.Code, rec.Body)
	}
}
