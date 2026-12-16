package collect

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"dashbord/internal/store"
)

func waitLinkCheck(t *testing.T, h http.Handler) map[string]any {
	t.Helper()
	for range 200 {
		out := callAPI(t, h, "GET", "/collect/link-check", "", 200)
		if out["state"].(map[string]any)["running"] == false {
			return out
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("link check did not finish")
	return nil
}

func TestLinkCheck(t *testing.T) {
	m, h := newTestModule(t, nil)
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gone":
			w.WriteHeader(410)
		case "/missing":
			w.WriteHeader(404)
		case "/forbidden":
			w.WriteHeader(403)
		case "/moved":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/hang":
			<-block
		}
	}))
	defer srv.Close()
	defer close(block)
	ids := map[string]string{}
	add := func(u string) {
		it, _, err := m.st.CreateCollectItem(store.CollectItemInput{Kind: "link", URL: u})
		if err != nil {
			t.Fatal(err)
		}
		ids[u] = it.ID
	}
	status := func(u string) string {
		it, err := m.st.GetCollectItem(ids[u])
		if err != nil {
			t.Fatal(err)
		}
		return it.LinkStatus
	}
	const noHost = "https://no-such-host.invalid/x"

	// Nothing answered: a missing domain may just mean this device is offline.
	add(noHost)
	callAPI(t, h, "POST", "/collect/link-check", "", 200)
	waitLinkCheck(t, h)
	if s := status(noHost); s != store.CollectLinkUnknown {
		t.Fatalf("offline: %q", s)
	}

	for _, p := range []string{"/ok", "/moved", "/gone", "/missing", "/forbidden"} {
		add(srv.URL + p)
	}
	callAPI(t, h, "POST", "/collect/link-check", "", 200)
	out := waitLinkCheck(t, h)
	for u, want := range map[string]string{
		srv.URL + "/ok": "", srv.URL + "/moved": "", srv.URL + "/gone": "dead", srv.URL + "/missing": "dead", srv.URL + "/forbidden": "unknown", noHost: "dead",
	} {
		if s := status(u); s != want {
			t.Errorf("%s: %q want %q", u, s, want)
		}
	}
	if sum := out["summary"].(map[string]any); sum["dead"] != 3.0 || sum["ok"] != 2.0 || sum["unknown"] != 1.0 {
		t.Fatalf("summary: %v", out)
	}

	// Cancelling returns at once and does not record the interrupted link.
	add(srv.URL + "/hang")
	callAPI(t, h, "POST", "/collect/link-check", "", 200)
	start := time.Now()
	out = callAPI(t, h, "DELETE", "/collect/link-check", "", 200)
	if st := out["state"].(map[string]any); st["running"] != false || st["cancelled"] != true || time.Since(start) > 5*time.Second {
		t.Fatalf("cancel: %v", out)
	}
	if s := status(srv.URL + "/hang"); s != "" {
		t.Fatalf("interrupted link recorded as %q", s)
	}
}
