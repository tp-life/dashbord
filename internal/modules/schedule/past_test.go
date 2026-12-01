package schedule

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/crypto"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestRejectPastDay(t *testing.T) {
	dir := t.TempDir()
	cipher, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	m := New(st)
	now := time.Date(2026, 12, 10, 15, 0, 0, 0, time.Local)
	m.now = func() time.Time { return now }
	r := chi.NewRouter()
	r.Route("/api", m.Mount)
	do := func(method, path string, start time.Time) (int, map[string]any) {
		body := fmt.Sprintf(`{"title":"t","start_at":%q,"end_at":%q,"remind_minutes":-1,"repeat":"none"}`, start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339))
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(method, path, strings.NewReader(body)))
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	yesterday := now.AddDate(0, 0, -1)
	if code, _ := do("POST", "/api/schedule/events", yesterday); code != 400 {
		t.Fatalf("yesterday must be rejected, got %d", code)
	}
	// Earlier today is fine (day precision).
	code, ev := do("POST", "/api/schedule/events", time.Date(2026, 12, 10, 8, 0, 0, 0, time.Local))
	if code != 200 {
		t.Fatalf("earlier today must be accepted, got %d %v", code, ev)
	}
	id := ev["id"].(string)
	if code, _ := do("PUT", "/api/schedule/events/"+id, yesterday); code != 400 {
		t.Fatalf("moving to a past day must be rejected, got %d", code)
	}
	// An event already in the past can still be edited on its own day.
	old, _ := st.CreateScheduleEvent(store.ScheduleEvent{Title: "old", StartAt: yesterday, EndAt: yesterday.Add(time.Hour), RemindMinutes: -1, Repeat: "none"})
	if code, out := do("PUT", "/api/schedule/events/"+old.ID, yesterday.Add(30*time.Minute)); code != 200 {
		t.Fatalf("editing a past event on its day must work, got %d %v", code, out)
	}
}
