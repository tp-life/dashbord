package notes

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"
	"unicode/utf8"

	"dashbord/internal/httpx"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// Password-protected notes.
//
// The Markdown of a locked note is sealed with AES-256-GCM under a key derived from the note's own
// password (PBKDF2-SHA256, lockIter rounds, random salt). Nothing else can open it: the panel's
// master key is not involved, so a leaked database plus key file reveals titles only, and a
// forgotten password cannot be recovered.
//
// Unlocking keeps the derived key in memory for a session token (X-Note-Unlock header) that
// expires after unlockIdle without use. Published pages of locked notes are sealed with the same
// key and decrypted in the reader's browser.

const (
	lockIter     = 600_000 // OWASP 2023 recommendation for PBKDF2-HMAC-SHA256
	unlockIdle   = 15 * time.Minute
	unlockHeader = "X-Note-Unlock"
	minPassword  = 4
	maxSessions  = 512
)

var errWrongPassword = errors.New("密码不正确")

func deriveKey(password string, salt []byte, iter int) ([]byte, error) {
	return pbkdf2.Key(sha256.New, password, salt, iter, 32)
}

func newGCM(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func noteAAD(id string) []byte { return []byte("dashbord-note:" + id) }

// seal returns nonce || ciphertext || tag.
func seal(key, plain, aad []byte) ([]byte, error) {
	g, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, plain, aad), nil
}

func unseal(key, sealed, aad []byte) ([]byte, error) {
	g, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < g.NonceSize()+g.Overhead() {
		return nil, errors.New("加密数据已损坏")
	}
	out, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], aad)
	if err != nil {
		return nil, errWrongPassword
	}
	return out, nil
}

// lockNote seals content for note id under a fresh salt and returns the lock and its key.
func lockNote(id, password, content string) (store.NoteLock, []byte, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return store.NoteLock{}, nil, err
	}
	key, err := deriveKey(password, salt, lockIter)
	if err != nil {
		return store.NoteLock{}, nil, err
	}
	sealed, err := seal(key, []byte(content), noteAAD(id))
	if err != nil {
		return store.NoteLock{}, nil, err
	}
	return store.NoteLock{Salt: salt, Iter: lockIter, Sealed: sealed}, key, nil
}

// openLock derives the key from password and decrypts the note.
func openLock(id, password string, l *store.NoteLock) (string, []byte, error) {
	key, err := deriveKey(password, l.Salt, l.Iter)
	if err != nil {
		return "", nil, err
	}
	plain, err := unseal(key, l.Sealed, noteAAD(id))
	if err != nil {
		return "", nil, err
	}
	return string(plain), key, nil
}

// ---------------------------------------------------------------- unlock sessions

type unlockSession struct {
	noteID string
	key    []byte
	last   time.Time
}

type unlockSessions struct {
	mu sync.Mutex
	m  map[string]*unlockSession
	// failures throttles password guessing per note.
	failures map[string]*failState
	now      func() time.Time
}

type failState struct {
	n     int
	until time.Time
}

func newUnlockSessions() *unlockSessions {
	return &unlockSessions{m: map[string]*unlockSession{}, failures: map[string]*failState{}, now: time.Now}
}

func (s *unlockSessions) open(noteID string, key []byte) string {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	var oldest string
	for t, v := range s.m {
		if now.Sub(v.last) > unlockIdle {
			delete(s.m, t)
		} else if oldest == "" || v.last.Before(s.m[oldest].last) {
			oldest = t
		}
	}
	if len(s.m) >= maxSessions && oldest != "" {
		delete(s.m, oldest)
	}
	s.m[tok] = &unlockSession{noteID: noteID, key: key, last: now}
	delete(s.failures, noteID)
	return tok
}

// key returns the note key for a live token and extends its idle timeout.
func (s *unlockSessions) key(tok, noteID string) []byte {
	if tok == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[tok]
	if !ok || v.noteID != noteID {
		return nil
	}
	if s.now().Sub(v.last) > unlockIdle {
		delete(s.m, tok)
		return nil
	}
	v.last = s.now()
	return v.key
}

func (s *unlockSessions) drop(tok string) {
	s.mu.Lock()
	delete(s.m, tok)
	s.mu.Unlock()
}

// dropNote ends every session of a note (password changed or removed).
func (s *unlockSessions) dropNote(noteID string) {
	s.mu.Lock()
	for t, v := range s.m {
		if v.noteID == noteID {
			delete(s.m, t)
		}
	}
	s.mu.Unlock()
}

// allow reports whether another password attempt is allowed now.
func (s *unlockSessions) allow(noteID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if f := s.failures[noteID]; f != nil && s.now().Before(f.until) {
		return fmt.Errorf("密码错误次数过多，请 %d 秒后再试", int(f.until.Sub(s.now()).Seconds())+1)
	}
	return nil
}

// failed records a wrong password; from the 5th miss on, attempts are paused for a growing while.
func (s *unlockSessions) failed(noteID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f := s.failures[noteID]
	if f == nil {
		f = &failState{}
		s.failures[noteID] = f
	}
	f.n++
	if f.n >= 5 {
		d := time.Duration(f.n-4) * 30 * time.Second
		if d > 15*time.Minute {
			d = 15 * time.Minute
		}
		f.until = s.now().Add(d)
	}
}

// ---------------------------------------------------------------- note access

// errLocked asks the browser to unlock the note again.
var errLocked = errors.New("笔记已锁定，请输入密码解锁")

// noteContent returns the note's Markdown and, for a locked note, the key of the caller's live
// unlock session. A locked note without one yields errLocked.
func (m *Module) noteContent(r *http.Request, n *store.Note) (string, []byte, error) {
	if !n.Locked {
		return n.Content, nil, nil
	}
	key := m.unlock.key(r.Header.Get(unlockHeader), n.ID)
	if key == nil {
		return "", nil, errLocked
	}
	l, err := m.st.GetNoteLock(n.ID)
	if err != nil {
		return "", nil, err
	}
	if l == nil {
		return "", nil, errors.New("笔记已不再加密，请刷新")
	}
	plain, err := unseal(key, l.Sealed, noteAAD(n.ID))
	if err != nil {
		// Password changed elsewhere: the old session can no longer read the note.
		return "", nil, errLocked
	}
	return string(plain), key, nil
}

func writeLockErr(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errLocked):
		httpx.WriteErr(w, http.StatusLocked, err)
	case errors.Is(err, store.ErrNotFound):
		httpx.WriteErr(w, http.StatusNotFound, err)
	default:
		httpx.WriteErr(w, http.StatusBadRequest, err)
	}
}

func validPassword(p string) error {
	if utf8.RuneCountInString(p) < minPassword {
		return fmt.Errorf("密码至少 %d 位", minPassword)
	}
	if len(p) > 1024 {
		return errors.New("密码过长")
	}
	return nil
}

type unlockedNote struct {
	Token string      `json:"token"`
	Note  *store.Note `json:"note"`
}

// POST /notes/{id}/lock {password} — set a password on an unlocked note.
func (m *Module) handleLock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validPassword(in.Password); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, err := m.st.GetNote(id)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if n.Locked {
		httpx.WriteErr(w, http.StatusConflict, errors.New("这篇笔记已经设置了密码"))
		return
	}
	l, key, err := lockNote(id, in.Password, n.Content)
	if err == nil {
		err = m.st.SetNoteLock(id, l)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	n.Locked, n.Unlocked = true, true
	tok := m.unlock.open(id, key)
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, unlockedNote{Token: tok, Note: n})
}

// checkPassword verifies password against a locked note, with throttling.
func (m *Module) checkPassword(id, password string) (*store.Note, string, []byte, error) {
	n, err := m.st.GetNote(id)
	if err != nil {
		return nil, "", nil, err
	}
	l, err := m.st.GetNoteLock(id)
	if err != nil {
		return nil, "", nil, err
	}
	if l == nil {
		return nil, "", nil, errors.New("这篇笔记没有设置密码")
	}
	if err := m.unlock.allow(id); err != nil {
		return nil, "", nil, err
	}
	plain, key, err := openLock(id, password, l)
	if err != nil {
		m.unlock.failed(id)
		return nil, "", nil, err
	}
	n.Content, n.Unlocked = plain, true
	return n, plain, key, nil
}

// POST /notes/{id}/unlock {password}
func (m *Module) handleUnlock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, _, key, err := m.checkPassword(id, in.Password)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, unlockedNote{Token: m.unlock.open(id, key), Note: n})
}

// POST /notes/{id}/password {password, new_password}
func (m *Module) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Password    string `json:"password"`
		NewPassword string `json:"new_password"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	if err := validPassword(in.NewPassword); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, plain, _, err := m.checkPassword(id, in.Password)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	l, key, err := lockNote(id, in.NewPassword, plain)
	if err == nil {
		err = m.st.SetNoteLock(id, l)
	}
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.unlock.dropNote(id)
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, unlockedNote{Token: m.unlock.open(id, key), Note: n})
}

// POST /notes/{id}/lock/remove {password} — store the note in plain text again.
func (m *Module) handleRemoveLock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	n, plain, _, err := m.checkPassword(id, in.Password)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if err := m.st.ClearNoteLock(id, plain); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	m.unlock.dropNote(id)
	n.Locked, n.Unlocked = false, false
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, n)
}

// POST /notes/{id}/relock — end the caller's unlock session now.
func (m *Module) handleRelock(w http.ResponseWriter, r *http.Request) {
	m.unlock.drop(r.Header.Get(unlockHeader))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// POST /notes/{id}/touch — keeps an unlock session alive while the reader is active.
func (m *Module) handleTouch(w http.ResponseWriter, r *http.Request) {
	if m.unlock.key(r.Header.Get(unlockHeader), chi.URLParam(r, "id")) == nil {
		httpx.WriteErr(w, http.StatusLocked, errLocked)
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"ok": true})
}
