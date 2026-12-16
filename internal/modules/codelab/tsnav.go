package codelab

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"dashbord/internal/store"
)

const (
	tsIdle       = 5 * time.Minute  // the server ends when nobody asked for this long
	tsRecheck    = 3 * time.Second  // how often the files are checked for edits
	tsCallLimit  = 30 * time.Second // for one answer
	tsMaxOpen    = 1500             // files opened in a repository without tsconfig.json
	tsMaxProject = 40               // projects of a monorepo loaded at the start
)

// tsNavigator answers navigation in TypeScript and JavaScript through the compiler's language
// server. One server runs at a time, for the repository being read. It only reads the source:
// installing type packages is switched off, and it has no PATH to find npm with.
type tsNavigator struct {
	client *lspClient
	root   string
	legend []string

	mu   sync.Mutex
	open map[string]bool
}

type tsRepo struct {
	fingerprint string
	files       []string // relative, with slashes
	configs     []string // directories with a tsconfig.json or jsconfig.json
}

func scanTS(root string) tsRepo {
	var r tsRepo
	h := sha256.New()
	_ = filepath.WalkDir(root, func(full string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if full != root && skipDir(name) {
				return filepath.SkipDir
			}
			return nil
		}
		config := strings.HasSuffix(name, ".json") && (strings.HasPrefix(name, "tsconfig") || strings.HasPrefix(name, "jsconfig") || name == "package.json")
		if !d.Type().IsRegular() || !config && navLanguage(name) != "typescript" {
			return nil
		}
		rel, _ := filepath.Rel(root, full)
		rel = filepath.ToSlash(rel)
		if fi, err := d.Info(); err == nil {
			fmt.Fprintf(h, "%s|%d|%d\n", rel, fi.Size(), fi.ModTime().UnixNano())
		}
		if !config {
			r.files = append(r.files, rel)
		} else if name == "tsconfig.json" || name == "jsconfig.json" {
			r.configs = append(r.configs, strings.TrimSuffix(strings.TrimSuffix(rel, name), "/"))
		}
		return nil
	})
	r.fingerprint = hex.EncodeToString(h.Sum(nil)[:12])
	return r
}

func (m *Module) tsNavigator(ctx context.Context, rp *store.CodelabRepo) (navigator, error) {
	if s := m.tsStatus(); !s.Supported {
		return nil, errors.New(s.Reason)
	} else if !s.Installed {
		return nil, errNavSetup
	}
	root, err := filepath.EvalSymlinks(rp.LocalDir)
	if err != nil {
		return nil, err
	}
	m.tsMu.Lock()
	defer m.tsMu.Unlock()
	if m.ctx.Err() != nil {
		return nil, errLSPGone
	}
	same := m.tsNav != nil && m.tsNav.root == root && m.tsNav.client.alive()
	if !same || time.Since(m.tsChecked) > tsRecheck {
		repo := scanTS(root)
		if !same || repo.fingerprint != m.tsPrint { // a restart is quick, and simpler than tracking edits
			m.stopTSLocked()
			nav, err := startTS(ctx, m.tsBinary(), root, repo)
			if err != nil {
				return nil, fmt.Errorf("TypeScript 语言服务没有启动: %w", err)
			}
			m.tsNav, m.tsPrint = nav, repo.fingerprint
		}
		m.tsChecked = time.Now()
	}
	if m.tsTimer == nil {
		m.tsTimer = time.AfterFunc(tsIdle, m.stopTS)
	} else {
		m.tsTimer.Reset(tsIdle)
	}
	return m.tsNav, nil
}

func (m *Module) stopTS() {
	m.tsMu.Lock()
	defer m.tsMu.Unlock()
	m.stopTSLocked()
}

func (m *Module) stopTSLocked() {
	if m.tsNav != nil {
		m.tsNav.client.close()
		m.tsNav = nil
	}
}

func startTS(ctx context.Context, bin, root string, repo tsRepo) (*tsNavigator, error) {
	cmd := exec.Command(bin, "--lsp", "-stdio")
	cmd.Dir = filepath.Dir(bin)
	cmd.Env = []string{"HOME=" + os.TempDir(), "PATH="}
	config := map[string]any{
		"tsserver":                        map[string]any{"automaticTypeAcquisition": map[string]any{"enabled": false}},
		"disableAutomaticTypeAcquisition": true,
	}
	c, err := startLSP(cmd, config)
	if err != nil {
		return nil, err
	}
	n := &tsNavigator{client: c, root: root, open: map[string]bool{}}
	ctx, cancel := context.WithTimeout(ctx, tsCallLimit)
	defer cancel()
	var init struct {
		Capabilities struct {
			SemanticTokensProvider struct {
				Legend struct {
					TokenTypes []string `json:"tokenTypes"`
				} `json:"legend"`
			} `json:"semanticTokensProvider"`
		} `json:"capabilities"`
	}
	err = c.call(ctx, "initialize", map[string]any{
		"processId":        os.Getpid(),
		"rootUri":          fileURI(root),
		"workspaceFolders": []any{map[string]string{"uri": fileURI(root), "name": filepath.Base(root)}},
		"capabilities": map[string]any{
			"general":   map[string]any{"positionEncodings": []string{"utf-16"}},
			"workspace": map[string]any{"configuration": true},
			"textDocument": map[string]any{
				"hover": map[string]any{"contentFormat": []string{"markdown"}},
				"semanticTokens": map[string]any{
					"requests": map[string]any{"full": true}, "formats": []string{"relative"},
					"tokenTypes":     []string{"namespace", "class", "enum", "interface", "typeParameter", "type", "parameter", "variable", "enumMember", "property", "function", "method"},
					"tokenModifiers": []string{},
				},
			},
		},
		"initializationOptions": config,
	}, &init)
	if err == nil {
		err = c.notify("initialized", map[string]any{})
	}
	if err != nil {
		c.close()
		return nil, err
	}
	n.legend = init.Capabilities.SemanticTokensProvider.Legend.TokenTypes
	for _, f := range startFiles(repo) {
		_ = n.openFile(f)
	}
	return n, nil
}

// startFiles picks what to open first. References are searched in the projects the server has
// loaded, so one file of every project is opened; without any project every file counts.
func startFiles(repo tsRepo) []string {
	if len(repo.configs) == 0 {
		return repo.files[:min(len(repo.files), tsMaxOpen)]
	}
	waiting := map[string]bool{} // by project directory: true until a file of it is found
	for _, d := range repo.configs {
		waiting[d] = true
	}
	var out []string
	for _, f := range repo.files {
		dir := f
		for dir != "" {
			i := strings.LastIndexByte(dir, '/')
			dir = dir[:max(i, 0)]
			if first, project := waiting[dir]; project {
				if first {
					waiting[dir] = false
					out = append(out, f)
				}
				break // a file belongs to the nearest project
			}
		}
		if len(out) == len(waiting) || len(out) == tsMaxProject {
			break
		}
	}
	return out
}

func fileURI(full string) string {
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(full)}).String()
}

func (n *tsNavigator) openFile(file string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.open[file] {
		return nil
	}
	full, _, err := resolveSafeRepoPath(n.root, file)
	if err != nil {
		return err
	}
	fi, err := os.Stat(full)
	if err != nil {
		return err
	}
	if fi.Size() > 2<<20 {
		return errors.New("文件过大，不支持跳转")
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return err
	}
	lang := map[string]string{".tsx": "typescriptreact", ".jsx": "javascriptreact", ".js": "javascript", ".mjs": "javascript", ".cjs": "javascript"}[strings.ToLower(filepath.Ext(file))]
	if lang == "" {
		lang = "typescript"
	}
	err = n.client.notify("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": n.uri(file), "languageId": lang, "version": 1, "text": string(raw)},
	})
	if err != nil {
		return errLSPGone
	}
	n.open[file] = true
	return nil
}

func (n *tsNavigator) uri(file string) string {
	return fileURI(filepath.Join(n.root, filepath.FromSlash(file)))
}

type lspRange struct {
	Start struct{ Line, Character int } `json:"start"`
	End   struct{ Line, Character int } `json:"end"`
}

type lspLocation struct {
	URI   string   `json:"uri"`
	Range lspRange `json:"range"`
}

// lspLocations reads null, one location or a list of them.
type lspLocations []lspLocation

func (l *lspLocations) UnmarshalJSON(b []byte) error {
	if len(b) > 0 && b[0] == '{' {
		var one lspLocation
		if err := json.Unmarshal(b, &one); err != nil {
			return err
		}
		*l = lspLocations{one}
		return nil
	}
	return json.Unmarshal(b, (*[]lspLocation)(l))
}

func (n *tsNavigator) locate(ctx context.Context, method, file string, line, col int, extra map[string]any) (lspLocations, error) {
	params := map[string]any{
		"textDocument": map[string]string{"uri": n.uri(file)},
		"position":     map[string]int{"line": line - 1, "character": col},
	}
	for k, v := range extra {
		params[k] = v
	}
	var out lspLocations
	err := n.client.call(ctx, method, params, &out)
	return out, err
}

// inRepo keeps the places in the repository's own source; outside holds the path of one elsewhere.
func (n *tsNavigator) inRepo(locs lspLocations) (in []navLoc, outside string) {
	seen := map[navLoc]bool{}
	for _, l := range locs {
		u, err := url.Parse(l.URI)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(n.root, filepath.FromSlash(u.Path))
		rel = filepath.ToSlash(rel)
		if u.Scheme != "file" || err != nil || !filepath.IsLocal(rel) || strings.Contains("/"+rel, "/node_modules/") {
			outside = u.Path
			continue
		}
		loc := navLoc{File: rel, Line: l.Range.Start.Line + 1, Col: l.Range.Start.Character, End: l.Range.End.Character}
		if l.Range.End.Line != l.Range.Start.Line {
			loc.End = loc.Col
		}
		if !seen[loc] {
			seen[loc] = true
			in = append(in, loc)
		}
	}
	return in, outside
}

var (
	tsFence   = regexp.MustCompile("(?s)^```\\w*\\n(.*?)\\n```\\s*")
	npmModule = regexp.MustCompile(`.*/node_modules/((?:@[^/]+/)?[^/]+)/`)
)

func (n *tsNavigator) Info(ctx context.Context, file string, line, col int) (*navInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, tsCallLimit)
	defer cancel()
	if err := n.openFile(file); err != nil {
		return nil, err
	}
	locs, err := n.locate(ctx, "textDocument/definition", file, line, col, nil)
	if err != nil {
		return nil, err
	}
	info := &navInfo{}
	var outside string
	info.Defs, outside = n.inRepo(locs)
	if len(info.Defs) == 0 && outside != "" {
		info.External = true
		if mod := npmModule.FindStringSubmatch(outside); mod != nil {
			info.URL = "https://www.npmjs.com/package/" + mod[1]
		}
	}
	var hover *struct {
		Contents struct {
			Value string `json:"value"`
		} `json:"contents"`
	}
	// The signature is an extra: without it the definition still counts.
	if n.client.call(ctx, "textDocument/hover", map[string]any{
		"textDocument": map[string]string{"uri": n.uri(file)},
		"position":     map[string]int{"line": line - 1, "character": col},
	}, &hover) == nil && hover != nil {
		text := hover.Contents.Value
		if f := tsFence.FindStringSubmatch(text); f != nil {
			info.Signature = truncateRunes(f[1], 800)
			text = text[len(f[0]):]
		}
		info.Doc = truncateRunes(strings.TrimSpace(text), 1200)
	}
	info.Found = len(locs) > 0 || info.Signature != ""
	return info, nil
}

func (n *tsNavigator) References(ctx context.Context, file string, line, col int) (*navRefs, error) {
	ctx, cancel := context.WithTimeout(ctx, tsCallLimit)
	defer cancel()
	if err := n.openFile(file); err != nil {
		return nil, err
	}
	locs, err := n.locate(ctx, "textDocument/references", file, line, col, map[string]any{"context": map[string]bool{"includeDeclaration": true}})
	if err != nil {
		return nil, err
	}
	res := &navRefs{}
	res.Refs, _ = n.inRepo(locs)
	defs := map[navLoc]bool{}
	if d, err := n.locate(ctx, "textDocument/definition", file, line, col, nil); err == nil {
		in, _ := n.inRepo(d)
		for _, l := range in {
			defs[l] = true
		}
	}
	for i, l := range res.Refs {
		if defs[l] {
			res.Refs[i].Kind = "def"
		}
	}
	if impls, err := n.locate(ctx, "textDocument/implementation", file, line, col, nil); err == nil {
		in, _ := n.inRepo(impls)
		for _, l := range in {
			if !defs[l] {
				res.Impls = append(res.Impls, l)
			}
		}
	}
	return res, nil
}

var tsTokenKinds = map[string]string{
	"namespace": "pkg", "type": "type", "class": "type", "enum": "type", "interface": "type", "typeParameter": "type",
	"parameter": "var", "variable": "var", "property": "field", "enumMember": "field", "function": "func", "method": "func",
}

func (n *tsNavigator) Tokens(ctx context.Context, file string) ([]navToken, error) {
	ctx, cancel := context.WithTimeout(ctx, tsCallLimit)
	defer cancel()
	if err := n.openFile(file); err != nil {
		return nil, err
	}
	var res struct {
		Data []int `json:"data"`
	}
	if err := n.client.call(ctx, "textDocument/semanticTokens/full", map[string]any{"textDocument": map[string]string{"uri": n.uri(file)}}, &res); err != nil {
		return nil, err
	}
	var out []navToken
	line, col := 1, 0
	for i := 0; i+4 < len(res.Data); i += 5 { // line and column are relative to the token before
		if res.Data[i] > 0 {
			line, col = line+res.Data[i], 0
		}
		col += res.Data[i+1]
		if t := res.Data[i+3]; t >= 0 && t < len(n.legend) {
			if kind := tsTokenKinds[n.legend[t]]; kind != "" {
				out = append(out, navToken{Line: line, Col: col, Kind: kind})
			}
		}
	}
	return out, nil
}
