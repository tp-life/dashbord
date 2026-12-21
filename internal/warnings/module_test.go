package warnings_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/events"
	"dashbord/internal/store"
	"dashbord/internal/warnings"
	"github.com/tp-life/dashbord/modules/notes"

	"github.com/go-chi/chi/v5"
)

func TestWarningsAPIAndRules(t *testing.T) {
	dir := t.TempDir()
	c, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	mod := warnings.New(st)
	mod.Events = events.New()
	r := chi.NewRouter()
	mod.Mount(r)

	// Create note-sourced warning.
	req := httptest.NewRequest(http.MethodPost, "/warnings", bytes.NewBufferString(`{"text":"不要直接改生产库","level":"critical","scenes":["deploy"],"source_note_id":"note-123"}`))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("create failed: %d %s", rec.Code, rec.Body.String())
	}
	var created store.Warning
	_ = json.Unmarshal(rec.Body.Bytes(), &created)
	if created.SourceKind != store.WarningSourceNote {
		t.Fatalf("expected source_kind=note, got %s", created.SourceKind)
	}

	// Listing warnings with a note-sourced row must not deadlock MaxOpenConns(1).
	listReq := httptest.NewRequest(http.MethodGet, "/warnings?status=active&scene=deploy", nil)
	listRec := httptest.NewRecorder()
	r.ServeHTTP(listRec, listReq)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list failed: %d %s", listRec.Code, listRec.Body.String())
	}
	var listed struct {
		Warnings []store.Warning `json:"warnings"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil || len(listed.Warnings) != 1 || !listed.Warnings[0].SourceNoteDeleted {
		t.Fatalf("unexpected list result: %+v err=%v", listed, err)
	}

	// Deleting note-sourced warning without ?from_note=1 must return 409!
	delReq := httptest.NewRequest(http.MethodDelete, "/warnings/"+created.ID, nil)
	delRec := httptest.NewRecorder()
	r.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 when deleting note-sourced warning from Home, got %d", delRec.Code)
	}

	// Resolving without reflection must fail with 400.
	resReq := httptest.NewRequest(http.MethodPost, "/warnings/"+created.ID+"/events", bytes.NewBufferString(`{"kind":"resolve","note":""}`))
	resRec := httptest.NewRecorder()
	r.ServeHTTP(resRec, resReq)
	if resRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when resolving without reflection, got %d", resRec.Code)
	}

	// Published note HTML rendering includes text/level but not buttons.
	htmlOut, err := notes.RenderBody(`<div data-warning="`+created.ID+`"></div>`, notes.PageOptions{Warnings: mod})
	if err != nil {
		t.Fatalf("render body: %v", err)
	}
	if !bytes.Contains([]byte(htmlOut), []byte("不要直接改生产库")) || !bytes.Contains([]byte(htmlOut), []byte("严重警示")) {
		t.Fatalf("expected rendered warning card, got: %s", htmlOut)
	}

	// Streak calculation test.
	w := store.Warning{ID: "w1", CreatedAt: time.Now().AddDate(0, 0, -10)}
	store.ReplayWarningState(&w, []store.WarningEvent{
		{ID: "e1", WarningID: "w1", Kind: store.WarningEventRelapse, At: time.Now().AddDate(0, 0, -3)},
	}, time.Now())
	if w.StreakDays != 3 || w.RelapseCount != 1 {
		t.Fatalf("expected streak=3 relapses=1, got streak=%d relapses=%d", w.StreakDays, w.RelapseCount)
	}
}
