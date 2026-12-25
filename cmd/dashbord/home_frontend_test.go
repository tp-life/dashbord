package main

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// frontendHomeBlocks reads the home blocks the frontend registers (web/src/workbench/homeRegistry.tsx:
// one literal per block with `id: '<id>'` and `priority: <n>`), in the order the shell sorts them.
func frontendHomeBlocks(t *testing.T) []string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "workbench", "homeRegistry.tsx"))
	if err != nil {
		t.Fatalf("read homeRegistry.tsx: %v", err)
	}
	ids := regexp.MustCompile(`(?m)^\s*id: '([^']+)',`).FindAllSubmatchIndex(src, -1)
	prio := regexp.MustCompile(`(?m)^\s*priority: (\d+),`)
	type block struct {
		id       string
		priority int
	}
	var blocks []block
	for i, m := range ids {
		end := len(src)
		if i+1 < len(ids) {
			end = ids[i+1][0]
		}
		p := prio.FindSubmatch(src[m[1]:end])
		if p == nil {
			t.Fatalf("homeRegistry.tsx: block %q has no priority", src[m[2]:m[3]])
		}
		n, _ := strconv.Atoi(string(p[1]))
		blocks = append(blocks, block{string(src[m[2]:m[3]]), n})
	}
	if len(blocks) < 10 {
		t.Fatalf("homeRegistry.tsx: parsed only %d blocks; did the registration format change?", len(blocks))
	}
	sort.SliceStable(blocks, func(i, j int) bool { return blocks[i].priority < blocks[j].priority })
	out := make([]string, len(blocks))
	for i, b := range blocks {
		out[i] = b.id
	}
	return out
}

// frontendLeadBlock reads the lead block ID of the home (web/src/workbench/GettingStarted.tsx).
func frontendLeadBlock(t *testing.T) string {
	t.Helper()
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "workbench", "GettingStarted.tsx"))
	if err != nil {
		t.Fatalf("read GettingStarted.tsx: %v", err)
	}
	m := regexp.MustCompile(`GETTING_STARTED_BLOCK = '([^']+)'`).FindSubmatch(src)
	if m == nil {
		t.Fatal("GettingStarted.tsx: GETTING_STARTED_BLOCK not found")
	}
	return string(m[1])
}

// TestFrontendHomeBlocksMatchBackendOrder guards AGENTS.md §2: the backend layout Merge keeps only
// block IDs it knows (defaultHomeOrder), so a block registered in the frontend but missing here can
// be dragged in edit mode yet snaps back after saving. The frontend's default order (lead block,
// then registered blocks by priority) must also agree with the backend's.
func TestFrontendHomeBlocksMatchBackendOrder(t *testing.T) {
	pos := map[string]int{}
	for i, id := range defaultHomeOrder {
		pos[id] = i
	}
	lead := frontendLeadBlock(t)
	if len(defaultHomeOrder) == 0 || defaultHomeOrder[0] != lead {
		t.Fatalf("defaultHomeOrder must start with the frontend lead block %q, got %v", lead, defaultHomeOrder)
	}
	blocks := frontendHomeBlocks(t)
	var missing []string
	for _, id := range blocks {
		if _, ok := pos[id]; !ok {
			missing = append(missing, id)
		}
	}
	if len(missing) > 0 {
		t.Fatalf("home blocks registered in web/src/workbench/homeRegistry.tsx but not in defaultHomeOrder (dropped on save): %s", strings.Join(missing, ", "))
	}
	for i := 1; i < len(blocks); i++ {
		if pos[blocks[i-1]] > pos[blocks[i]] {
			t.Fatalf("frontend priority order puts %q before %q, defaultHomeOrder the other way round:\nfrontend %v\nbackend  %v", blocks[i-1], blocks[i], blocks, defaultHomeOrder)
		}
	}
}

// TestFrontendBlockFeaturesMatchBackend checks each registered home block's requiresFeature (or
// requiresSummary: shown while that module's summary exists, i.e. its feature is on) in
// web/src/workbench/homeRegistry.tsx against the backend defaultBlockFeature: a block the frontend
// gates by one feature and the backend by another (or not at all) shows or hides inconsistently.
func TestFrontendBlockFeaturesMatchBackend(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("..", "..", "web", "src", "workbench", "homeRegistry.tsx"))
	if err != nil {
		t.Fatalf("read homeRegistry.tsx: %v", err)
	}
	ids := regexp.MustCompile(`(?m)^\s*id: '([^']+)',`).FindAllSubmatchIndex(src, -1)
	feat := regexp.MustCompile(`(?m)^\s*requires(?:Feature|Summary): '([^']+)',`)
	for i, m := range ids {
		end := len(src)
		if i+1 < len(ids) {
			end = ids[i+1][0]
		}
		id := string(src[m[2]:m[3]])
		front := ""
		if f := feat.FindSubmatch(src[m[1]:end]); f != nil {
			front = string(f[1])
		}
		if back := defaultBlockFeature[id]; back != front {
			t.Errorf("home block %q: frontend requiresFeature %q, backend defaultBlockFeature %q", id, front, back)
		}
	}
}
