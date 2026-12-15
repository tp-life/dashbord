package notes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func newTestNotesRouter(t *testing.T) (*Module, *store.Store, *chi.Mux) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"), nil)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	m := New(st, filepath.Join(t.TempDir(), "assets"))
	r := chi.NewRouter()
	m.Mount(r)
	return m, st, r
}

func TestDiagramsCRUDAndSanitize(t *testing.T) {
	_, st, r := newTestNotesRouter(t)
	n, err := st.CreateNote(store.Note{Title: "架构笔记", Content: "初稿"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	reqBody := map[string]any{
		"note_id":     n.ID,
		"title":       "核心流程图",
		"kind":        "x6",
		"scene":       map[string]any{"schemaVersion": 1, "cells": []any{map[string]any{"id": "n1", "shape": "flow-rect"}}},
		"preview_svg": `<svg viewBox="0 0 120 60" onload="alert(1)"><script>evil()</script><rect x="0" y="0" width="120" height="60" fill="#fff"/></svg>`,
		"width":       120,
		"height":      60,
	}
	b, _ := json.Marshal(reqBody)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/notes/diagrams", bytes.NewReader(b)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create status=%d body=%s", w.Code, w.Body.String())
	}
	var created diagramResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if created.ID == "" || created.Title != "核心流程图" || strings.Contains(created.PreviewSVG, "script") || strings.Contains(created.PreviewSVG, "onload") {
		t.Fatalf("unexpected created diagram: %+v", created)
	}

	// Preview endpoint with ETag 304
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID+"/preview", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("preview status=%d", w.Code)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatalf("expected ETag header")
	}
	var prev diagramResponse
	_ = json.Unmarshal(w.Body.Bytes(), &prev)
	if prev.Scene != "" {
		t.Fatalf("preview should omit scene json")
	}

	req304 := httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID+"/preview", nil)
	req304.Header.Set("If-None-Match", etag)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req304)
	if w.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", w.Code)
	}

	// Update with stale expected_updated_at -> 409 Conflict
	staleBody, _ := json.Marshal(map[string]any{
		"title":               "旧版本覆盖",
		"scene":               map[string]any{"cells": []any{}},
		"preview_svg":         `<svg viewBox="0 0 10 10"></svg>`,
		"expected_updated_at": "2020-01-01T00:00:00Z",
	})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/notes/diagrams/"+created.ID, bytes.NewReader(staleBody)))
	if w.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d body=%s", w.Code, w.Body.String())
	}

	// Valid update
	updBody, _ := json.Marshal(map[string]any{
		"title":       "核心流程图 v2",
		"scene":       map[string]any{"schemaVersion": 1, "cells": []any{map[string]any{"id": "n2"}}},
		"preview_svg": `<svg viewBox="0 0 240 120"><rect width="240" height="120"/></svg>`,
		"width":       240,
		"height":      120,
	})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/notes/diagrams/"+created.ID, bytes.NewReader(updBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("update status=%d body=%s", w.Code, w.Body.String())
	}

	// Soft delete
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/notes/diagrams/"+created.ID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("delete status=%d", w.Code)
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID, nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after delete, got %d", w.Code)
	}
}

func TestDiagramsNoteLockLifecycle(t *testing.T) {
	_, st, r := newTestNotesRouter(t)
	n, err := st.CreateNote(store.Note{Title: "机密架构", Content: "初稿"})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	// 1. Create diagram while note is unlocked
	b, _ := json.Marshal(map[string]any{
		"note_id":     n.ID,
		"title":       "机密拓扑",
		"scene":       map[string]any{"cells": []any{map[string]any{"id": "secret-node"}}},
		"preview_svg": `<svg viewBox="0 0 100 50"><text>SecretGateway</text></svg>`,
		"width":       100,
		"height":      50,
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/notes/diagrams", bytes.NewReader(b)))
	if w.Code != http.StatusCreated {
		t.Fatalf("create diagram status=%d", w.Code)
	}
	var created diagramResponse
	_ = json.Unmarshal(w.Body.Bytes(), &created)

	// Reference diagram in note content
	content := `<div data-diagram="` + created.ID + `" data-title="机密拓扑"></div>`
	if _, err := st.UpdateNote(n.ID, store.NotePatch{Content: &content}); err != nil {
		t.Fatalf("update note content: %v", err)
	}

	// 2. Lock the note
	lockBody, _ := json.Marshal(map[string]string{"password": "pass-1234"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/notes/"+n.ID+"/lock", bytes.NewReader(lockBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("lock status=%d body=%s", w.Code, w.Body.String())
	}
	var locked unlockedNote
	_ = json.Unmarshal(w.Body.Bytes(), &locked)

	// Raw DB row must hold zero plaintext
	raw, err := st.GetNoteDiagram(created.ID)
	if err != nil {
		t.Fatalf("get raw diagram: %v", err)
	}
	if !raw.Locked || raw.Title != "" || raw.SceneJSON != "" || raw.PreviewSVG != "" || len(raw.LockData) == 0 {
		t.Fatalf("expected diagram to be sealed in DB, got: %+v", raw)
	}

	// GET without token -> 423 Locked
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID, nil))
	if w.Code != http.StatusLocked {
		t.Fatalf("expected 423 without unlock token, got %d", w.Code)
	}

	// GET with unlock token -> decrypted
	req := httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID, nil)
	req.Header.Set(unlockHeader, locked.Token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with unlock token, got %d body=%s", w.Code, w.Body.String())
	}
	var got diagramResponse
	_ = json.Unmarshal(w.Body.Bytes(), &got)
	if got.Title != "机密拓扑" || !strings.Contains(got.Scene, "secret-node") || !strings.Contains(got.PreviewSVG, "SecretGateway") {
		t.Fatalf("unexpected decrypted diagram: %+v", got)
	}

	// 3. Change password -> old token stops working, new token decrypts
	chgBody, _ := json.Marshal(map[string]string{"password": "pass-1234", "new_password": "newpass-5678"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/notes/"+n.ID+"/password", bytes.NewReader(chgBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("change password status=%d body=%s", w.Code, w.Body.String())
	}
	var reUnlocked unlockedNote
	_ = json.Unmarshal(w.Body.Bytes(), &reUnlocked)

	reqOld := httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID, nil)
	reqOld.Header.Set(unlockHeader, locked.Token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, reqOld)
	if w.Code != http.StatusLocked {
		t.Fatalf("expected old token to be rejected with 423, got %d", w.Code)
	}

	reqNew := httptest.NewRequest(http.MethodGet, "/notes/diagrams/"+created.ID, nil)
	reqNew.Header.Set(unlockHeader, reUnlocked.Token)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, reqNew)
	if w.Code != http.StatusOK {
		t.Fatalf("expected new token to decrypt diagram, got %d body=%s", w.Code, w.Body.String())
	}

	// 4. Remove lock -> DB restored to plaintext
	remBody, _ := json.Marshal(map[string]string{"password": "newpass-5678"})
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/notes/"+n.ID+"/lock/remove", bytes.NewReader(remBody)))
	if w.Code != http.StatusOK {
		t.Fatalf("remove lock status=%d body=%s", w.Code, w.Body.String())
	}
	plain, err := st.GetNoteDiagram(created.ID)
	if err != nil {
		t.Fatalf("get plain diagram: %v", err)
	}
	if plain.Locked || plain.Title != "机密拓扑" || !strings.Contains(plain.SceneJSON, "secret-node") {
		t.Fatalf("expected unsealed diagram in DB, got: %+v", plain)
	}
}

func TestDiagramsRenderHTMLAndZipRoundTrip(t *testing.T) {
	m, st, r := newTestNotesRouter(t)
	d, err := st.CreateNoteDiagram(store.NoteDiagram{
		Title:      "系统架构",
		Kind:       "x6",
		SceneJSON:  `{"schemaVersion":1,"cells":[{"id":"gw","shape":"arch-node"}]}`,
		PreviewSVG: `<svg viewBox="0 0 180 60"><rect width="180" height="60"/><text>Gateway</text></svg>`,
		Width:      180,
		Height:     60,
	})
	if err != nil {
		t.Fatalf("create diagram: %v", err)
	}
	mermaidCode := "flowchart LR\nA[Client] --> B[API]"
	md := "# 架构说明\n\n<div data-diagram=\"" + d.ID + "\" data-title=\"系统架构\"></div>\n\n```mermaid\n" + mermaidCode + "\n```\n"
	n, err := st.CreateNote(store.Note{Title: "架构文档", Content: md})
	if err != nil {
		t.Fatalf("create note: %v", err)
	}

	// 1. RenderPage embeds both X6 SVG and pre-rendered Mermaid SVG with zero scripts
	sum := sha256.Sum256([]byte(mermaidCode))
	mHash := hex.EncodeToString(sum[:])
	opt := m.pageOptions()
	opt.Diagrams = m.loadRenderedDiagrams(n.Content, nil)
	opt.MermaidSVGs = map[string]string{
		mHash: `<svg viewBox="0 0 100 40"><text>MermaidFlow</text></svg>`,
	}
	htmlBytes, err := RenderPage(n.Title, n.Icon, n.Content, n.UpdatedAt, opt)
	if err != nil {
		t.Fatalf("render page: %v", err)
	}
	htmlStr := string(htmlBytes)
	if !strings.Contains(htmlStr, "Gateway") || !strings.Contains(htmlStr, "MermaidFlow") || !strings.Contains(htmlStr, "note-diagram-x6") || !strings.Contains(htmlStr, "note-diagram-mermaid") {
		t.Fatalf("expected embedded X6 and Mermaid SVGs in rendered HTML: %s", htmlStr)
	}

	// 2. ZIP Export -> ZIP Import restores diagram under a fresh ID
	var zipBuf bytes.Buffer
	pages, locked := exportPages([]store.Note{*n}, "")
	if err := m.writeExport(&zipBuf, pages, locked, time.Now()); err != nil {
		t.Fatalf("writeExport: %v", err)
	}
	files, err := zipImportFiles(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("zipImportFiles: %v", err)
	}
	res, err := m.importFiles(context.Background(), files, "")
	if err != nil {
		t.Fatalf("runImport: %v", err)
	}
	if res.Created != 1 || len(res.RootIDs) != 1 {
		t.Fatalf("unexpected import result: %+v", res)
	}
	imported, err := st.GetNote(res.RootIDs[0])
	if err != nil {
		t.Fatalf("get imported note: %v", err)
	}
	newIDs := extractDiagramIDs(imported.Content)
	if len(newIDs) != 1 || newIDs[0] == d.ID {
		t.Fatalf("expected fresh diagram ID in imported note, got %v (orig %s)", newIDs, d.ID)
	}
	restored, err := st.GetNoteDiagram(newIDs[0])
	if err != nil {
		t.Fatalf("get restored diagram: %v", err)
	}
	if restored.Title != "系统架构" || !strings.Contains(restored.SceneJSON, "arch-node") || !strings.Contains(restored.PreviewSVG, "Gateway") {
		t.Fatalf("restored diagram mismatch: %+v", restored)
	}

	// Verify /notes/{id}/render HTTP endpoint embeds SVG cleanly
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/notes/"+imported.ID+"/render", nil))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Gateway") {
		t.Fatalf("render endpoint failed: code=%d", w.Code)
	}
}

func TestExcalidrawDiagramDefaultKindAndZipRoundTrip(t *testing.T) {
	m, st, r := newTestNotesRouter(t)
	b, _ := json.Marshal(map[string]any{
		"title":       "下单流程",
		"scene":       map[string]any{"type": "excalidraw", "version": 2, "elements": []any{map[string]any{"id": "start", "type": "rectangle"}}, "files": map[string]any{}},
		"preview_svg": `<svg viewBox="0 0 90 40"><text>Start</text></svg>`,
		"width":       90,
		"height":      40,
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/notes/diagrams", bytes.NewReader(b)))
	var created diagramResponse
	if err := json.Unmarshal(w.Body.Bytes(), &created); err != nil || w.Code != http.StatusCreated {
		t.Fatalf("create status=%d err=%v body=%s", w.Code, err, w.Body.String())
	}
	if created.Kind != store.DiagramKindExcalidraw {
		t.Fatalf("new diagrams must default to excalidraw, got %q", created.Kind)
	}
	if _, err := st.CreateNoteDiagram(store.NoteDiagram{Kind: "tldraw", SceneJSON: `{}`}); err == nil {
		t.Fatal("unknown diagram kinds must be rejected")
	}

	n, err := st.CreateNote(store.Note{Title: "流程", Content: `<div data-diagram="` + created.ID + `" data-title="下单流程"></div>`})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	pages, locked := exportPages([]store.Note{*n}, "")
	if err := m.writeExport(&buf, pages, locked, time.Now()); err != nil {
		t.Fatalf("writeExport: %v", err)
	}
	if !bytes.Contains(buf.Bytes(), []byte("diagrams/"+created.ID+".excalidraw")) {
		t.Fatal("expected a native .excalidraw file in the archive")
	}
	files, err := zipImportFiles(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	res, err := m.importFiles(context.Background(), files, "")
	if err != nil || len(res.RootIDs) != 1 {
		t.Fatalf("import: %+v %v", res, err)
	}
	imported, err := st.GetNote(res.RootIDs[0])
	if err != nil {
		t.Fatal(err)
	}
	ids := extractDiagramIDs(imported.Content)
	if len(ids) != 1 || ids[0] == created.ID {
		t.Fatalf("expected a fresh diagram ID, got %v", ids)
	}
	got, err := st.GetNoteDiagram(ids[0])
	if err != nil {
		t.Fatal(err)
	}
	if got.Kind != store.DiagramKindExcalidraw || got.Title != "下单流程" || got.Width != 90 || got.SceneJSON != created.Scene {
		t.Fatalf("round trip mismatch: %+v want scene %s", got, created.Scene)
	}
}
