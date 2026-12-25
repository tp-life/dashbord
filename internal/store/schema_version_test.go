package store_test

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/store"
	"github.com/tp-life/workbench/crypto"
)

const fingerprintFile = "testdata/schema_fingerprint.txt"

// TestSchemaFingerprint fails when migrate() changes the schema without bumping SchemaVersion.
// After bumping it, refresh the record with: UPDATE_SCHEMA_FINGERPRINT=1 go test ./internal/store -run TestSchemaFingerprint
func TestSchemaFingerprint(t *testing.T) {
	st := openTestStore(t)
	fp, err := st.SchemaFingerprint()
	if err != nil {
		t.Fatal(err)
	}
	got := fmt.Sprintf("%d %s", store.SchemaVersion, fp)
	if os.Getenv("UPDATE_SCHEMA_FINGERPRINT") != "" {
		if err := os.WriteFile(fingerprintFile, []byte(got+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(fingerprintFile)
	if err != nil {
		t.Fatalf("read %s: %v (run with UPDATE_SCHEMA_FINGERPRINT=1 to create it)", fingerprintFile, err)
	}
	want := strings.TrimSpace(string(data))
	if got == want {
		return
	}
	var wantVer int
	var wantFP string
	_, _ = fmt.Sscanf(want, "%d %s", &wantVer, &wantFP)
	if fp != wantFP && store.SchemaVersion <= wantVer {
		t.Fatalf("数据库 schema 已变更但 store.SchemaVersion 仍为 %d：请把 SchemaVersion 加一，然后运行 UPDATE_SCHEMA_FINGERPRINT=1 go test ./internal/store -run TestSchemaFingerprint", store.SchemaVersion)
	}
	t.Fatalf("schema 指纹记录过期（记录 %q，实际 %q）：运行 UPDATE_SCHEMA_FINGERPRINT=1 go test ./internal/store -run TestSchemaFingerprint", want, got)
}

func TestOpenRecordsAndEnforcesSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(dir, "test.db")
	st, err := store.Open(dbPath, cipher)
	if err != nil {
		t.Fatal(err)
	}
	st.Close()

	raw, err := sql.Open("sqlite", "file:"+dbPath)
	if err != nil {
		t.Fatal(err)
	}
	var v int
	if err := raw.QueryRow(`PRAGMA user_version`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != store.SchemaVersion {
		t.Fatalf("user_version = %d, want %d", v, store.SchemaVersion)
	}
	// Reopening at the same version works.
	if st, err = store.Open(dbPath, cipher); err != nil {
		t.Fatalf("reopen: %v", err)
	}
	st.Close()

	// A database migrated by a newer Dashbord is refused.
	if _, err := raw.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, store.SchemaVersion+1)); err != nil {
		t.Fatal(err)
	}
	raw.Close()
	if _, err := store.Open(dbPath, cipher); !errors.Is(err, store.ErrSchemaTooNew) {
		t.Fatalf("open newer db: want ErrSchemaTooNew, got %v", err)
	}
}
