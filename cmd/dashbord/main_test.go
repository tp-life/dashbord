package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/module"
	"dashbord/internal/store"
	"dashbord/internal/workspace"

	"github.com/go-chi/chi/v5"
)

type stubMod struct{ id string }

func (s stubMod) ID() string              { return s.id }
func (s stubMod) Manifest() module.Manifest { return module.Manifest{ID: s.id, Title: s.id, Kind: module.KindBuiltin, Enabled: true, State: "ok"} }
func (s stubMod) Mount(chi.Router)        {}
func (s stubMod) Close() error            { return nil }

func TestDefaultHomeOrderPersistsMarketHKAndUSInSide(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })

	w := workspace.New(st, nil,
		stubMod{"projects"},
		stubMod{"deploy"},
		stubMod{"local"},
		stubMod{"schedule"},
		stubMod{"notes"},
		stubMod{"rss"},
		stubMod{"market"},
	)
	w.SetHomeOrder(defaultHomeOrder...)
	w.SetDefaultSide(defaultHomeSide...)

	r := chi.NewRouter()
	w.Mount(r)

	body := `{
		"order": ["alerts","schedule","notes","github-trending","rss","market-cn","market-crypto","projects","deploy","local","tasks","activity","market-hk","market-us"],
		"hidden": [],
		"spans": {"market-hk": 6, "market-us": 6},
		"side": ["tasks","activity","market-hk","market-us"]
	}`
	req := httptest.NewRequest(http.MethodPut, "/workspace/layout", strings.NewReader(body))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /workspace/layout = %d: %s", rec.Code, rec.Body.String())
	}

	var saved workspace.Layout
	if err := json.Unmarshal(rec.Body.Bytes(), &saved); err != nil {
		t.Fatalf("decode saved layout: %v", err)
	}
	wantSide := "tasks,activity,market-hk,market-us"
	if got := strings.Join(saved.Side, ","); got != wantSide {
		t.Fatalf("saved side = %q, want %q", got, wantSide)
	}

	sum, err := w.Summary(context.Background(), true)
	if err != nil {
		t.Fatalf("Summary: %v", err)
	}
	if got := strings.Join(sum.Layout.Side, ","); got != wantSide {
		t.Fatalf("summary side after save = %q, want %q", got, wantSide)
	}
	if sum.Layout.Spans["market-hk"] != 6 || sum.Layout.Spans["market-us"] != 6 {
		t.Fatalf("summary spans after save = %+v, want market-hk=6 and market-us=6", sum.Layout.Spans)
	}
}
