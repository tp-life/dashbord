package notes

import (
	"bytes"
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
	lockIter           = 600_000 // OWASP 2023 recommendation for PBKDF2-HMAC-SHA256
	unlockIdle         = 15 * time.Minute
	unlockHeader       = "X-Note-Unlock"
	parentUnlockHeader = "X-Note-Parent-Unlock"
	minPassword        = 4
	maxSessions        = 512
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

func lockAAD(id string, l *store.NoteLock) []byte {
	if l != nil && l.AADID != "" {
		return noteAAD(l.AADID)
	}
	return noteAAD(id)
}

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

// sealWithKey encrypts content for note id using an already-derived key and salt/iter parameters.
func sealWithKey(id string, key, salt []byte, iter int, content string) (store.NoteLock, error) {
	sealed, err := seal(key, []byte(content), noteAAD(id))
	if err != nil {
		return store.NoteLock{}, err
	}
	saltCopy := append([]byte(nil), salt...)
	return store.NoteLock{Salt: saltCopy, Iter: iter, Sealed: sealed}, nil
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
	l, err := sealWithKey(id, key, salt, lockIter, content)
	if err != nil {
		return store.NoteLock{}, nil, err
	}
	return l, key, nil
}

// DecryptNoteLock attempts to decrypt a password-protected note's ciphertext using password.
// Exported for in-process callers (such as the daily planner's incremental note memory engine).
func DecryptNoteLock(noteID string, l *store.NoteLock, password string) (string, error) {
	if l == nil || l.Iter <= 0 || len(l.Salt) == 0 || len(l.Sealed) == 0 {
		return "", errors.New("笔记未加密或加密数据无效")
	}
	if password == "" {
		return "", errWrongPassword
	}
	key, err := deriveKey(password, l.Salt, l.Iter)
	if err != nil {
		return "", err
	}
	plain, err := unseal(key, l.Sealed, lockAAD(noteID, l))
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// LockNoteForTest seals an existing unlocked note with password using the production PBKDF2 + AES-GCM path.
func (m *Module) LockNoteForTest(noteID, password string) error {
	n, err := m.st.GetNote(noteID)
	if err != nil {
		return err
	}
	l, _, err := lockNote(noteID, password, n.Content)
	if err != nil {
		return err
	}
	return m.st.SetNoteLock(noteID, l)
}

// openLock derives the key from password and decrypts the note.
func openLock(id, password string, l *store.NoteLock) (string, []byte, error) {
	key, err := deriveKey(password, l.Salt, l.Iter)
	if err != nil {
		return "", nil, err
	}
	plain, err := unseal(key, l.Sealed, lockAAD(id, l))
	if err != nil {
		return "", nil, err
	}
	return string(plain), key, nil
}

// decryptChildLock tries to open childLock with the parent's password; when salt and iter match
// the parent lock it reuses parentKey without re-running PBKDF2.
func decryptChildLock(id, password string, parentKey []byte, parentLock, childLock *store.NoteLock) (string, error) {
	if childLock == nil {
		return "", errors.New("not locked")
	}
	if parentLock != nil && childLock.Iter == parentLock.Iter && bytes.Equal(childLock.Salt, parentLock.Salt) {
		plain, err := unseal(parentKey, childLock.Sealed, lockAAD(id, childLock))
		if err != nil {
			return "", err
		}
		return string(plain), nil
	}
	plain, _, err := openLock(id, password, childLock)
	return plain, err
}

// ---------------------------------------------------------------- unlock sessions

type unlockSession struct {
	keys map[string][]byte
	last time.Time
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
	return s.openMany(map[string][]byte{noteID: key}, noteID)
}

func (s *unlockSessions) openMany(keys map[string][]byte, primaryID string) string {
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
	cp := make(map[string][]byte, len(keys))
	for k, v := range keys {
		cp[k] = v
	}
	s.m[tok] = &unlockSession{keys: cp, last: now}
	if primaryID != "" {
		delete(s.failures, primaryID)
	}
	return tok
}

// addNote grants an existing live unlock session access to an additional note (e.g. a newly
// created or moved child under an unlocked locked parent).
func (s *unlockSessions) addNote(tok, noteID string, key []byte) bool {
	if tok == "" || noteID == "" || len(key) == 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[tok]
	if !ok {
		return false
	}
	if s.now().Sub(v.last) > unlockIdle {
		delete(s.m, tok)
		return false
	}
	v.keys[noteID] = key
	v.last = s.now()
	return true
}

// key returns the note key for a live token and extends its idle timeout.
func (s *unlockSessions) key(tok, noteID string) []byte {
	if tok == "" {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.m[tok]
	if !ok {
		return nil
	}
	if s.now().Sub(v.last) > unlockIdle {
		delete(s.m, tok)
		return nil
	}
	k := v.keys[noteID]
	if k == nil {
		return nil
	}
	v.last = s.now()
	return k
}

func (s *unlockSessions) drop(tok string) {
	s.mu.Lock()
	delete(s.m, tok)
	s.mu.Unlock()
}

// dropNote ends every session's access to a note (password changed or removed).
func (s *unlockSessions) dropNote(noteID string) {
	s.dropNotes([]string{noteID})
}

// dropNotes ends every session's access to all given note IDs.
func (s *unlockSessions) dropNotes(noteIDs []string) {
	if len(noteIDs) == 0 {
		return
	}
	s.mu.Lock()
	for t, v := range s.m {
		for _, id := range noteIDs {
			delete(v.keys, id)
		}
		if len(v.keys) == 0 {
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
	plain, err := unseal(key, l.Sealed, lockAAD(n.ID, l))
	if err != nil {
		// Password changed elsewhere: the old session can no longer read the note.
		return "", nil, errLocked
	}
	return string(plain), key, nil
}

// recoverLegacyLockAAD attempts to decrypt a legacy sync conflict copy whose lock_data was sealed
// under the original note's ID as AAD before lock_aad existed. On success it persists lock_aad so
// future reads, unlocks and syncs work directly without fallback.
func (m *Module) recoverLegacyLockAAD(id string, key []byte, l *store.NoteLock) (string, bool) {
	if l == nil || l.AADID != "" || len(key) == 0 {
		return "", false
	}
	seen := map[string]bool{id: true}
	var cands []string
	if orig, err := m.st.FindConflictOriginNoteID(id); err == nil && orig != "" && !seen[orig] {
		seen[orig] = true
		cands = append(cands, orig)
	}
	if ids, err := m.st.ListNoteIDsByLockSalt(id, l.Iter, l.Salt); err == nil {
		for _, cid := range ids {
			if cid != "" && !seen[cid] {
				seen[cid] = true
				cands = append(cands, cid)
			}
		}
	}
	for _, cid := range cands {
		plain, err := unseal(key, l.Sealed, noteAAD(cid))
		if err == nil {
			l.AADID = cid
			_ = m.st.SetNoteLockAAD(id, cid)
			return string(plain), true
		}
	}
	return "", false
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
	Token   string      `json:"token"`
	Note    *store.Note `json:"note"`
	NoteIDs []string    `json:"note_ids,omitempty"`
}

// POST /notes/{id}/lock {password} — set a password on an unlocked note and all unlocked descendants.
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
	subtreeIDs, err := m.st.NoteSubtreeIDs(id)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	rootLock, key, err := lockNote(id, in.Password, n.Content)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	locks := map[string]store.NoteLock{id: rootLock}
	plainsByID := map[string]string{id: n.Content}
	sessionKeys := map[string][]byte{id: key}
	unlockedIDs := []string{id}
	for _, nid := range subtreeIDs {
		if nid == id {
			continue
		}
		sub, err := m.st.GetNote(nid)
		if err != nil || sub.Locked {
			// Already-locked descendants keep their existing independent encryption.
			continue
		}
		subLock, err := sealWithKey(nid, key, rootLock.Salt, rootLock.Iter, sub.Content)
		if err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		locks[nid] = subLock
		plainsByID[nid] = sub.Content
		sessionKeys[nid] = key
		unlockedIDs = append(unlockedIDs, nid)
	}
	if err := m.st.SetNoteLocks(locks); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for nid, k := range sessionKeys {
		m.sealPlainRevisions(nid, k)
		m.sealPlainDiagrams(nid, plainsByID[nid], k, rootLock.Salt, rootLock.Iter)
		m.indexSealedNote(nid, k)
	}
	n.Locked, n.Unlocked = true, true
	tok := m.unlock.openMany(sessionKeys, id)
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, unlockedNote{Token: tok, Note: n, NoteIDs: unlockedIDs})
}

// checkPassword verifies password against a locked note, with throttling.
func (m *Module) checkPassword(id, password string) (*store.Note, string, []byte, *store.NoteLock, error) {
	n, err := m.st.GetNote(id)
	if err != nil {
		return nil, "", nil, nil, err
	}
	l, err := m.st.GetNoteLock(id)
	if err != nil {
		return nil, "", nil, nil, err
	}
	if l == nil {
		return nil, "", nil, nil, errors.New("这篇笔记没有设置密码")
	}
	if err := m.unlock.allow(id); err != nil {
		return nil, "", nil, nil, err
	}
	key, err := deriveKey(password, l.Salt, l.Iter)
	if err != nil {
		return nil, "", nil, nil, err
	}
	plainBytes, err := unseal(key, l.Sealed, lockAAD(id, l))
	var plain string
	if err != nil {
		if recovered, ok := m.recoverLegacyLockAAD(id, key, l); ok {
			plain = recovered
			err = nil
		}
	} else {
		plain = string(plainBytes)
	}
	if err != nil {
		m.unlock.failed(id)
		return nil, "", nil, nil, err
	}
	n.Content, n.Unlocked = plain, true
	return n, plain, key, l, nil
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
	n, _, key, rootLock, err := m.checkPassword(id, in.Password)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	sessionKeys := map[string][]byte{id: key}
	unlockedIDs := []string{id}
	toSeal := map[string]store.NoteLock{}
	toSealPlains := map[string]string{}
	if subtreeIDs, err := m.st.NoteSubtreeIDs(id); err == nil {
		for _, nid := range subtreeIDs {
			if nid == id {
				continue
			}
			sub, err := m.st.GetNote(nid)
			if err != nil {
				continue
			}
			if !sub.Locked {
				// Auto-heal legacy unencrypted children under a locked parent using the parent's key.
				if subLock, err := sealWithKey(nid, key, rootLock.Salt, rootLock.Iter, sub.Content); err == nil {
					toSeal[nid] = subLock
					toSealPlains[nid] = sub.Content
					sessionKeys[nid] = key
					unlockedIDs = append(unlockedIDs, nid)
				}
				continue
			}
			subLock, err := m.st.GetNoteLock(nid)
			if err != nil || subLock == nil {
				continue
			}
			if subLock.Iter == rootLock.Iter && bytes.Equal(subLock.Salt, rootLock.Salt) {
				if _, err := unseal(key, subLock.Sealed, lockAAD(nid, subLock)); err == nil {
					sessionKeys[nid] = key
					unlockedIDs = append(unlockedIDs, nid)
				} else if _, ok := m.recoverLegacyLockAAD(nid, key, subLock); ok {
					sessionKeys[nid] = key
					unlockedIDs = append(unlockedIDs, nid)
				}
			}
		}
	}
	if len(toSeal) > 0 {
		if err := m.st.SetNoteLocks(toSeal); err != nil {
			httpx.WriteErr(w, http.StatusInternalServerError, err)
			return
		}
		for nid := range toSeal {
			m.sealPlainRevisions(nid, key)
			m.sealPlainDiagrams(nid, toSealPlains[nid], key, rootLock.Salt, rootLock.Iter)
		}
		m.changed(id)
	}
	for nid, k := range sessionKeys {
		m.indexSealedNote(nid, k)
	}
	httpx.WriteJSON(w, http.StatusOK, unlockedNote{Token: m.unlock.openMany(sessionKeys, id), Note: n, NoteIDs: unlockedIDs})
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
	n, plain, oldKey, oldLock, err := m.checkPassword(id, in.Password)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	newRootLock, newKey, err := lockNote(id, in.NewPassword, plain)
	if err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	locks := map[string]store.NoteLock{id: newRootLock}
	plainsByID := map[string]string{id: plain}
	sessionKeys := map[string][]byte{id: newKey}
	oldKeys := map[string][]byte{id: oldKey}
	unlockedIDs := []string{id}
	dropIDs := []string{id}
	if subtreeIDs, err := m.st.NoteSubtreeIDs(id); err == nil {
		for _, nid := range subtreeIDs {
			if nid == id {
				continue
			}
			sub, err := m.st.GetNote(nid)
			if err != nil {
				continue
			}
			var subPlain string
			var subOldKey []byte
			if !sub.Locked {
				subPlain = sub.Content
			} else {
				subLock, err := m.st.GetNoteLock(nid)
				if err != nil || subLock == nil {
					continue
				}
				subPlain, err = decryptChildLock(nid, in.Password, oldKey, oldLock, subLock)
				if err == nil {
					if subLock.Iter == oldLock.Iter && bytes.Equal(subLock.Salt, oldLock.Salt) {
						subOldKey = oldKey
					} else if dk, derr := deriveKey(in.Password, subLock.Salt, subLock.Iter); derr == nil {
						subOldKey = dk
					}
				}
				if err != nil && subLock.AADID == "" && subLock.Iter == oldLock.Iter && bytes.Equal(subLock.Salt, oldLock.Salt) {
					if recovered, ok := m.recoverLegacyLockAAD(nid, oldKey, subLock); ok {
						subPlain, err = recovered, nil
						subOldKey = oldKey
					}
				}
				if err != nil {
					// Child uses a different independent password: leave it alone.
					continue
				}
			}
			reLock, err := sealWithKey(nid, newKey, newRootLock.Salt, newRootLock.Iter, subPlain)
			if err != nil {
				httpx.WriteErr(w, http.StatusInternalServerError, err)
				return
			}
			locks[nid] = reLock
			plainsByID[nid] = subPlain
			sessionKeys[nid] = newKey
			if subOldKey != nil {
				oldKeys[nid] = subOldKey
			}
			unlockedIDs = append(unlockedIDs, nid)
			dropIDs = append(dropIDs, nid)
		}
	}
	if err := m.st.SetNoteLocks(locks); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for nid := range locks {
		m.reencryptRevisions(nid, oldKeys[nid], newKey)
		m.reencryptDiagrams(nid, plainsByID[nid], oldKeys[nid], newKey, newRootLock.Salt, newRootLock.Iter)
		m.indexSealedNote(nid, newKey)
	}
	m.unlock.dropNotes(dropIDs)
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, unlockedNote{Token: m.unlock.openMany(sessionKeys, id), Note: n, NoteIDs: unlockedIDs})
}

// POST /notes/{id}/lock/remove {password} — store the note (and descendants sharing the password) in plain text again.
func (m *Module) handleRemoveLock(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	var in struct {
		Password string `json:"password"`
	}
	if err := decode(w, r, &in); err != nil {
		httpx.WriteErr(w, http.StatusBadRequest, err)
		return
	}
	cur, err := m.st.GetNote(id)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	if cur.ParentID != "" {
		if anc, err := m.st.FindLockedAncestor(cur.ParentID); err == nil && anc != nil {
			httpx.WriteErr(w, http.StatusBadRequest, errors.New("上级笔记已加密，请先移除上级笔记的密码或将此页面移出后再移除密码"))
			return
		}
	}
	n, plain, oldKey, oldLock, err := m.checkPassword(id, in.Password)
	if err != nil {
		writeLockErr(w, err)
		return
	}
	plains := map[string]string{id: plain}
	oldKeys := map[string][]byte{id: oldKey}
	dropIDs := []string{id}
	if subtreeIDs, err := m.st.NoteSubtreeIDs(id); err == nil {
		for _, nid := range subtreeIDs {
			if nid == id {
				continue
			}
			sub, err := m.st.GetNote(nid)
			if err != nil || !sub.Locked {
				continue
			}
			subLock, err := m.st.GetNoteLock(nid)
			if err != nil || subLock == nil {
				continue
			}
			subPlain, err := decryptChildLock(nid, in.Password, oldKey, oldLock, subLock)
			var subOldKey []byte
			if err == nil {
				if subLock.Iter == oldLock.Iter && bytes.Equal(subLock.Salt, oldLock.Salt) {
					subOldKey = oldKey
				} else if dk, derr := deriveKey(in.Password, subLock.Salt, subLock.Iter); derr == nil {
					subOldKey = dk
				}
			}
			if err != nil && subLock.AADID == "" && subLock.Iter == oldLock.Iter && bytes.Equal(subLock.Salt, oldLock.Salt) {
				if recovered, ok := m.recoverLegacyLockAAD(nid, oldKey, subLock); ok {
					subPlain, err = recovered, nil
					subOldKey = oldKey
				}
			}
			if err != nil {
				// Child uses a different independent password: keep it locked.
				continue
			}
			plains[nid] = subPlain
			if subOldKey != nil {
				oldKeys[nid] = subOldKey
			}
			dropIDs = append(dropIDs, nid)
		}
	}
	if err := m.st.ClearNoteLocks(plains); err != nil {
		httpx.WriteErr(w, http.StatusInternalServerError, err)
		return
	}
	for nid, okKey := range oldKeys {
		m.unsealRevisions(nid, okKey)
		m.unsealDiagrams(nid, plains[nid], okKey)
	}
	m.unlock.dropNotes(dropIDs)
	n.Locked, n.Unlocked = false, false
	m.changed(id)
	httpx.WriteJSON(w, http.StatusOK, n)
}

// ancestorUnlockKey verifies that tok holds a valid live key for a locked ancestor note.
func (m *Module) ancestorUnlockKey(tok, ancID string) ([]byte, *store.NoteLock, error) {
	key := m.unlock.key(tok, ancID)
	if key == nil {
		return nil, nil, errLocked
	}
	l, err := m.st.GetNoteLock(ancID)
	if err != nil {
		return nil, nil, err
	}
	if l == nil {
		return nil, nil, errors.New("上级笔记已不再加密，请刷新")
	}
	if _, err := unseal(key, l.Sealed, lockAAD(ancID, l)); err != nil {
		return nil, nil, errLocked
	}
	return key, l, nil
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

func (m *Module) sealPlainRevisions(noteID string, key []byte) {
	if len(key) == 0 {
		return
	}
	_ = m.st.TransformNoteRevisions(noteID, func(plain string, sealed []byte) (string, []byte, bool, error) {
		if len(sealed) > 0 {
			return "", nil, false, nil
		}
		ciph, err := seal(key, []byte(plain), noteAAD(noteID))
		if err != nil {
			return "", nil, false, err
		}
		return "", ciph, true, nil
	})
}

func (m *Module) reencryptRevisions(noteID string, oldKey, newKey []byte) {
	if len(newKey) == 0 {
		return
	}
	_ = m.st.TransformNoteRevisions(noteID, func(plain string, sealed []byte) (string, []byte, bool, error) {
		if len(sealed) == 0 {
			ciph, err := seal(newKey, []byte(plain), noteAAD(noteID))
			if err != nil {
				return "", nil, false, err
			}
			return "", ciph, true, nil
		}
		if len(oldKey) == 0 {
			return "", nil, false, nil
		}
		dec, err := unseal(oldKey, sealed, noteAAD(noteID))
		if err != nil {
			return "", nil, false, nil
		}
		ciph, err := seal(newKey, dec, noteAAD(noteID))
		if err != nil {
			return "", nil, false, err
		}
		return "", ciph, true, nil
	})
}

func (m *Module) unsealRevisions(noteID string, oldKey []byte) {
	if len(oldKey) == 0 {
		return
	}
	_ = m.st.TransformNoteRevisions(noteID, func(plain string, sealed []byte) (string, []byte, bool, error) {
		if len(sealed) == 0 {
			return "", nil, false, nil
		}
		dec, err := unseal(oldKey, sealed, noteAAD(noteID))
		if err != nil {
			return "", nil, false, nil
		}
		return string(dec), nil, true, nil
	})
}
