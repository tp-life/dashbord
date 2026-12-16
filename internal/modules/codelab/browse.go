package codelab

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// File tree and full-text search of a cloned repository. Both are read from disk on request and
// never stored, so there is nothing to sync.

const (
	maxTreeFiles     = 20000
	maxSearchResults = 200
	maxSearchPerFile = 20
	maxSearchFile    = 1 << 20
)

var textNames = map[string]bool{"go.mod": true, "go.work": true, "makefile": true, "dockerfile": true, "license": true}

var textExts = map[string]bool{
	".go": true, ".md": true, ".txt": true, ".proto": true, ".yaml": true, ".yml": true, ".toml": true,
	".json": true, ".sql": true, ".sh": true, ".s": true, ".c": true, ".h": true, ".js": true, ".ts": true,
	".html": true, ".css": true, ".tmpl": true, ".rst": true,
	".tsx": true, ".jsx": true, ".mts": true, ".cts": true, ".mjs": true, ".cjs": true, ".vue": true, ".svelte": true,
	".scss": true, ".less": true, ".py": true, ".rs": true, ".java": true, ".kt": true, ".cc": true, ".cpp": true,
	".hpp": true, ".rb": true, ".php": true, ".lua": true, ".swift": true, ".cs": true, ".xml": true,
}

type treeFile struct {
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// repoTree lists the readable text files of a repository. Hidden files stay out: a bound project
// directory may keep secrets such as .env there.
func repoTree(repoDir string) (files []treeFile, truncated bool) {
	files = []treeFile{}
	_ = filepath.WalkDir(repoDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if path != repoDir && name != "testdata" && skipDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		lower := strings.ToLower(name)
		if !d.Type().IsRegular() || strings.HasPrefix(name, ".") || !(textNames[lower] || textExts[filepath.Ext(lower)]) {
			return nil
		}
		if len(files) >= maxTreeFiles {
			truncated = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(repoDir, path)
		if err != nil {
			return nil
		}
		var size int64
		if fi, err := d.Info(); err == nil {
			size = fi.Size()
		}
		files = append(files, treeFile{Path: filepath.ToSlash(rel), Size: size})
		return nil
	})
	return files, truncated
}

type searchHit struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// searchRepo finds a literal text, ignoring case unless the query has an upper-case letter.
func searchRepo(repoDir, query string) (hits []searchHit, truncated bool) {
	hits = []searchHit{}
	fold := strings.ToLower(query) == query
	files, truncated := repoTree(repoDir)
	for _, f := range files {
		if f.Size > maxSearchFile {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(repoDir, filepath.FromSlash(f.Path)))
		if err != nil || bytes.IndexByte(raw, 0) >= 0 || !utf8.Valid(raw) {
			continue
		}
		inFile := 0
		for i, line := range strings.Split(string(raw), "\n") {
			hay := line
			if fold {
				hay = strings.ToLower(line)
			}
			if !strings.Contains(hay, query) {
				continue
			}
			if inFile >= maxSearchPerFile {
				truncated = true
				break
			}
			inFile++
			hits = append(hits, searchHit{File: f.Path, Line: i + 1, Text: truncateRunes(strings.TrimSpace(line), 200)})
			if len(hits) >= maxSearchResults {
				return hits, true
			}
		}
	}
	return hits, truncated
}

// clonedRepo loads the repository of a request, which must be available on this machine.
func (m *Module) clonedRepo(w http.ResponseWriter, r *http.Request) *store.CodelabRepo {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return nil
	}
	if rp.LocalDir == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "仓库尚未克隆到本机"})
		return nil
	}
	return rp
}

func (m *Module) handleTree(w http.ResponseWriter, r *http.Request) {
	if rp := m.clonedRepo(w, r); rp != nil {
		files, truncated := repoTree(rp.LocalDir)
		writeJSON(w, http.StatusOK, map[string]any{"files": files, "truncated": truncated})
	}
}

func (m *Module) handleSearch(w http.ResponseWriter, r *http.Request) {
	rp := m.clonedRepo(w, r)
	if rp == nil {
		return
	}
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if utf8.RuneCountInString(q) < 2 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "至少输入 2 个字符"})
		return
	}
	hits, truncated := searchRepo(rp.LocalDir, q)
	writeJSON(w, http.StatusOK, map[string]any{"items": hits, "truncated": truncated})
}
