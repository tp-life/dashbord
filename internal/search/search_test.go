package search

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/tp-life/workbench/crypto"

	"dashbord/internal/store"
)

func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("cipher: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestParseQuery(t *testing.T) {
	q := ParseQuery("@proj @warn #backend deploy bug", nil, nil, 20)
	if q.Term != "deploy bug" {
		t.Fatalf("term = %q, want %q", q.Term, "deploy bug")
	}
	if len(q.Modules) != 2 || q.Modules[0] != "projects" || q.Modules[1] != "warnings" {
		t.Fatalf("modules = %v", q.Modules)
	}
	if len(q.Tags) != 1 || q.Tags[0] != "backend" {
		t.Fatalf("tags = %v", q.Tags)
	}
}

func TestTimeoutCircuitBreaker(t *testing.T) {
	fast := funcProvider{
		id: "fast",
		fn: func(_ context.Context, _ SearchQuery) ([]SearchHit, error) {
			return []SearchHit{{Entity: EntityRef{Module: "fast", Type: "item", ID: "1"}, Title: "hello", Score: 90}}, nil
		},
	}
	slow := funcProvider{
		id: "slow",
		fn: func(ctx context.Context, _ SearchQuery) ([]SearchHit, error) {
			select {
			case <-time.After(300 * time.Millisecond):
				return []SearchHit{{Entity: EntityRef{Module: "slow", Type: "item", ID: "2"}, Title: "late", Score: 100}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	m := New(fast, slow)
	m.ProviderTimeout = 60 * time.Millisecond

	start := time.Now()
	res := m.Search(context.Background(), ParseQuery("hello", nil, nil, 20))
	if time.Since(start) > 220*time.Millisecond {
		t.Fatalf("search took too long: %v", time.Since(start))
	}
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "fast" {
		t.Fatalf("unexpected hits: %+v", res.Hits)
	}
	if len(res.TimedOutModules) != 1 || res.TimedOutModules[0] != "slow" {
		t.Fatalf("expected slow in timedOut, got %v", res.TimedOutModules)
	}
}

func TestDefaultProvidersAcrossModules(t *testing.T) {
	st := openTestStore(t)
	db := st.DB()
	now := time.Now().UTC().Format(time.RFC3339)

	// Seed a warning, a project, a book, a practice card, and a local service.
	if _, err := db.Exec(`INSERT INTO warnings (id, text, detail, level, status, scenes, source_kind, source_note_id, created_at, updated_at)
		VALUES ('w1', '不要盲目重构', '先跑通回归测试', 'high', 'active', '[]', '', '', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert warning: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO projects_items (id, name, slug, service_type, description, tags_json, created_at, updated_at)
		VALUES ('p1', 'Alpha Workbench', 'alpha', 'go', 'MCP 底座项目', '["v4"]', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert project: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO books (id, file_sha256, format, file_name, size, title, author, status, tags, added_at, updated_at)
		VALUES ('b1', 'sha1', 'epub', 'ddia.epub', 1024, 'DDIA 数据密集型应用', 'Martin Kleppmann', 'reading', '["architecture"]', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert book: %v", err)
	}
	if _, err := db.Exec(`INSERT INTO local_services (id, name, group_name, kind, notes, created_at, updated_at)
		VALUES ('ls1', 'Redis Dev', 'infra', 'process', '本地缓存', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert local_service: %v", err)
	}

	m := New(DefaultProviders(st, func(context.Context) []NetworkPeer {
		return []NetworkPeer{{ID: "peer1", HostName: "mac-studio", IP: "100.64.0.1", Online: true}}
	})...)

	// 1. Cross-module search for warning.
	res := m.Search(context.Background(), ParseQuery("@warn 重构", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "warnings" || res.Hits[0].Entity.ID != "w1" {
		t.Fatalf("warning search failed: %+v", res.Hits)
	}

	// 2. Tag filter on projects.
	res = m.Search(context.Background(), ParseQuery("#v4 Alpha", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "projects" {
		t.Fatalf("project tag search failed: %+v", res.Hits)
	}

	// 3. Book search.
	res = m.Search(context.Background(), ParseQuery("@book DDIA", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "books" {
		t.Fatalf("book search failed: %+v", res.Hits)
	}

	// 4. Cold-start local & network search.
	res = m.Search(context.Background(), ParseQuery("Redis", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "local" {
		t.Fatalf("local search failed: %+v", res.Hits)
	}
	res = m.Search(context.Background(), ParseQuery("@net mac-studio", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "network" {
		t.Fatalf("network search failed: %+v", res.Hits)
	}
}
