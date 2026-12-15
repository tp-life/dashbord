package notes

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

const maxDiagramHTTPBody = 6 << 20 // 6 MiB JSON request body (3 MiB scene + 1 MiB SVG + JSON overhead)

type sealedDiagramBlob struct {
	Title      string `json:"title"`
	Kind       string `json:"kind"`
	Scene      string `json:"scene"`
	PreviewSVG string `json:"preview_svg"`
}

func diagramAAD(id, override string) []byte {
	if override != "" {
		return []byte("dashbord-note-diagram:" + override)
	}
	return []byte("dashbord-note-diagram:" + id)
}

func sealDiagramPayload(id string, key []byte, title, kind, sceneJSON, previewSVG string) ([]byte, error) {
	if kind == "" {
		kind = "x6"
	}
	raw, err := json.Marshal(sealedDiagramBlob{
		Title:      title,
		Kind:       kind,
		Scene:      sceneJSON,
		PreviewSVG: previewSVG,
	})
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return seal(key, buf.Bytes(), diagramAAD(id, ""))
}

func unsealDiagramPayload(id, lockAAD string, key, sealed []byte) (sealedDiagramBlob, error) {
	var out sealedDiagramBlob
	plainGZ, err := unseal(key, sealed, diagramAAD(id, lockAAD))
	if err != nil {
		return out, err
	}
	zr, err := gzip.NewReader(bytes.NewReader(plainGZ))
	if err != nil {
		return out, err
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, (5<<20)+1))
	if err != nil {
		return out, err
	}
	if len(raw) > 5<<20 {
		return out, errors.New("解密后的画板数据超过限制")
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, err
	}
	if out.Kind == "" {
		out.Kind = "x6"
	}
	return out, nil
}

// decryptDiagram populates plaintext fields on a locked diagram using key.
func decryptDiagram(d *store.NoteDiagram, key []byte) error {
	if !d.Locked {
		return nil
	}
	if len(key) == 0 {
		return errLocked
	}
	blob, err := unsealDiagramPayload(d.ID, d.LockAAD, key, d.LockData)
	if err != nil {
		return errLocked
	}
	d.Title = blob.Title
	d.Kind = blob.Kind
	d.SceneJSON = blob.Scene
	d.PreviewSVG = SanitizeSVG(blob.PreviewSVG)
	return nil
}

// diagramUnlockKey resolves the active unlock session key for a diagram (checking its owner note
// and optionally the note_id query param when embedded/viewed from a sibling/parent context).
func (m *Module) diagramUnlockKey(r *http.Request, d *store.NoteDiagram) []byte {
	tok := r.Header.Get(unlockHeader)
	if tok == "" {
		return nil
	}
	if d.NoteID != "" {
		if k := m.unlock.key(tok, d.NoteID); k != nil {
			return k
		}
	}
	if qn := strings.TrimSpace(r.URL.Query().Get("note_id")); qn != "" && qn != d.NoteID {
		if k := m.unlock.key(tok, qn); k != nil {
			return k
		}
	}
	return nil
}

func decodeDiagramBody(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxDiagramHTTPBody)
	dec := json.NewDecoder(r.Body)
	return dec.Decode(dst)
}

type diagramUpsertReq struct {
	NoteID            string          `json:"note_id"`
	Title             string          `json:"title"`
	Kind              string          `json:"kind"`
	Scene             json.RawMessage `json:"scene"`
	PreviewSVG        string          `json:"preview_svg"`
	Width             int             `json:"width"`
	Height            int             `json:"height"`
	ExpectedUpdatedAt string          `json:"expected_updated_at,omitempty"`
}

func rawSceneString(raw json.RawMessage) (string, error) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return "{}", nil
	}
	// Accept either a JSON object/array or a JSON-encoded string containing JSON.
	if s[0] == '"' {
		var inner string
		if err := json.Unmarshal(raw, &inner); err != nil {
			return "", err
		}
		return store.NormalizeDiagramJSON(inner)
	}
	return store.NormalizeDiagramJSON(s)
}

type diagramResponse struct {
	ID         string    `json:"id"`
	NoteID     string    `json:"note_id"`
	Title      string    `json:"title"`
	Kind       string    `json:"kind"`
	Scene      string    `json:"scene,omitempty"`
	PreviewSVG string    `json:"preview_svg"`
	Width      int       `json:"width"`
	Height     int       `json:"height"`
	Locked     bool      `json:"locked"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

func toDiagramResponse(d *store.NoteDiagram, includeScene bool) diagramResponse {
	res := diagramResponse{
		ID:         d.ID,
		NoteID:     d.NoteID,
		Title:      d.Title,
		Kind:       d.Kind,
		PreviewSVG: d.PreviewSVG,
		Width:      d.Width,
		Height:     d.Height,
		Locked:     d.Locked,
		CreatedAt:  d.CreatedAt,
		UpdatedAt:  d.UpdatedAt,
	}
	if includeScene {
		res.Scene = d.SceneJSON
	}
	return res
}

// POST /notes/diagrams
func (m *Module) handleCreateDiagram(w http.ResponseWriter, r *http.Request) {
	var in diagramUpsertReq
	if err := decodeDiagramBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	sceneStr, err := rawSceneString(in.Scene)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cleanSVG := SanitizeSVG(in.PreviewSVG)
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = store.DiagramKindExcalidraw
	}
	id := uuid.NewString()
	d := store.NoteDiagram{
		ID:         id,
		NoteID:     strings.TrimSpace(in.NoteID),
		Title:      strings.TrimSpace(in.Title),
		Kind:       kind,
		SceneJSON:  sceneStr,
		PreviewSVG: cleanSVG,
		Width:      in.Width,
		Height:     in.Height,
	}

	// If attached to a locked note, seal with the note's unlock session key so plaintext never hits disk.
	var plainCopy *store.NoteDiagram
	if d.NoteID != "" {
		n, err := m.st.GetNote(d.NoteID)
		if err != nil {
			writeLockErr(w, err)
			return
		}
		if n.Locked {
			key := m.unlock.key(r.Header.Get(unlockHeader), n.ID)
			if key == nil {
				writeLockErr(w, errLocked)
				return
			}
			nl, err := m.st.GetNoteLock(n.ID)
			if err != nil || nl == nil {
				writeLockErr(w, errLocked)
				return
			}
			sealed, err := sealDiagramPayload(id, key, d.Title, d.Kind, d.SceneJSON, d.PreviewSVG)
			if err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
			cp := d
			plainCopy = &cp
			d.LockIter = nl.Iter
			d.LockSalt = append([]byte(nil), nl.Salt...)
			d.LockData = sealed
		}
	}

	created, err := m.st.CreateNoteDiagram(d)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if plainCopy != nil {
		created.Title = plainCopy.Title
		created.Kind = plainCopy.Kind
		created.SceneJSON = plainCopy.SceneJSON
		created.PreviewSVG = plainCopy.PreviewSVG
	}
	if created.NoteID != "" {
		m.changed(created.NoteID)
	}
	httpx.WriteJSON(w, http.StatusCreated, toDiagramResponse(created, true))
}

// GET /notes/diagrams/{did}
func (m *Module) handleGetDiagram(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "did")
	d, err := m.st.GetNoteDiagram(id)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if d.DeletedAt != nil {
		httpx.WriteErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	if d.Locked {
		key := m.diagramUnlockKey(r, d)
		if err := decryptDiagram(d, key); err != nil {
			writeLockErr(w, err)
			return
		}
	} else {
		d.PreviewSVG = SanitizeSVG(d.PreviewSVG)
	}
	httpx.WriteJSON(w, http.StatusOK, toDiagramResponse(d, true))
}

// GET /notes/diagrams/{did}/preview
func (m *Module) handleGetDiagramPreview(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "did")
	d, err := m.st.GetNoteDiagram(id)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if d.DeletedAt != nil {
		httpx.WriteErr(w, http.StatusNotFound, store.ErrNotFound)
		return
	}
	if d.Locked {
		key := m.diagramUnlockKey(r, d)
		if err := decryptDiagram(d, key); err != nil {
			writeLockErr(w, err)
			return
		}
	} else {
		d.PreviewSVG = SanitizeSVG(d.PreviewSVG)
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%d|%s", d.ID, d.Title, d.Width, d.Height, d.PreviewSVG)))
	etag := `"` + hex.EncodeToString(sum[:12]) + `"`
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "no-cache")
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, toDiagramResponse(d, false))
}

// PUT /notes/diagrams/{did}
func (m *Module) handleUpdateDiagram(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "did")
	cur, err := m.st.GetNoteDiagram(id)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	var in diagramUpsertReq
	if err := decodeDiagramBody(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	var expected *time.Time
	if s := strings.TrimSpace(in.ExpectedUpdatedAt); s != "" {
		t, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("expected_updated_at 格式无效"))
			return
		}
		expected = &t
	}
	sceneStr, err := rawSceneString(in.Scene)
	if err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cleanSVG := SanitizeSVG(in.PreviewSVG)
	kind := strings.TrimSpace(in.Kind)
	if kind == "" {
		kind = cur.Kind
	}
	if kind == "" {
		kind = "x6"
	}
	noteID := strings.TrimSpace(in.NoteID)
	if noteID == "" {
		noteID = cur.NoteID
	}

	upd := store.NoteDiagram{
		ID:         id,
		NoteID:     noteID,
		Title:      strings.TrimSpace(in.Title),
		Kind:       kind,
		SceneJSON:  sceneStr,
		PreviewSVG: cleanSVG,
		Width:      in.Width,
		Height:     in.Height,
	}

	// Determine whether the diagram must be stored encrypted.
	mustSeal := cur.Locked
	var noteLock *store.NoteLock
	if noteID != "" {
		if n, err := m.st.GetNote(noteID); err == nil && n.Locked {
			mustSeal = true
			noteLock, _ = m.st.GetNoteLock(noteID)
		}
	}

	var plainCopy *store.NoteDiagram
	if mustSeal {
		key := m.diagramUnlockKey(r, &store.NoteDiagram{ID: id, NoteID: noteID})
		if key == nil {
			writeLockErr(w, errLocked)
			return
		}
		// Verify the session key can open existing ciphertext when already locked.
		if cur.Locked {
			if _, err := unsealDiagramPayload(cur.ID, cur.LockAAD, key, cur.LockData); err != nil {
				writeLockErr(w, errLocked)
				return
			}
		}
		iter := cur.LockIter
		salt := cur.LockSalt
		if noteLock != nil && noteLock.Iter > 0 {
			iter = noteLock.Iter
			salt = noteLock.Salt
		}
		if iter == 0 {
			iter = lockIter
		}
		sealed, err := sealDiagramPayload(id, key, upd.Title, upd.Kind, upd.SceneJSON, upd.PreviewSVG)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		cp := upd
		plainCopy = &cp
		upd.LockIter = iter
		upd.LockSalt = append([]byte(nil), salt...)
		upd.LockData = sealed
		upd.LockAAD = ""
	}

	saved, err := m.st.UpdateNoteDiagram(upd, expected)
	if err != nil {
		if errors.Is(err, store.ErrDiagramConflict) {
			httpx.WriteErr(w, http.StatusConflict, errors.New("画板已在其他端更新，请刷新后再保存"))
			return
		}
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if plainCopy != nil {
		saved.Title = plainCopy.Title
		saved.Kind = plainCopy.Kind
		saved.SceneJSON = plainCopy.SceneJSON
		saved.PreviewSVG = plainCopy.PreviewSVG
	}
	if saved.NoteID != "" {
		m.changed(saved.NoteID)
	}
	httpx.WriteJSON(w, http.StatusOK, toDiagramResponse(saved, true))
}

// DELETE /notes/diagrams/{did}
func (m *Module) handleDeleteDiagram(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "did")
	cur, err := m.st.GetNoteDiagram(id)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if cur.Locked && m.diagramUnlockKey(r, cur) == nil {
		writeLockErr(w, errLocked)
		return
	}
	if err := m.st.SoftDeleteNoteDiagram(id); err != nil {
		writeLockErr(w, err)
		return
	}
	if cur.NoteID != "" {
		m.changed(cur.NoteID)
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- lock lifecycle integration

func extractDiagramIDs(md string) []string {
	matches := store.NoteDiagramRefRe.FindAllStringSubmatch(md, -1)
	seen := map[string]bool{}
	var out []string
	for _, m := range matches {
		if len(m) > 1 && m[1] != "" && !seen[m[1]] {
			seen[m[1]] = true
			out = append(out, m[1])
		}
	}
	return out
}

func (m *Module) collectNoteDiagramsForLock(noteID, plainMD string) []store.NoteDiagram {
	byID := map[string]store.NoteDiagram{}
	if list, err := m.st.ListNoteDiagramsByNote(noteID); err == nil {
		for _, d := range list {
			byID[d.ID] = d
		}
	}
	if ids := extractDiagramIDs(plainMD); len(ids) > 0 {
		if referenced, err := m.st.ListNoteDiagramsByIDs(ids); err == nil {
			for id, d := range referenced {
				// Only seal diagrams that belong to this note or have no other owner.
				if d.NoteID == "" || d.NoteID == noteID {
					byID[id] = d
				}
			}
		}
	}
	out := make([]store.NoteDiagram, 0, len(byID))
	for _, d := range byID {
		out = append(out, d)
	}
	return out
}

func (m *Module) sealPlainDiagrams(noteID, plainMD string, key, salt []byte, iter int) {
	if len(key) == 0 {
		return
	}
	for _, d := range m.collectNoteDiagramsForLock(noteID, plainMD) {
		if d.Locked {
			continue
		}
		sealed, err := sealDiagramPayload(d.ID, key, d.Title, d.Kind, d.SceneJSON, d.PreviewSVG)
		if err != nil {
			continue
		}
		_ = m.st.SetNoteDiagramLock(d.ID, iter, salt, sealed, "")
	}
}

func (m *Module) reencryptDiagrams(noteID, plainMD string, oldKey, newKey, newSalt []byte, newIter int) {
	if len(newKey) == 0 {
		return
	}
	for _, d := range m.collectNoteDiagramsForLock(noteID, plainMD) {
		var blob sealedDiagramBlob
		if !d.Locked {
			blob = sealedDiagramBlob{Title: d.Title, Kind: d.Kind, Scene: d.SceneJSON, PreviewSVG: d.PreviewSVG}
		} else {
			if len(oldKey) == 0 {
				continue
			}
			var err error
			blob, err = unsealDiagramPayload(d.ID, d.LockAAD, oldKey, d.LockData)
			if err != nil {
				continue
			}
		}
		sealed, err := sealDiagramPayload(d.ID, newKey, blob.Title, blob.Kind, blob.Scene, blob.PreviewSVG)
		if err != nil {
			continue
		}
		_ = m.st.SetNoteDiagramLock(d.ID, newIter, newSalt, sealed, "")
	}
}

func (m *Module) unsealDiagrams(noteID, plainMD string, oldKey []byte) {
	if len(oldKey) == 0 {
		return
	}
	for _, d := range m.collectNoteDiagramsForLock(noteID, plainMD) {
		if !d.Locked {
			continue
		}
		blob, err := unsealDiagramPayload(d.ID, d.LockAAD, oldKey, d.LockData)
		if err != nil {
			continue
		}
		_ = m.st.ClearNoteDiagramLock(d.ID, blob.Title, blob.Kind, blob.Scene, SanitizeSVG(blob.PreviewSVG))
	}
}
