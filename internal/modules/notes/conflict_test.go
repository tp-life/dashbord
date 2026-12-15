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

func TestUpdateConflictSnapshotKeepsBothVersions(t *testing.T) {
	m, st, h := newTestModule(t)
	c := apiClient{t, h}
	for _, locked := range []bool{false, true} {
		n, err := st.CreateNote(store.Note{Title: "标题", Content: "原文\n"})
		if err != nil {
			t.Fatal(err)
		}
		tok := ""
		if locked {
			code, out := c.do(http.MethodPost, "/api/notes/"+n.ID+"/lock", "", `{"password":"secret-pass"}`)
			if code != http.StatusOK {
				t.Fatalf("lock = %d %v", code, out)
			}
			tok, _ = out["token"].(string)
		}
		cur, _ := st.GetNote(n.ID)
		base, _ := json.Marshal(cur.UpdatedAt)
		time.Sleep(3 * time.Millisecond)
		// An append lands while the desktop still edits the older version.
		if code, out := c.do(http.MethodPost, "/api/notes/"+n.ID+"/append", tok, `{"markdown":"闪记"}`); code != http.StatusOK {
			t.Fatalf("append = %d %v", code, out)
		}
		body := `{"content":"我的修改\n","base_updated_at":` + string(base) + `,"on_conflict":"snapshot"}`
		code, out := c.do(http.MethodPut, "/api/notes/"+n.ID, tok, body)
		rid, _ := out["conflict_revision_id"].(string)
		if code != http.StatusOK || rid == "" || out["content"] != "我的修改\n" {
			t.Fatalf("locked=%v update = %d %v", locked, code, out)
		}
		// 采用对方的: restoring that revision brings the appended text back, mine stays in history.
		code, out = c.do(http.MethodPost, "/api/notes/"+n.ID+"/revisions/"+rid+"/restore", tok, "")
		if s, _ := out["content"].(string); code != http.StatusOK || !strings.Contains(s, "闪记") {
			t.Fatalf("locked=%v restore = %d %v", locked, code, out)
		}
		if st.CountNoteRevisions(n.ID) < 2 {
			t.Fatalf("locked=%v: my version is missing from history", locked)
		}
	}
	_ = m
}

func TestTrashedNoteIsReadOnly(t *testing.T) {
	_, st, h := newTestModule(t)
	n, _ := st.CreateNote(store.Note{Title: "旧标题", Content: "x"})
	if _, _, err := st.TrashNote(n.ID, "dev"); err != nil {
		t.Fatal(err)
	}
	for _, body := range []string{`{"title":"新"}`, `{"icon":"📌"}`, `{"pinned":true}`, `{"content":"y"}`} {
		if rec := putNote(h, n.ID, body); rec.Code != http.StatusConflict {
			t.Fatalf("%s on a trashed note = %d %s", body, rec.Code, rec.Body)
		}
	}
	if cur, _ := st.GetNote(n.ID); cur.Title != "旧标题" || cur.Pinned {
		t.Fatalf("trashed note changed: %+v", cur)
	}
}
