package apphost_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"dashbord/internal/apphost"
	"dashbord/internal/events"
	"dashbord/internal/store"

	wbactivity "github.com/tp-life/workbench/activity"
	"github.com/tp-life/workbench/crypto"
)

// The kernel activity hub's live routes sit behind the flagship panel session like every /api route.
func TestActivityStreamRequiresAuth(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	hub := wbactivity.New(st, events.New())
	hub.Start()
	defer hub.Close()
	srv := httptest.NewServer(apphost.New(st, hub).Router())
	defer srv.Close()

	if _, err := st.SavePanelSettings(store.PanelSettingsInput{NewPassword: "correct horse"}, false); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/api/events/stream", "/api/activity", "/api/tasks"} {
		resp, err := http.Get(srv.URL + p)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s without session: %d", p, resp.StatusCode)
		}
	}
}
