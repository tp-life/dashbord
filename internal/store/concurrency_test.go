package store_test

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dashbord/internal/store"

	"github.com/tp-life/workbench/crypto"
)

func TestOpenSQLiteWALPoolSizing(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	if got := st.DB().Stats().MaxOpenConnections; got < 32 || got > 64 {
		t.Fatalf("expected main DB MaxOpenConnections in [32, 64], got %d", got)
	}
	if got := st.CacheDB().Stats().MaxOpenConnections; got < 32 || got > 64 {
		t.Fatalf("expected cache DB MaxOpenConnections in [32, 64], got %d", got)
	}

	var mainMode, cacheMode string
	if err := st.DB().QueryRow(`PRAGMA journal_mode`).Scan(&mainMode); err != nil {
		t.Fatalf("main journal_mode: %v", err)
	}
	if !strings.EqualFold(mainMode, "wal") {
		t.Fatalf("expected main DB WAL mode, got %q", mainMode)
	}
	if err := st.CacheDB().QueryRow(`PRAGMA journal_mode`).Scan(&cacheMode); err != nil {
		t.Fatalf("cache journal_mode: %v", err)
	}
	if !strings.EqualFold(cacheMode, "wal") {
		t.Fatalf("expected cache DB WAL mode, got %q", cacheMode)
	}

	// Custom env override.
	t.Setenv("DASHBORD_DB_MAX_OPEN_CONNS", "96")
	st2, err := store.Open(filepath.Join(dir, "custom.db"), cipher)
	if err != nil {
		t.Fatalf("store.Open custom: %v", err)
	}
	defer st2.Close()
	if got := st2.DB().Stats().MaxOpenConnections; got != 96 {
		t.Fatalf("expected custom MaxOpenConnections=96, got %d", got)
	}

	// In-memory DB must remain single-connection.
	mem, err := store.Open(":memory:", cipher)
	if err != nil {
		t.Fatalf("store.Open :memory:: %v", err)
	}
	defer mem.Close()
	if got := mem.DB().Stats().MaxOpenConnections; got != 1 {
		t.Fatalf("expected :memory: MaxOpenConnections=1, got %d", got)
	}
}

func TestSQLiteConcurrentReadsDuringWriteTransaction(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	defer st.Close()

	// Seed a row in main DB and cache DB.
	if err := st.SaveAppSettingJSON("concurrency_probe", map[string]string{"v": "v1"}); err != nil {
		t.Fatalf("seed app_settings: %v", err)
	}
	if _, err := st.CacheDB().Exec(`INSERT INTO rss_digests(key, content, refs, total, model, created_at) VALUES('k1', 'c1', '[]', 1, 'm', ?)`, time.Now().UTC()); err != nil {
		t.Fatalf("seed cache: %v", err)
	}

	// Hold an explicit write transaction open on main DB while 24 concurrent readers query it.
	// Readers must scale new pool connections and finish immediately without waiting for the writer.
	tx, err := st.DB().Begin()
	if err != nil {
		t.Fatalf("begin write tx: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO app_settings(key, value_enc, updated_at) VALUES('tx_hold', 'x', ?) ON CONFLICT(key) DO UPDATE SET value_enc=excluded.value_enc`, time.Now().UTC()); err != nil {
		_ = tx.Rollback()
		t.Fatalf("tx write: %v", err)
	}

	const readers = 24
	errCh := make(chan error, readers*2)
	start := time.Now()
	var readWG sync.WaitGroup
	for i := 0; i < readers; i++ {
		readWG.Add(2)
		go func() {
			defer readWG.Done()
			var dst map[string]string
			ok, err := st.GetAppSettingJSON("concurrency_probe", &dst)
			if err != nil {
				errCh <- fmt.Errorf("main read: %w", err)
				return
			}
			if !ok || dst["v"] != "v1" {
				errCh <- fmt.Errorf("main read unexpected ok=%v dst=%v", ok, dst)
			}
		}()
		go func() {
			defer readWG.Done()
			var c string
			if err := st.CacheDB().QueryRow(`SELECT content FROM rss_digests WHERE key='k1'`).Scan(&c); err != nil {
				errCh <- fmt.Errorf("cache read: %w", err)
				return
			}
			if c != "c1" {
				errCh <- fmt.Errorf("cache read unexpected %q", c)
			}
		}()
	}
	readWG.Wait()
	elapsed := time.Since(start)
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit write tx: %v", err)
	}
	close(errCh)
	for err := range errCh {
		t.Fatal(err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("concurrent reads stalled during active write tx: %v", elapsed)
	}

	// Mixed concurrent writes and reads must serialize cleanly without SQLITE_BUSY.
	const writers = 8
	const writesPerWorker = 5
	mixErrs := make(chan error, writers*writesPerWorker+readers)
	var mixWG sync.WaitGroup
	for w := 0; w < writers; w++ {
		mixWG.Add(1)
		go func(id int) {
			defer mixWG.Done()
			for j := 0; j < writesPerWorker; j++ {
				k := fmt.Sprintf("w_%d_%d", id, j)
				if err := st.SaveAppSettingJSON(k, map[string]int{"i": j}); err != nil {
					mixErrs <- fmt.Errorf("write %s: %w", k, err)
					return
				}
			}
		}(w)
	}
	for r := 0; r < readers; r++ {
		mixWG.Add(1)
		go func() {
			defer mixWG.Done()
			for j := 0; j < 5; j++ {
				var dst map[string]string
				if _, err := st.GetAppSettingJSON("concurrency_probe", &dst); err != nil {
					mixErrs <- fmt.Errorf("mixed read: %w", err)
					return
				}
			}
		}()
	}
	mixWG.Wait()
	close(mixErrs)
	for err := range mixErrs {
		t.Fatal(err)
	}
}
