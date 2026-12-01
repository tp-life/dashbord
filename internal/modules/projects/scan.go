package projects

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	maxScanDepth   = 4
	maxScanResults = 300
)

// skipDirs are never descended into while looking for repositories.
var skipDirs = map[string]bool{
	"node_modules": true, "vendor": true, "target": true, "dist": true, "build": true,
	"Library": true, "Applications": true, "Pictures": true, "Music": true, "Movies": true,
	"__pycache__": true, "venv": true, ".venv": true,
}

// Candidate is a repository found by a scan.
type Candidate struct {
	Dir       string `json:"dir"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id,omitempty"` // already managed as this project
}

// scanRepos finds git work trees under root (not descending into a repository once found).
func scanRepos(root string, depth int) ([]Candidate, bool) {
	if depth <= 0 || depth > maxScanDepth {
		depth = 3
	}
	var out []Candidate
	truncated := false
	var walk func(dir string, level int)
	walk = func(dir string, level int) {
		if truncated {
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			out = append(out, Candidate{Dir: dir, Name: filepath.Base(dir)})
			if len(out) >= maxScanResults {
				truncated = true
			}
			return
		}
		if level >= depth {
			return
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			name := e.Name()
			// ReadDir does not follow symlinks: e.IsDir() is false for links, so loops are impossible.
			if !e.IsDir() || strings.HasPrefix(name, ".") || skipDirs[name] {
				continue
			}
			walk(filepath.Join(dir, name), level+1)
		}
	}
	walk(root, 0)
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Dir) < strings.ToLower(out[j].Dir) })
	return out, truncated
}

// expandHome resolves a leading ~/ and cleans the path.
func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, strings.TrimPrefix(p, "~"))
		}
	}
	if p == "" {
		return ""
	}
	return filepath.Clean(p)
}

// sameDir compares two directories after resolving symlinks where possible.
func sameDir(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	if err1 == nil && err2 == nil {
		return ra == rb
	}
	return filepath.Clean(a) == filepath.Clean(b)
}
