// Package webpush sends Web Push messages (RFC 8030) with payload encryption (RFC 8291,
// aes128gcm) and VAPID authentication (RFC 8292), using only the standard library.
package webpush

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

var b64 = base64.RawURLEncoding

// decodeB64 accepts base64url with or without padding (browsers differ) and plain base64.
func decodeB64(s string) ([]byte, error) {
	s = strings.TrimRight(strings.TrimSpace(s), "=")
	if b, err := b64.DecodeString(s); err == nil {
		return b, nil
	}
	return base64.RawStdEncoding.DecodeString(s)
}

// Keys is a VAPID key pair: the private P-256 scalar and the uncompressed public point, base64url.
type Keys struct {
	Private string `json:"private"`
	Public  string `json:"public"`
}

// GenerateKeys creates a new VAPID key pair.
func GenerateKeys() (Keys, error) {
	k, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return Keys{}, err
	}
	return Keys{Private: b64.EncodeToString(k.Bytes()), Public: b64.EncodeToString(k.PublicKey().Bytes())}, nil
}

func (k Keys) signer() (*ecdsa.PrivateKey, error) {
	raw, err := decodeB64(k.Private)
	if err != nil {
		return nil, fmt.Errorf("VAPID 私钥格式错误: %w", err)
	}
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), raw)
}

// Subscription is what PushManager.subscribe() returns in the browser.
type Subscription struct {
	Endpoint string `json:"endpoint"`
	Keys     struct {
		P256dh string `json:"p256dh"`
		Auth   string `json:"auth"`
	} `json:"keys"`
}

// Validate checks the subscription fields (the endpoint is a public https URL; checked again at
// connect time by the caller's dialer).
func (s Subscription) Validate() error {
	u, err := url.Parse(s.Endpoint)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("推送订阅地址必须是 https URL")
	}
	if len(s.Endpoint) > 2048 {
		return errors.New("推送订阅地址过长")
	}
	pub, err := decodeB64(s.Keys.P256dh)
	if err != nil || len(pub) != 65 || pub[0] != 4 {
		return errors.New("推送订阅的 p256dh 公钥无效")
	}
	auth, err := decodeB64(s.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return errors.New("推送订阅的 auth 密钥无效")
	}
	return nil
}

const recordSize = 4096

// Encrypt produces an aes128gcm body for one subscription (RFC 8291 §3–4, single record).
func Encrypt(sub Subscription, payload []byte) ([]byte, error) {
	uaPubRaw, err := decodeB64(sub.Keys.P256dh)
	if err != nil {
		return nil, err
	}
	authSecret, err := decodeB64(sub.Keys.Auth)
	if err != nil {
		return nil, err
	}
	uaPub, err := ecdh.P256().NewPublicKey(uaPubRaw)
	if err != nil {
		return nil, fmt.Errorf("p256dh: %w", err)
	}
	asPriv, err := ecdh.P256().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	asPub := asPriv.PublicKey().Bytes()
	shared, err := asPriv.ECDH(uaPub)
	if err != nil {
		return nil, err
	}
	salt := make([]byte, 16)
	if _, err := io.ReadFull(rand.Reader, salt); err != nil {
		return nil, err
	}
	cek, nonce, err := deriveKeys(shared, authSecret, uaPubRaw, asPub, salt)
	if err != nil {
		return nil, err
	}
	if len(payload)+1+16 > recordSize-86 {
		return nil, errors.New("推送内容过长")
	}
	block, err := aes.NewCipher(cek)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain := append(append([]byte{}, payload...), 0x02) // last-record delimiter, no padding
	ct := gcm.Seal(nil, nonce, plain, nil)

	var body bytes.Buffer
	body.Write(salt)
	_ = binary.Write(&body, binary.BigEndian, uint32(recordSize))
	body.WriteByte(byte(len(asPub)))
	body.Write(asPub)
	body.Write(ct)
	return body.Bytes(), nil
}

// deriveKeys implements the RFC 8291 key schedule.
func deriveKeys(shared, authSecret, uaPub, asPub, salt []byte) (cek, nonce []byte, err error) {
	prkKey, err := hkdf.Extract(sha256.New, shared, authSecret)
	if err != nil {
		return nil, nil, err
	}
	keyInfo := "WebPush: info\x00" + string(uaPub) + string(asPub)
	ikm, err := hkdf.Expand(sha256.New, prkKey, keyInfo, 32)
	if err != nil {
		return nil, nil, err
	}
	prk, err := hkdf.Extract(sha256.New, ikm, salt)
	if err != nil {
		return nil, nil, err
	}
	if cek, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: aes128gcm\x00", 16); err != nil {
		return nil, nil, err
	}
	if nonce, err = hkdf.Expand(sha256.New, prk, "Content-Encoding: nonce\x00", 12); err != nil {
		return nil, nil, err
	}
	return cek, nonce, nil
}

// vapidJWT signs the ES256 token for the push service at aud (RFC 8292 §2).
func vapidJWT(k Keys, aud, subject string, now time.Time) (string, error) {
	priv, err := k.signer()
	if err != nil {
		return "", err
	}
	header := b64.EncodeToString([]byte(`{"typ":"JWT","alg":"ES256"}`))
	claims, _ := json.Marshal(map[string]any{"aud": aud, "exp": now.Add(12 * time.Hour).Unix(), "sub": subject})
	signing := header + "." + b64.EncodeToString(claims)
	h := sha256.Sum256([]byte(signing))
	r, s, err := ecdsa.Sign(rand.Reader, priv, h[:])
	if err != nil {
		return "", err
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return signing + "." + b64.EncodeToString(sig), nil
}

// ErrGone means the subscription expired or was revoked (HTTP 404/410): delete it.
var ErrGone = errors.New("推送订阅已失效")

// Message is one notification.
type Message struct {
	Title string `json:"title"`
	Body  string `json:"body,omitempty"`
	// URL opened when the notification is tapped (same origin path, e.g. "/#m/agenda").
	URL string `json:"url,omitempty"`
	// Tag replaces an earlier notification with the same tag instead of stacking.
	Tag string `json:"tag,omitempty"`
	// Snooze is sent back to /api/schedule/reminders/snooze by the notification's buttons.
	Snooze *SnoozeRef `json:"snooze,omitempty"`
}

// SnoozeRef identifies the reminder a notification shows.
type SnoozeRef struct {
	Link  any    `json:"link"`
	Title string `json:"title"`
}

// Sender posts encrypted messages to push services.
type Sender struct {
	Keys Keys
	// Subject identifies the sender to push services: "mailto:…" or an https URL.
	Subject string
	Client  *http.Client
}

// Send delivers msg to one subscription. TTL is how long the push service may hold it.
func (s *Sender) Send(ctx context.Context, sub Subscription, msg Message, ttl time.Duration) error {
	if err := sub.Validate(); err != nil {
		return err
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	body, err := Encrypt(sub, payload)
	if err != nil {
		return err
	}
	u, _ := url.Parse(sub.Endpoint)
	jwt, err := vapidJWT(s.Keys, u.Scheme+"://"+u.Host, s.Subject, time.Now())
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sub.Endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Content-Encoding", "aes128gcm")
	req.Header.Set("TTL", strconv.Itoa(int(ttl.Seconds())))
	req.Header.Set("Urgency", "high")
	req.Header.Set("Authorization", "vapid t="+jwt+", k="+s.Keys.Public)
	client := s.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	detail, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
	switch {
	case resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone:
		return ErrGone
	case resp.StatusCode >= 300:
		return fmt.Errorf("推送服务返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(detail)))
	}
	return nil
}
