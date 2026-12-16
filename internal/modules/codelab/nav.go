package codelab

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

// Code navigation: what the identifier at a position is, where it is defined and where it is used.
// Go is answered from a type-checked index (gonav.go), TypeScript by its own language server
// (tsnav.go). Everything here can be rebuilt from the source at any time, so it only lives in memory
// and takes no part in sync or backups.

// navLoc is a place in the repository. Lines count from 1; columns are UTF-16 units from 0, which is
// what both the browser and the language server protocol use.
type navLoc struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Col  int    `json:"col"`
	End  int    `json:"end"`
	// Text is the source line; Kind is def | call | ref; In is the function around it.
	Text string `json:"text,omitempty"`
	Kind string `json:"kind,omitempty"`
	In   string `json:"in,omitempty"`
}

// navInfo describes the identifier at a position.
type navInfo struct {
	Found     bool     `json:"found"`
	Name      string   `json:"name,omitempty"`
	Kind      string   `json:"kind,omitempty"`
	Signature string   `json:"signature,omitempty"`
	Doc       string   `json:"doc,omitempty"`
	Defs      []navLoc `json:"defs"`
	// AtDef: the position is the definition itself, so there is nowhere to jump to.
	AtDef bool `json:"at_def"`
	// External symbols have no source here; URL points to their documentation when there is any.
	External bool   `json:"external,omitempty"`
	URL      string `json:"url,omitempty"`
}

type navRefs struct {
	Refs      []navLoc `json:"refs"`
	Impls     []navLoc `json:"impls"`
	Truncated bool     `json:"truncated"`
}

// navToken is the kind of one identifier, for colouring.
type navToken struct {
	Line int    `json:"l"`
	Col  int    `json:"c"`
	Kind string `json:"k"`
}

type navigator interface {
	Info(ctx context.Context, file string, line, col int) (*navInfo, error)
	References(ctx context.Context, file string, line, col int) (*navRefs, error)
	Tokens(ctx context.Context, file string) ([]navToken, error)
}

const maxNavRefs = 1000

// errNavSetup: the language needs a component that is not installed yet.
var errNavSetup = errors.New("跳转组件尚未安装")

// navLanguage returns the language of a file that supports navigation, or "".
func navLanguage(file string) string {
	switch strings.ToLower(filepath.Ext(file)) {
	case ".go":
		return "go"
	case ".ts", ".tsx", ".mts", ".cts", ".js", ".jsx", ".mjs", ".cjs":
		return "typescript"
	}
	return ""
}

func (m *Module) navigator(ctx context.Context, rp *store.CodelabRepo, lang string) (navigator, error) {
	switch lang {
	case "go":
		return m.goNavigator(rp)
	case "typescript":
		return m.tsNavigator(ctx, rp)
	}
	return nil, errors.New("这种文件不支持跳转")
}

// navTarget resolves the repository, file and navigator of a request, or answers it with an error.
func (m *Module) navTarget(w http.ResponseWriter, r *http.Request) (nav navigator, repoDir, file string, ok bool) {
	rp := m.clonedRepo(w, r)
	if rp == nil {
		return nil, "", "", false
	}
	_, rel, err := resolveSafeRepoPath(rp.LocalDir, r.URL.Query().Get("path"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return nil, "", "", false
	}
	file = filepath.ToSlash(rel)
	nav, err = m.navigator(r.Context(), rp, navLanguage(file))
	if err != nil {
		navError(w, err)
		return nil, "", "", false
	}
	return nav, rp.LocalDir, file, true
}

func navError(w http.ResponseWriter, err error) {
	if errors.Is(err, errNavSetup) {
		writeJSON(w, http.StatusConflict, map[string]any{"error": err.Error(), "setup": true})
		return
	}
	writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
}

func navPosition(r *http.Request) (line, col int) {
	line, _ = strconv.Atoi(r.URL.Query().Get("line"))
	col, _ = strconv.Atoi(r.URL.Query().Get("col"))
	return line, col
}

func (m *Module) handleNavInfo(w http.ResponseWriter, r *http.Request) {
	nav, dir, file, ok := m.navTarget(w, r)
	if !ok {
		return
	}
	line, col := navPosition(r)
	info, err := nav.Info(r.Context(), file, line, col)
	if err != nil {
		navError(w, err)
		return
	}
	if info.Defs == nil {
		info.Defs = []navLoc{}
	}
	fillLines(dir, info.Defs)
	for _, d := range info.Defs {
		if d.File == file && d.Line == line && d.Col <= col && col <= d.End {
			info.AtDef = true
		}
	}
	writeJSON(w, http.StatusOK, info)
}

func (m *Module) handleNavReferences(w http.ResponseWriter, r *http.Request) {
	nav, dir, file, ok := m.navTarget(w, r)
	if !ok {
		return
	}
	line, col := navPosition(r)
	res, err := nav.References(r.Context(), file, line, col)
	if err != nil {
		navError(w, err)
		return
	}
	for _, list := range []*[]navLoc{&res.Refs, &res.Impls} {
		if *list == nil {
			*list = []navLoc{}
		}
		sortLocs(*list, file)
		if len(*list) > maxNavRefs {
			*list, res.Truncated = (*list)[:maxNavRefs], true
		}
		fillLines(dir, *list)
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleNavTokens(w http.ResponseWriter, r *http.Request) {
	nav, _, file, ok := m.navTarget(w, r)
	if !ok {
		return
	}
	toks, err := nav.Tokens(r.Context(), file)
	if err != nil {
		navError(w, err)
		return
	}
	if toks == nil {
		toks = []navToken{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"tokens": toks})
}

// sortLocs puts the file being read first, then the others by path.
func sortLocs(locs []navLoc, current string) {
	sort.SliceStable(locs, func(i, j int) bool {
		a, b := locs[i], locs[j]
		if a.File != b.File {
			if a.File == current || b.File == current {
				return a.File == current
			}
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Col < b.Col
	})
}

// fillLines adds the source line of each place, and tells calls from other uses where the navigator
// did not. Leading white space stays: columns refer to it.
func fillLines(repoDir string, locs []navLoc) {
	files := map[string][]string{}
	for i := range locs {
		l := &locs[i]
		lines, ok := files[l.File]
		if !ok {
			if full, _, err := resolveSafeRepoPath(repoDir, l.File); err == nil {
				if raw, err := os.ReadFile(full); err == nil {
					lines = strings.Split(string(raw), "\n")
				}
			}
			files[l.File] = lines
		}
		if l.Line < 1 || l.Line > len(lines) {
			continue
		}
		text := strings.TrimRight(lines[l.Line-1], "\r")
		if l.Kind == "" {
			l.Kind = "ref"
			u := utf16.Encode([]rune(text))
			if l.End <= len(u) && strings.HasPrefix(strings.TrimLeft(string(utf16.Decode(u[l.End:])), " \t?."), "(") {
				l.Kind = "call"
			}
		}
		l.Text = truncateRunes(text, 400)
	}
}

// utf16Col converts a byte offset in a line to UTF-16 units.
func utf16Col(line string, byteCol int) int {
	if byteCol > len(line) {
		byteCol = len(line)
	}
	n := 0
	for _, r := range line[:byteCol] {
		n++
		if r > 0xFFFF {
			n++
		}
	}
	return n
}

func (m *Module) mountNav(r chi.Router) {
	r.Get("/ts-tools", m.handleTSStatus)
	r.Post("/ts-tools/install", m.handleTSInstall)
	r.Get("/repos/{id}/nav/info", m.handleNavInfo)
	r.Get("/repos/{id}/nav/references", m.handleNavReferences)
	r.Get("/repos/{id}/nav/tokens", m.handleNavTokens)
}
