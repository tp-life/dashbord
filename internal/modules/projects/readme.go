package projects

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

const (
	maxReadmeBytes      = 512 << 10 // 512 KiB max rendered README size
	maxReadmeAssetBytes = 10 << 20  // 10 MiB max local image asset
	remoteReadmeTTL     = 5 * time.Minute
)

// ReadmeResult describes a project's README file (local or remote).
type ReadmeResult struct {
	Exists     bool      `json:"exists"`
	Path       string    `json:"path,omitempty"`
	Name       string    `json:"name,omitempty"`
	Format     string    `json:"format,omitempty"` // "markdown" | "text"
	Content    string    `json:"content,omitempty"`
	Size       int64     `json:"size,omitempty"`
	Truncated  bool      `json:"truncated,omitempty"`
	Source     string    `json:"source,omitempty"` // "local" | "remote"
	UpdatedAt  time.Time `json:"updated_at,omitempty"`
	HTMLURL    string    `json:"html_url,omitempty"`
	RawBaseURL string    `json:"raw_base_url,omitempty"`
}

type readmeCacheEntry struct {
	repo    string
	result  ReadmeResult
	fetched time.Time
}

type readmeCache struct {
	mu sync.Mutex
	by map[string]*readmeCacheEntry
}

func (m *Module) mountReadme(r chi.Router) {
	r.Get("/projects-hub/{id}/readme", m.handleReadme)
	r.Get("/projects-hub/{id}/readme/asset", m.handleReadmeAsset)
}

func (m *Module) handleReadme(w http.ResponseWriter, r *http.Request) {
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, http.StatusNotFound, errors.New("项目不存在"))
			return
		}
		writeErr(w, http.StatusInternalServerError, err)
		return
	}

	dir := expandHome(p.LocalDir)
	if dir != "" {
		if res, ok := readLocalReadme(dir); ok {
			writeJSON(w, http.StatusOK, res)
			return
		}
		// If the local directory exists (just has no README), do not fall back to remote.
		if fi, statErr := os.Stat(dir); statErr == nil && fi.IsDir() {
			writeJSON(w, http.StatusOK, ReadmeResult{Exists: false})
			return
		}
	}

	// Remote-reference project (or missing local directory): try GitHub API if available.
	refresh := r.URL.Query().Get("refresh") == "1"
	if res, ok := m.readRemoteReadme(r.Context(), p, refresh); ok {
		writeJSON(w, http.StatusOK, res)
		return
	}
	writeJSON(w, http.StatusOK, ReadmeResult{Exists: false})
}

func readmeCandidateRank(name string) (rank int, format string, ok bool) {
	switch strings.ToLower(name) {
	case "readme.md":
		return 1, "markdown", true
	case "readme.markdown", "readme.mdown", "readme.mkd":
		return 2, "markdown", true
	case "readme.mdx":
		return 3, "markdown", true
	case "readme.txt":
		return 4, "text", true
	case "readme":
		return 5, "text", true
	default:
		return 0, "", false
	}
}

func readLocalReadme(root string) (ReadmeResult, bool) {
	searchDirs := []string{"", ".github", "docs"}
	for _, sub := range searchDirs {
		targetDir := root
		if sub != "" {
			targetDir = filepath.Join(root, sub)
		}
		entries, err := os.ReadDir(targetDir)
		if err != nil {
			continue
		}
		type cand struct {
			name   string
			rank   int
			format string
		}
		var cands []cand
		for _, e := range entries {
			rank, format, ok := readmeCandidateRank(e.Name())
			if !ok {
				continue
			}
			cands = append(cands, cand{name: e.Name(), rank: rank, format: format})
		}
		if len(cands) == 0 {
			continue
		}
		sort.Slice(cands, func(i, j int) bool {
			if cands[i].rank != cands[j].rank {
				return cands[i].rank < cands[j].rank
			}
			if cands[i].name == "README.md" {
				return true
			}
			if cands[j].name == "README.md" {
				return false
			}
			return cands[i].name < cands[j].name
		})
		for _, c := range cands {
			full := filepath.Join(targetDir, c.name)
			fi, err := os.Stat(full)
			if err != nil || !fi.Mode().IsRegular() {
				continue
			}
			content, truncated, err := readCappedUTF8(full, maxReadmeBytes)
			if err != nil {
				continue
			}
			relPath := c.name
			if sub != "" {
				relPath = sub + "/" + c.name
			}
			return ReadmeResult{
				Exists:    true,
				Path:      relPath,
				Name:      c.name,
				Format:    c.format,
				Content:   content,
				Size:      fi.Size(),
				Truncated: truncated,
				Source:    "local",
				UpdatedAt: fi.ModTime().UTC(),
			}, true
		}
	}
	return ReadmeResult{}, false
}

func readCappedUTF8(full string, limit int64) (string, bool, error) {
	f, err := os.Open(full)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	buf, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", false, err
	}
	truncated := int64(len(buf)) > limit
	if truncated {
		buf = buf[:limit]
		buf = trimIncompleteUTF8(buf)
	}
	return string(buf), truncated, nil
}

func trimIncompleteUTF8(b []byte) []byte {
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return b
}

func (m *Module) readRemoteReadme(ctx context.Context, p *store.Project, refresh bool) (ReadmeResult, bool) {
	ghRepo := strings.TrimSpace(p.GithubRepo)
	if ghRepo == "" && p.RepoRemote != "" {
		ghRepo = githubRepoFromURL(p.RepoRemote)
	}
	if ghRepo == "" || !strings.Contains(ghRepo, "/") {
		return ReadmeResult{}, false
	}

	if !refresh {
		m.readme.mu.Lock()
		if ent, ok := m.readme.by[p.ID]; ok && ent.repo == ghRepo && time.Since(ent.fetched) < remoteReadmeTTL {
			res := ent.result
			m.readme.mu.Unlock()
			return res, res.Exists
		}
		m.readme.mu.Unlock()
	}

	apiBase := githubAPI
	if m.gh != nil && m.gh.base != "" {
		apiBase = strings.TrimRight(m.gh.base, "/")
	}
	token := ""
	viaProxy := false
	if p.GitAccountID != "" && p.GitAccountID != BuiltinGitHubAccountID {
		if acct, err := m.st.GetGitAccount(p.GitAccountID); err == nil && acct.Provider == store.GitProviderGitHub {
			token = acct.Token
			viaProxy = acct.ViaProxy
			if acct.BaseURL != "" {
				b := githubAPIBase(acct.BaseURL)
				if !strings.EqualFold(strings.TrimRight(acct.BaseURL, "/"), "https://github.com") || m.gh == nil || m.gh.base == "" {
					apiBase = b
				}
			}
		}
	}
	if token == "" && m.gh != nil && m.gh.auth != nil {
		if tok, _, err := m.gh.auth.token(ctx); err == nil {
			token = tok
		}
	}

	client, err := m.providerHTTPClient(ctx, viaProxy)
	if err != nil {
		client = &http.Client{Timeout: githubTimeout}
	}
	reqCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()

	owner, repo, _ := strings.Cut(ghRepo, "/")
	endpoint := apiBase + "/repos/" + url.PathEscape(owner) + "/" + url.PathEscape(repo) + "/readme"
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ReadmeResult{}, false
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", githubAPIVer)
	req.Header.Set("User-Agent", "dashbord")

	resp, err := client.Do(req)
	if err != nil {
		return ReadmeResult{}, false
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		m.cacheReadme(p.ID, ghRepo, ReadmeResult{Exists: false})
		return ReadmeResult{}, false
	}
	if resp.StatusCode >= 300 {
		return ReadmeResult{}, false
	}

	var payload struct {
		Name        string `json:"name"`
		Path        string `json:"path"`
		Size        int64  `json:"size"`
		Encoding    string `json:"encoding"`
		Content     string `json:"content"`
		HTMLURL     string `json:"html_url"`
		DownloadURL string `json:"download_url"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&payload); err != nil {
		return ReadmeResult{}, false
	}

	var rawBytes []byte
	if strings.EqualFold(payload.Encoding, "base64") {
		cleaned := strings.ReplaceAll(strings.ReplaceAll(payload.Content, "\n", ""), "\r", "")
		dec, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			return ReadmeResult{}, false
		}
		rawBytes = dec
	} else {
		rawBytes = []byte(payload.Content)
	}

	truncated := int64(len(rawBytes)) > maxReadmeBytes
	if truncated {
		rawBytes = trimIncompleteUTF8(rawBytes[:maxReadmeBytes])
	}

	_, format, ok := readmeCandidateRank(payload.Name)
	if !ok {
		ext := strings.ToLower(path.Ext(payload.Name))
		if ext == ".md" || ext == ".markdown" || ext == ".mdx" || ext == ".mkd" || ext == ".mdown" {
			format = "markdown"
		} else {
			format = "text"
		}
	}

	rawBase := ""
	if payload.DownloadURL != "" {
		if u, err := url.Parse(payload.DownloadURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
			suffix := "/" + strings.TrimPrefix(path.Clean("/"+payload.Path), "/")
			if payload.Path != "" && strings.HasSuffix(u.Path, suffix) {
				u.Path = strings.TrimSuffix(u.Path, suffix)
			} else {
				u.Path = path.Dir(u.Path)
			}
			u.RawQuery = ""
			u.Fragment = ""
			rawBase = strings.TrimRight(u.String(), "/")
		}
	}

	size := payload.Size
	if size <= 0 {
		size = int64(len(rawBytes))
	}
	res := ReadmeResult{
		Exists:     true,
		Path:       payload.Path,
		Name:       payload.Name,
		Format:     format,
		Content:    string(rawBytes),
		Size:       size,
		Truncated:  truncated,
		Source:     "remote",
		HTMLURL:    payload.HTMLURL,
		RawBaseURL: rawBase,
	}
	m.cacheReadme(p.ID, ghRepo, res)
	return res, true
}

func (m *Module) cacheReadme(projectID, repo string, res ReadmeResult) {
	m.readme.mu.Lock()
	if m.readme.by == nil {
		m.readme.by = map[string]*readmeCacheEntry{}
	}
	m.readme.by[projectID] = &readmeCacheEntry{
		repo:    repo,
		result:  res,
		fetched: time.Now(),
	}
	m.readme.mu.Unlock()
}

var allowedReadmeAssetExts = map[string]string{
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".gif":  "image/gif",
	".webp": "image/webp",
	".svg":  "image/svg+xml",
	".ico":  "image/x-icon",
	".avif": "image/avif",
	".bmp":  "image/bmp",
}

func (m *Module) handleReadmeAsset(w http.ResponseWriter, r *http.Request) {
	_, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	rawPath := strings.TrimSpace(r.URL.Query().Get("path"))
	if rawPath == "" || strings.ContainsRune(rawPath, 0) {
		writeErr(w, http.StatusBadRequest, errors.New("缺少资源路径"))
		return
	}
	normalized := strings.ReplaceAll(rawPath, "\\", "/")
	for _, seg := range strings.Split(normalized, "/") {
		if seg == ".." {
			writeErr(w, http.StatusForbidden, errors.New("不允许访问项目目录之外的文件"))
			return
		}
	}
	if strings.HasPrefix(normalized, "/") {
		writeErr(w, http.StatusBadRequest, errors.New("非法的资源路径"))
		return
	}
	relReq := path.Clean(normalized)
	if relReq == "" || relReq == "." || strings.HasPrefix(relReq, "..") {
		writeErr(w, http.StatusBadRequest, errors.New("非法的资源路径"))
		return
	}

	ext := strings.ToLower(path.Ext(relReq))
	contentType, allowed := allowedReadmeAssetExts[ext]
	if !allowed {
		writeErr(w, http.StatusForbidden, errors.New("仅允许加载 README 图片资源"))
		return
	}

	rootReal, err := filepath.EvalSymlinks(dir)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("项目目录不存在"))
		return
	}
	candidate := filepath.Join(rootReal, filepath.FromSlash(relReq))
	fileReal, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("资源不存在"))
		return
	}
	rel, err := filepath.Rel(rootReal, fileReal)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		writeErr(w, http.StatusForbidden, errors.New("不允许访问项目目录之外的文件"))
		return
	}

	f, err := os.Open(fileReal)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("资源不存在"))
		return
	}
	defer f.Close()

	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, errors.New("资源不存在"))
		return
	}
	if fi.Size() > maxReadmeAssetBytes {
		writeErr(w, http.StatusRequestEntityTooLarge, errors.New("图片资源过大"))
		return
	}

	if contentType == "" {
		contentType = mime.TypeByExtension(ext)
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, max-age=60")
	if ext == ".svg" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	}
	http.ServeContent(w, r, fi.Name(), fi.ModTime(), f)
}
