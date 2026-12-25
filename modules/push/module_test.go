package push

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/events"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/push/webpush"
)

func setup(t *testing.T) (*Module, *Store, http.Handler) {
	t.Helper()
	dir := t.TempDir()
	c, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	wb, err := wbstore.Open(filepath.Join(dir, "db"), c)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { wb.Close() })
	if err := wb.MigrateModule("push", Migrations()); err != nil {
		t.Fatal(err)
	}
	m := New(wb, nil, "https://dash.example.com")
	st := m.Store()
	r := chi.NewRouter()
	r.Route("/api", m.Mount)
	return m, st, r
}

func browserKeys(t *testing.T) (p256dh, auth string) {
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	a := make([]byte, 16)
	_, _ = rand.Read(a)
	enc := base64.RawURLEncoding
	return enc.EncodeToString(priv.PublicKey().Bytes()), enc.EncodeToString(a)
}

func post(h http.Handler, path string, body any) *httptest.ResponseRecorder {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestKeyIsStable(t *testing.T) {
	m, st, h := setup(t)
	get := func() string {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/push/key", nil))
		var out map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return out["public_key"]
	}
	k1 := get()
	if len(k1) < 80 {
		t.Fatalf("public key %q", k1)
	}
	// A restart (new module, same store) keeps the key, so browser subscriptions stay valid.
	m.keys = nil
	if k2 := get(); k2 != k1 {
		t.Fatal("VAPID key changed between loads")
	}
	if k, _ := st.GetPushKeys(); k.Private == "" {
		t.Fatal("private key not persisted")
	}
}

func TestReminderPushedAndGoneDropped(t *testing.T) {
	m, st, h := setup(t)
	var hits atomic.Int32
	gone := atomic.Bool{}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Content-Encoding") != "aes128gcm" || !strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if gone.Load() {
			w.WriteHeader(http.StatusGone)
			return
		}
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	m.client = srv.Client() // the test server is on loopback, which the real dialer refuses

	p, a := browserKeys(t)
	sub := map[string]any{"endpoint": srv.URL + "/p/1", "keys": map[string]string{"p256dh": p, "auth": a}, "label": "iPhone"}
	if rec := post(h, "/api/push/subscriptions", sub); rec.Code != http.StatusOK {
		t.Fatalf("subscribe = %d %s", rec.Code, rec.Body)
	}

	msg, err := m.OnReminder(context.Background(), events.Event{Type: EventTypeScheduleReminder, Summary: "日程提醒：周会", Detail: "10 分钟后开始", Link: &events.Link{Ref: "e1"}})
	if err != nil || hits.Load() != 1 || !strings.Contains(msg, "1 台") {
		t.Fatalf("reminder: %q %v hits=%d", msg, err, hits.Load())
	}
	mmsg, err := m.OnMarketAlert(context.Background(), events.Event{Type: EventTypeMarketAlert, Summary: "行情提醒：BTC 突破 100000", Detail: "突破前高", Link: &events.Link{Module: "market", Ref: "bn:spot:BTCUSDT"}})
	if err != nil || hits.Load() != 2 || !strings.Contains(mmsg, "1 台") {
		t.Fatalf("market alert push: %q %v hits=%d", mmsg, err, hits.Load())
	}
	subs, _ := st.ListPushSubscriptions()
	if len(subs) != 1 || subs[0].LastOKAt == nil {
		t.Fatalf("subs = %+v", subs)
	}

	gone.Store(true)
	_, _ = m.OnReminder(context.Background(), events.Event{Type: EventTypeScheduleReminder, Summary: "x"})
	if subs, _ := st.ListPushSubscriptions(); len(subs) != 0 {
		t.Fatalf("gone subscription kept: %+v", subs)
	}
}

func TestRejectsBadAndPrivateEndpoints(t *testing.T) {
	m, st, h := setup(t)
	p, a := browserKeys(t)
	if rec := post(h, "/api/push/subscriptions", map[string]any{"endpoint": "http://push.example.com/x", "keys": map[string]string{"p256dh": p, "auth": a}}); rec.Code != http.StatusBadRequest {
		t.Fatalf("http endpoint = %d", rec.Code)
	}
	// A loopback endpoint can be stored, but the real client never connects to it.
	_ = st.UpsertPushSubscription(PushSubscription{Endpoint: "https://127.0.0.1:9/x", P256dh: p, Auth: a})
	sent, errs := m.deliver(context.Background(), webpushMsg(), "", 0)
	if sent != 0 || len(errs) != 1 || !strings.Contains(errs[0].Error(), "内网") {
		t.Fatalf("private endpoint: sent=%d errs=%v", sent, errs)
	}
}

func TestSubject(t *testing.T) {
	if s := Subject(" dash.example.com , other.example.com"); s != "https://dash.example.com" {
		t.Fatal(s)
	}
	if s := Subject(""); !strings.HasPrefix(s, "mailto:") {
		t.Fatal(s)
	}
}

func webpushMsg() webpush.Message { return webpush.Message{Title: "t"} }
