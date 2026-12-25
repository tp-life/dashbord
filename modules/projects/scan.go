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

// skipNonGitScanDirs skips noisy dependency/system folders when scanning for both Git and non-Git
// projects, while still allowing standalone output folders like dist/ or build/ to be discovered.
var skipNonGitScanDirs = map[string]bool{
	"node_modules": true, "vendor": true, "target": true,
	"Library": true, "Applications": true, "Pictures": true, "Music": true, "Movies": true,
	"__pycache__": true, "venv": true, ".venv": true,
}

// Candidate is a repository or local project directory found by a scan.
type Candidate struct {
	Dir       string `json:"dir"`
	Name      string `json:"name"`
	ProjectID string `json:"project_id,omitempty"` // already managed as this project
	IsGit     bool   `json:"is_git"`
	KindHint  string `json:"kind_hint,omitempty"`
}

// scanRepos finds git work trees under root (not descending into a repository once found).
func scanRepos(root string, depth int) ([]Candidate, bool) {
	return scanProjects(root, depth, false)
}

// scanProjects finds Git repositories and, when includeNonGit is true, non-Git local project
// directories (Go, Rust, Node.js, Python, Docker, static HTML, compiled dist/, or prebuilt binaries).
func scanProjects(root string, depth int, includeNonGit bool) ([]Candidate, bool) {
	if depth <= 0 || depth > maxScanDepth {
		depth = 3
	}
	skips := skipDirs
	if includeNonGit {
		skips = skipNonGitScanDirs
	}
	var out []Candidate
	truncated := false
	var walk func(dir string, level int)
	walk = func(dir string, level int) {
		if truncated {
			return
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			out = append(out, Candidate{Dir: dir, Name: filepath.Base(dir), IsGit: true, KindHint: "Git 仓库"})
			if len(out) >= maxScanResults {
				truncated = true
			}
			return
		}
		if includeNonGit {
			if hint := detectNonGitProjectHint(dir); hint != "" {
				out = append(out, Candidate{Dir: dir, Name: inferCandidateName(dir), IsGit: false, KindHint: hint})
				if len(out) >= maxScanResults {
					truncated = true
				}
				return
			}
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
			if !e.IsDir() || strings.HasPrefix(name, ".") || skips[name] {
				continue
			}
			walk(filepath.Join(dir, name), level+1)
		}
	}
	walk(root, 0)
	sort.Slice(out, func(i, j int) bool { return strings.ToLower(out[i].Dir) < strings.ToLower(out[j].Dir) })
	return out, truncated
}

func inferCandidateName(dir string) string {
	base := filepath.Base(dir)
	switch strings.ToLower(base) {
	case "dist", "build", "out", "output", "release", "bin", "public":
		parent := filepath.Base(filepath.Dir(dir))
		switch strings.ToLower(parent) {
		case "", ".", "/", "tmp", "var", "opt", "home", "users", "root", "desktop", "downloads", "documents":
			return base
		default:
			return parent + "/" + base
		}
	default:
		return base
	}
}

func detectNonGitProjectHint(dir string) string {
	hasFile := func(name string) bool {
		st, err := os.Stat(filepath.Join(dir, name))
		return err == nil && !st.IsDir()
	}
	switch {
	case hasFile("go.mod"):
		return "Go 项目"
	case hasFile("Cargo.toml"):
		return "Rust 项目"
	case hasFile("package.json"):
		return "Node.js 项目"
	case hasFile("pyproject.toml") || hasFile("requirements.txt"):
		return "Python 项目"
	case hasFile("docker-compose.yml") || hasFile("docker-compose.yaml") || hasFile("compose.yml") || hasFile("compose.yaml") || hasFile("Dockerfile"):
		return "Docker 项目"
	case hasFile("index.html"):
		return "静态站点"
	}
	for _, entry := range []string{"index.js", "main.js", "server.js", "app.js", "index.mjs", "main.mjs", "server.mjs", "app.mjs", "index.cjs", "main.cjs", "server.cjs"} {
		if hasFile(entry) {
			return "Node.js 目录"
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if hasCompiledBinaryMagic(filepath.Join(dir, e.Name())) {
			return "预编译二进制"
		}
	}
	return ""
}

func hasCompiledBinaryMagic(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	var hdr [4]byte
	n, err := f.Read(hdr[:])
	if err != nil || n < 4 {
		return false
	}
	if hdr[0] == 0x7f && hdr[1] == 'E' && hdr[2] == 'L' && hdr[3] == 'F' {
		return true
	}
	switch [4]byte{hdr[0], hdr[1], hdr[2], hdr[3]} {
	case [4]byte{0xfe, 0xed, 0xfa, 0xce},
		[4]byte{0xce, 0xfa, 0xed, 0xfe},
		[4]byte{0xfe, 0xed, 0xfa, 0xcf},
		[4]byte{0xcf, 0xfa, 0xed, 0xfe},
		[4]byte{0xca, 0xfe, 0xba, 0xbe},
		[4]byte{0xbe, 0xba, 0xfe, 0xca}:
		return true
	}
	return false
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
