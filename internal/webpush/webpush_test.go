package webpush

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// browser plays the user agent: its key pair and auth secret, and the RFC 8291 decryption.
type browser struct {
	priv *ecdh.PrivateKey
	auth []byte
}

func newBrowser(t *testing.T) (*browser, Subscription) {
	t.Helper()
	priv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	auth := make([]byte, 16)
	_, _ = rand.Read(auth)
	var sub Subscription
	sub.Endpoint = "https://push.example.com/send/abc"
	sub.Keys.P256dh = b64.EncodeToString(priv.PublicKey().Bytes())
	sub.Keys.Auth = b64.EncodeToString(auth)
	return &browser{priv: priv, auth: auth}, sub
}

func (b *browser) decrypt(t *testing.T, body []byte) []byte {
	t.Helper()
	salt := body[:16]
	if rs := binary.BigEndian.Uint32(body[16:20]); rs != recordSize {
		t.Fatalf("record size = %d", rs)
	}
	idlen := int(body[20])
	asPubRaw := body[21 : 21+idlen]
	ct := body[21+idlen:]
	asPub, err := ecdh.P256().NewPublicKey(asPubRaw)
	if err != nil {
		t.Fatal(err)
	}
	shared, err := b.priv.ECDH(asPub)
	if err != nil {
		t.Fatal(err)
	}
	cek, nonce, err := deriveKeys(shared, b.auth, b.priv.PublicKey().Bytes(), asPubRaw, salt)
	if err != nil {
		t.Fatal(err)
	}
	block, _ := aes.NewCipher(cek)
	gcm, _ := cipher.NewGCM(block)
	plain, err := gcm.Open(nil, nonce, ct, nil)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if plain[len(plain)-1] != 0x02 {
		t.Fatalf("missing last-record delimiter")
	}
	return plain[:len(plain)-1]
}

func TestEncryptRoundTrip(t *testing.T) {
	b, sub := newBrowser(t)
	msg := []byte(`{"title":"日程提醒：周会","body":"10 分钟后开始"}`)
	body, err := Encrypt(sub, msg)
	if err != nil {
		t.Fatal(err)
	}
	if got := b.decrypt(t, body); string(got) != string(msg) {
		t.Fatalf("decrypted %q", got)
	}
	// Fresh salt and ephemeral key each time.
	body2, _ := Encrypt(sub, msg)
	if string(body[:16]) == string(body2[:16]) {
		t.Fatal("salt reused")
	}
}

func TestVAPIDTokenVerifies(t *testing.T) {
	keys, err := GenerateKeys()
	if err != nil {
		t.Fatal(err)
	}
	tok, err := vapidJWT(keys, "https://push.example.com", "https://dash.example.com", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("token %q", tok)
	}
	var claims map[string]any
	raw, _ := b64.DecodeString(parts[1])
	_ = json.Unmarshal(raw, &claims)
	if claims["aud"] != "https://push.example.com" || claims["sub"] != "https://dash.example.com" {
		t.Fatalf("claims %v", claims)
	}
	pubRaw, _ := b64.DecodeString(keys.Public)
	pub, err := ecdsa.ParseUncompressedPublicKey(elliptic.P256(), pubRaw)
	if err != nil {
		t.Fatal(err)
	}
	sig, _ := b64.DecodeString(parts[2])
	h := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if !ecdsa.Verify(pub, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("signature does not verify with the public key")
	}
}

func TestValidate(t *testing.T) {
	_, sub := newBrowser(t)
	if err := sub.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := sub
	bad.Endpoint = "http://push.example.com/x"
	if bad.Validate() == nil {
		t.Error("plain http endpoint accepted")
	}
	bad = sub
	bad.Keys.Auth = "short"
	if bad.Validate() == nil {
		t.Error("bad auth accepted")
	}
}

func TestSendDeliversAndReportsGone(t *testing.T) {
	b, sub := newBrowser(t)
	keys, _ := GenerateKeys()
	var got []byte
	var hdr http.Header
	gone := false
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gone {
			w.WriteHeader(http.StatusGone)
			return
		}
		hdr = r.Header.Clone()
		got, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusCreated)
	}))
	defer srv.Close()
	sub.Endpoint = srv.URL + "/push/1"
	s := &Sender{Keys: keys, Subject: "https://dash.example.com", Client: srv.Client()}

	if err := s.Send(context.Background(), sub, Message{Title: "测试", URL: "/#m/agenda"}, time.Hour); err != nil {
		t.Fatal(err)
	}
	if hdr.Get("Content-Encoding") != "aes128gcm" || hdr.Get("TTL") != "3600" || !strings.HasPrefix(hdr.Get("Authorization"), "vapid t=") {
		t.Fatalf("headers %v", hdr)
	}
	var m Message
	if err := json.Unmarshal(b.decrypt(t, got), &m); err != nil || m.Title != "测试" || m.URL != "/#m/agenda" {
		t.Fatalf("message %+v %v", m, err)
	}
	gone = true
	if err := s.Send(context.Background(), sub, Message{Title: "x"}, time.Hour); !errors.Is(err, ErrGone) {
		t.Fatalf("410 = %v, want ErrGone", err)
	}
}
