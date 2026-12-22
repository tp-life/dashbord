package store

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
)

func TestConnectorSecretsMergeAndEncryption(t *testing.T) {
	st := openStoreForConnectorTest(t)
	c, err := st.GetConnector("proxyd")
	if err != nil || c.Enabled || len(c.Settings) != 0 {
		t.Fatalf("unconfigured connector should be empty+disabled: %+v %v", c, err)
	}
	if _, err := st.SaveConnector("proxyd", ConnectorInput{Enabled: true, Settings: map[string]string{"url": " http://127.0.0.1:19091 "}, Secrets: map[string]string{"password": "s3cret"}}); err != nil {
		t.Fatal(err)
	}
	// Empty secret keeps the stored one; settings are replaced.
	c, err = st.SaveConnector("proxyd", ConnectorInput{Enabled: true, Settings: map[string]string{"url": "http://127.0.0.1:29091"}, Secrets: map[string]string{"password": ""}})
	if err != nil || c.Secrets["password"] != "s3cret" || c.Settings["url"] != "http://127.0.0.1:29091" {
		t.Fatalf("merge failed: %+v %v", c, err)
	}
	var raw string
	if err := st.db.QueryRow(`SELECT config_enc FROM connectors WHERE id='proxyd'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "s3cret") || strings.Contains(raw, "29091") || !strings.HasPrefix(raw, encPrefix) {
		t.Fatalf("connector config must be encrypted at rest: %s", raw)
	}
	c, _ = st.SaveConnector("proxyd", ConnectorInput{Enabled: false, ClearSecrets: []string{"password"}})
	if c.Enabled || c.Secrets["password"] != "" {
		t.Fatalf("clear failed: %+v", c)
	}
}

func openStoreForConnectorTest(t *testing.T) *Store {
	t.Helper()
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := Open(filepath.Join(dir, "test.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}
