package push

import (
	"encoding/json"
	"time"

	wbstore "github.com/tp-life/workbench/store"
)

// Web Push for schedule reminders (phone notifications from the server instance).
//
// Multi-device sync policy (AGENTS.md 1.1-3 — explicitly excluded):
//   - push_subscriptions: a subscription is issued by one browser for this server's VAPID key; it is
//     useless to any other instance (and must not make two servers notify the same phone).
//   - push_vapid (app_settings, encrypted): this instance's private signing key — a local key, never
//     exported. The preferences adapter only syncs its explicit entity list, which excludes it.

const pushVAPIDKey = "push_vapid"

// PushSubscription is one browser that receives notifications.
type PushSubscription struct {
	Endpoint  string     `json:"endpoint"`
	P256dh    string     `json:"p256dh"`
	Auth      string     `json:"auth"`
	Label     string     `json:"label"`
	CreatedAt time.Time  `json:"created_at"`
	LastOKAt  *time.Time `json:"last_ok_at,omitempty"`
	LastError string     `json:"last_error,omitempty"`
}

// PushKeys is the VAPID key pair (base64url), see webpush.
type PushKeys struct {
	Private string `json:"private"`
	Public  string `json:"public"`
}

// Store is the push module's data access over the host kernel store.
type Store struct {
	wb *wbstore.Store
}

// NewStore binds the push store to the host kernel's *wbstore.Store.
func NewStore(wb *wbstore.Store) *Store { return &Store{wb: wb} }

// GetPushKeys returns the stored VAPID keys (zero value when none yet).
func (s *Store) GetPushKeys() (PushKeys, error) {
	var k PushKeys
	raw, ok, err := s.wb.GetSealedSetting(pushVAPIDKey)
	if err != nil || !ok || raw == "" {
		return k, err
	}
	err = json.Unmarshal([]byte(raw), &k)
	return k, err
}

// SavePushKeys stores the VAPID key pair encrypted; local only (never synced).
func (s *Store) SavePushKeys(k PushKeys) error {
	raw, err := json.Marshal(k)
	if err != nil {
		return err
	}
	return s.wb.SyncPutSealedSetting(pushVAPIDKey, string(raw))
}

// UpsertPushSubscription stores a subscription (a browser re-subscribing refreshes its keys).
func (s *Store) UpsertPushSubscription(p PushSubscription) error {
	_, err := s.wb.DB().Exec(`INSERT INTO push_subscriptions(endpoint, p256dh, auth, label, created_at) VALUES(?,?,?,?,?)
ON CONFLICT(endpoint) DO UPDATE SET p256dh=excluded.p256dh, auth=excluded.auth, label=excluded.label, last_error=''`,
		p.Endpoint, p.P256dh, p.Auth, p.Label, time.Now().UTC())
	return err
}

func (s *Store) DeletePushSubscription(endpoint string) error {
	_, err := s.wb.DB().Exec(`DELETE FROM push_subscriptions WHERE endpoint=?`, endpoint)
	return err
}

func (s *Store) ListPushSubscriptions() ([]PushSubscription, error) {
	rows, err := s.wb.DB().Query(`SELECT endpoint, p256dh, auth, label, created_at, last_ok_at, last_error FROM push_subscriptions ORDER BY created_at`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PushSubscription
	for rows.Next() {
		var p PushSubscription
		if err := rows.Scan(&p.Endpoint, &p.P256dh, &p.Auth, &p.Label, &p.CreatedAt, &p.LastOKAt, &p.LastError); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// MarkPushResult records the outcome of the latest delivery to a subscription.
func (s *Store) MarkPushResult(endpoint string, sendErr error) error {
	if sendErr == nil {
		_, err := s.wb.DB().Exec(`UPDATE push_subscriptions SET last_ok_at=?, last_error='' WHERE endpoint=?`, time.Now().UTC(), endpoint)
		return err
	}
	msg := sendErr.Error()
	if r := []rune(msg); len(r) > 300 {
		msg = string(r[:300])
	}
	_, err := s.wb.DB().Exec(`UPDATE push_subscriptions SET last_error=? WHERE endpoint=?`, msg, endpoint)
	return err
}
