package codelab

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/tp-life/dashbord/pkg/workbench/events"
	"github.com/tp-life/dashbord/pkg/workbench/module"
	wbstore "github.com/tp-life/dashbord/pkg/workbench/store"
	"github.com/tp-life/dashbord/pkg/workbench/syncer"

	"github.com/go-chi/chi/v5"
)

//go:embed data/recommended.json
var recommendedRaw []byte

// RecommendedRepo is an entry in the built-in curated Go open-source reading list.
type RecommendedRepo struct {
	Repo       string `json:"repo"`
	RemoteURL  string `json:"remote_url"`
	Name       string `json:"name"`
	Focus      string `json:"focus"`
	Difficulty int    `json:"difficulty"`
	Ref        string `json:"ref"`
	Subdir     string `json:"subdir"`
	StartFile  string `json:"start_file"`
	Reason     string `json:"reason"`
}

type NoteSink interface {
	CreateFromMarkdown(parentID, title, md string) (*CreatedNote, error)
}

// Module implements the Source Reading Assistant ("源码", ID "codelab").
type Module struct {
	Store        *Store
	Events       *events.Bus
	AI           LLMStreamer
	Notes        NoteSink
	Projects     ProjectSource
	DataDir      string
	LocalAllowed func() bool // false in server-only deployments where host filesystem access is disabled

	ctx     context.Context // ends background clones on Close
	stop    context.CancelFunc
	cloneMu sync.Mutex
	clones  map[string]*CloneStatus // by repo ID: running, or failed until the next try

	quizMu sync.Mutex // quizzes are read, changed and saved as a whole

	analysisMu   sync.Mutex
	lastKey      string // most recent analysis, so symbol lookups do not decode it every time
	lastAnalysis *AnalysisResult

	navMu    sync.Mutex
	goNav    *goIndex // navigation index of the Go repository read last
	goNavKey string

	tsMu      sync.Mutex
	tsNav     *tsNavigator // running language server
	tsPrint   string       // files it was started with
	tsChecked time.Time
	tsTimer   *time.Timer

	tsInstallMu  sync.Mutex
	tsInstalling bool
	tsInstallErr string
}

func (m *Module) localAllowed() bool {
	if m.LocalAllowed == nil {
		return true
	}
	return m.LocalAllowed()
}

// New creates the codelab module backed by the host kernel's *wbstore.Store.
func New(wb *wbstore.Store, bus *events.Bus, aiSvc LLMStreamer, noteSink NoteSink, dataDir string) *Module {
	return NewWithStore(NewStore(wb), bus, aiSvc, noteSink, dataDir)
}

// NewWithStore creates the codelab module using a pre-configured *Store.
func NewWithStore(st *Store, bus *events.Bus, aiSvc LLMStreamer, noteSink NoteSink, dataDir string) *Module {
	m := &Module{
		Store:   st,
		Events:  bus,
		AI:      aiSvc,
		Notes:   noteSink,
		DataDir: dataDir,
		clones:  map[string]*CloneStatus{},
	}
	m.ctx, m.stop = context.WithCancel(context.Background())
	return m
}

// Migrations declares the SQLite schema for standalone workbench hosts.
func (m *Module) Migrations() []module.Migration { return Migrations() }

// SyncAdapter returns the codelab module's multi-device sync adapter.
func (m *Module) SyncAdapter() syncer.Adapter { return NewCodelabAdapter(m.Store) }

// aiReady reports whether an AI model is configured (the service itself always exists in the app).
func (m *Module) aiReady() bool { return m.AI != nil && m.AI.Configured() }

func (m *Module) ID() string { return "codelab" }

func (m *Module) Close() error {
	m.stop()
	m.stopTS()
	return nil
}

func (m *Module) emitChanged() {
	if m.Events != nil {
		m.Events.Publish(events.Event{
			Type:     TypeCodelabChanged,
			Source:   m.ID(),
			Severity: events.SeverityInfo,
			Summary:  "codelab updated",
		})
	}
}

func (m *Module) cloneRoot() string {
	if loc, err := m.Store.GetCodelabLocalSettings(); err == nil && loc.CloneRoot != "" {
		return loc.CloneRoot
	}
	return filepath.Join(m.DataDir, "codelab")
}

func (m *Module) Summary(_ context.Context) (module.Summary, error) {
	repos, _ := m.Store.ListCodelabRepos()
	routes, _ := m.Store.ListCodelabRoutes("")
	progs, _ := m.Store.ListCodelabProgress("")
	headline := "暂无阅读中的开源仓库"
	if len(repos) > 0 {
		headline = fmt.Sprintf("正在读 %s · 共 %d 个仓库", repos[0].DisplayName, len(repos))
	}
	return module.Summary{
		ModuleID:  m.ID(),
		Title:     "源码",
		Kind:      module.KindBuiltin,
		State:     module.ToneOK,
		Headline:  headline,
		UpdatedAt: time.Now().UTC(),
		Metrics: []module.Metric{
			{Key: "repos", Label: "仓库", Value: strconv.Itoa(len(repos))},
			{Key: "routes", Label: "路线", Value: strconv.Itoa(len(routes))},
			{Key: "steps_done", Label: "已完成步骤", Value: strconv.Itoa(len(progs))},
		},
	}, nil
}

func (m *Module) Mount(r chi.Router) {
	r.Route("/codelab", func(r chi.Router) {
		r.Get("/recommended", m.handleRecommended)
		r.Get("/projects-importable", m.handleImportableProjects)
		r.Get("/settings", m.handleGetSettings)
		r.Put("/settings", m.handlePutSettings)

		r.Get("/repos", m.handleListRepos)
		r.Post("/repos", m.handleAddRepo)
		r.Get("/repos/{id}", m.handleGetRepo)
		r.Delete("/repos/{id}", m.handleDeleteRepo)
		r.Post("/repos/{id}/clone", m.handleCloneRepo)
		r.Post("/repos/{id}/checkout", m.handleCheckoutRepo)
		r.Post("/repos/{id}/analyze", m.handleAnalyzeRepo)
		r.Get("/repos/{id}/analysis", m.handleGetAnalysis)
		r.Get("/repos/{id}/file", m.handleReadFile)
		r.Get("/repos/{id}/tree", m.handleTree)
		r.Get("/repos/{id}/search", m.handleSearch)
		r.Get("/repos/{id}/callgraph", m.handleCallGraph)
		r.Get("/repos/{id}/symbol", m.handleFindSymbol)
		m.mountNav(r)

		// AI 导读
		r.Post("/repos/{id}/map", m.handleGenMap)
		r.Post("/repos/{id}/routes", m.handleGenRoute)
		r.Delete("/routes/{id}", m.handleDeleteRoute)
		r.Put("/routes/{id}/steps/{idx}", m.handleToggleProgress)
		r.Post("/repos/{id}/ask", m.handleAsk)
		r.Delete("/qa/{id}", m.handleDeleteQA)
		r.Post("/repos/{id}/quiz", m.handleQuiz)
		r.Post("/repos/{id}/export-note", m.handleExportNote)

		// Line marks & files read
		r.Post("/repos/{id}/marks", m.handleSaveMark)
		r.Delete("/marks/{id}", m.handleDeleteMark)
		r.Post("/repos/{id}/read", m.handleToggleFileRead)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (m *Module) handleRecommended(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"items": recommendedRepos()})
}

func recommendedRepos() []RecommendedRepo {
	var list []RecommendedRepo
	_ = json.Unmarshal(recommendedRaw, &list)
	return list
}

// startFile is the suggested entry file of a repository on the curated list.
func startFile(rp *CodelabRepo) string {
	for _, it := range recommendedRepos() {
		if CanonicalRepoRemote(it.RemoteURL) == CanonicalRepoRemote(rp.RemoteURL) {
			return it.StartFile
		}
	}
	return ""
}

func (m *Module) handleImportableProjects(w http.ResponseWriter, r *http.Request) {
	if !m.localAllowed() {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}})
		return
	}
	var projs []ProjectRef
	if m.Projects != nil {
		projs, _ = m.Projects.ListProjects()
	}
	type item struct {
		ID       string `json:"id"`
		Name     string `json:"name"`
		RepoURL  string `json:"repo_url"`
		LocalDir string `json:"local_dir"`
	}
	out := []item{}
	for _, p := range projs {
		if strings.TrimSpace(p.LocalDir) != "" {
			out = append(out, item{ID: p.ID, Name: p.Name, RepoURL: gitOriginURL(p.LocalDir), LocalDir: p.LocalDir})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (m *Module) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	cfg, _ := m.Store.GetCodelabSettings()
	loc, _ := m.Store.GetCodelabLocalSettings()
	writeJSON(w, http.StatusOK, map[string]any{
		"settings":            cfg,
		"local":               loc,
		"effective_clone_dir": m.cloneRoot(),
	})
}

func (m *Module) handlePutSettings(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Settings *CodelabSettings      `json:"settings"`
		Local    *CodelabLocalSettings `json:"local"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if body.Settings != nil {
		_ = m.Store.SaveCodelabSettings(*body.Settings)
	}
	if body.Local != nil {
		if strings.TrimSpace(body.Local.CloneRoot) != "" && !m.localAllowed() {
			writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前为服务器部署模式，不支持自定义本机克隆目录"})
			return
		}
		_ = m.Store.SaveCodelabLocalSettings(*body.Local)
	}
	m.emitChanged()
	m.handleGetSettings(w, r)
}

func (m *Module) handleListRepos(w http.ResponseWriter, r *http.Request) {
	repos, _ := m.Store.ListCodelabRepos()
	routes, _ := m.Store.ListCodelabRoutes("")
	progs, _ := m.Store.ListCodelabProgress("")
	reads, _ := m.Store.ListCodelabFilesRead("", "")

	routeSteps := map[string]int{}
	repoRoutes := map[string][]string{}
	for _, rt := range routes {
		routeSteps[rt.ID] = len(rt.Steps)
		repoRoutes[rt.RepoID] = append(repoRoutes[rt.RepoID], rt.ID)
	}
	progCount := map[string]int{}
	for _, p := range progs {
		progCount[p.RouteID]++
	}
	type version struct{ repo, commit string }
	readCount := map[version]int{}
	for _, rd := range reads {
		readCount[version{rd.RepoID, rd.Commit}]++
	}

	// 继续阅读: the first open step of the route used last, and when the repository was last read.
	stepDone := map[string]map[int]bool{}
	routeUsed := map[string]int64{}
	for _, p := range progs {
		if stepDone[p.RouteID] == nil {
			stepDone[p.RouteID] = map[int]bool{}
		}
		stepDone[p.RouteID][p.StepIndex] = true
		routeUsed[p.RouteID] = max(routeUsed[p.RouteID], p.DoneAt)
	}
	lastActive := map[string]int64{}
	for _, rd := range reads {
		lastActive[rd.RepoID] = max(lastActive[rd.RepoID], rd.ReadAt)
	}
	type nextStep struct {
		CodelabRouteStep
		RouteID string `json:"route_id"`
		Goal    string `json:"goal"`
		Index   int    `json:"index"`
		Total   int    `json:"total"`
		used    int64
	}
	next := map[string]*nextStep{}
	for _, rt := range routes {
		used := max(rt.CreatedAt, routeUsed[rt.ID])
		lastActive[rt.RepoID] = max(lastActive[rt.RepoID], used)
		if cur := next[rt.RepoID]; cur != nil && cur.used >= used {
			continue
		}
		for i, st := range rt.Steps {
			if !stepDone[rt.ID][i] {
				next[rt.RepoID] = &nextStep{CodelabRouteStep: st, RouteID: rt.ID, Goal: rt.Goal, Index: i, Total: len(rt.Steps), used: used}
				break
			}
		}
	}

	type repoView struct {
		CodelabRepo
		RoutesCount int `json:"routes_count"`
		StepsTotal  int `json:"steps_total"`
		StepsDone   int `json:"steps_done"`
		FilesRead   int `json:"files_read"`
		// Clone is set while a clone is running or after one failed.
		Clone        *CloneStatus `json:"clone,omitempty"`
		LastActiveAt int64        `json:"last_active_at,omitempty"`
		NextStep     *nextStep    `json:"next_step,omitempty"`
	}
	out := make([]repoView, 0, len(repos))
	for _, rp := range repos {
		// Verify local directory still exists on disk
		rp.Cloned = dirExists(rp.LocalDir)
		tot, done := 0, 0
		for _, rid := range repoRoutes[rp.ID] {
			tot += routeSteps[rid]
			done += progCount[rid]
		}
		out = append(out, repoView{
			CodelabRepo: rp,
			RoutesCount: len(repoRoutes[rp.ID]),
			StepsTotal:  tot,
			StepsDone:   done,
			FilesRead:   readCount[version{rp.ID, rp.Commit}],
			Clone:       m.cloneStatus(rp.ID),

			LastActiveAt: lastActive[rp.ID],
			NextStep:     next[rp.ID],
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": out})
}

func (m *Module) handleAddRepo(w http.ResponseWriter, r *http.Request) {
	var body struct {
		RemoteURL   string `json:"remote_url"`
		DisplayName string `json:"display_name"`
		Ref         string `json:"ref"`
		Subdir      string `json:"subdir"`
		ProjectID   string `json:"project_id"`
		LocalDir    string `json:"local_dir"`
		AutoClone   bool   `json:"auto_clone"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}

	// Optional: import from existing project
	if body.ProjectID != "" && m.Projects != nil {
		if proj, err := m.Projects.GetProject(body.ProjectID); err == nil && proj != nil {
			if body.LocalDir == "" {
				body.LocalDir = proj.LocalDir
			}
			if body.RemoteURL == "" && body.LocalDir != "" {
				body.RemoteURL = gitOriginURL(body.LocalDir)
			}
			if body.DisplayName == "" {
				body.DisplayName = proj.Name
			}
		}
	}
	if body.RemoteURL == "" && body.LocalDir == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请填写 GitHub 仓库地址或选择本地项目"})
		return
	}
	if body.LocalDir != "" && !m.localAllowed() {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "当前为服务器部署模式，不支持绑定本机目录"})
		return
	}
	body.RemoteURL = strings.TrimSpace(body.RemoteURL)
	body.Ref = strings.TrimSpace(body.Ref)
	if body.Ref != "" {
		if err := validateGitRef(body.Ref); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if body.RemoteURL != "" && !strings.HasPrefix(body.RemoteURL, "local://") {
		if err := validateGitRemoteURL(body.RemoteURL); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}
	}
	if body.RemoteURL == "" && body.LocalDir != "" {
		body.RemoteURL = gitOriginURL(body.LocalDir)
		if body.RemoteURL == "" {
			body.RemoteURL = "local://" + filepath.Base(body.LocalDir)
		}
	}
	if body.DisplayName == "" {
		body.DisplayName = inferRepoDisplayName(body.RemoteURL)
	}
	// Adding a known repository again opens it: its version, notes and progress stay as they are.
	if cur, err := m.Store.GetCodelabRepo(CodelabRepoID(body.RemoteURL)); err == nil {
		if body.LocalDir != "" && !dirExists(cur.LocalDir) {
			_ = m.Store.SaveCodelabRepoLocal(CodelabRepoLocal{RepoID: cur.ID, LocalDir: body.LocalDir, Source: "project", ProjectID: body.ProjectID})
		} else if body.AutoClone && !dirExists(cur.LocalDir) {
			m.startClone(*cur, false)
		}
		full, _ := m.Store.GetCodelabRepo(cur.ID)
		m.emitChanged()
		writeJSON(w, http.StatusOK, map[string]any{"repo": full, "existed": true})
		return
	}
	commit := ""
	if body.LocalDir != "" {
		commit = gitHeadCommit(body.LocalDir)
		if body.Ref == "" {
			body.Ref = gitCurrentRef(body.LocalDir)
		}
	}

	saved, err := m.Store.SaveCodelabRepo(CodelabRepo{
		RemoteURL:   body.RemoteURL,
		DisplayName: body.DisplayName,
		Ref:         body.Ref,
		Commit:      commit,
		Subdir:      strings.Trim(strings.TrimSpace(body.Subdir), "/"),
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if body.LocalDir != "" {
		// "project": a directory of the user, which is read but never switched to another version.
		_ = m.Store.SaveCodelabRepoLocal(CodelabRepoLocal{
			RepoID:    saved.ID,
			LocalDir:  body.LocalDir,
			Source:    "project",
			ProjectID: body.ProjectID,
		})
	} else if body.AutoClone {
		m.startClone(*saved, false)
	}
	full, _ := m.Store.GetCodelabRepo(saved.ID)
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]any{"repo": full})
}

func dirExists(dir string) bool {
	if dir == "" {
		return false
	}
	st, err := os.Stat(dir)
	return err == nil && st.IsDir()
}

func (m *Module) handleGetRepo(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rp, err := m.Store.GetCodelabRepo(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	rp.Cloned = dirExists(rp.LocalDir)
	maps, _ := m.Store.ListCodelabMaps(id)
	routes, _ := m.Store.ListCodelabRoutes(id)
	marks, _ := m.Store.ListCodelabMarks(id, "")
	quizzes, _ := m.Store.ListCodelabQuizzes(id)
	qas, _ := m.Store.ListCodelabQA(id)
	allReads, _ := m.Store.ListCodelabFilesRead(id, "")
	reads := []CodelabFileRead{} // of the current version
	for _, rd := range allReads {
		if rd.Commit == rp.Commit {
			reads = append(reads, rd)
		}
	}

	type routeWithProg struct {
		CodelabRoute
		Progress []CodelabProgress `json:"progress"`
	}
	rws := make([]routeWithProg, 0, len(routes))
	for _, rt := range routes {
		pr, _ := m.Store.ListCodelabProgress(rt.ID)
		rws = append(rws, routeWithProg{CodelabRoute: rt, Progress: pr})
	}

	var curMap *CodelabMap
	if len(maps) > 0 {
		curMap = &maps[0]
		for i := range maps {
			if maps[i].Commit == rp.Commit {
				curMap = &maps[i]
				break
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"repo":       rp,
		"map":        curMap,
		"routes":     rws,
		"marks":      marks,
		"qa":         qas,
		"files_read": reads,
		"clone":      m.cloneStatus(id),
		"start_file": startFile(rp),
		"quizzes":    quizzes,
		"switchable": rp.Cloned && rp.Source == "clone" && m.ownsDir(rp.LocalDir),
	})
}

func (m *Module) handleDeleteRepo(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteCodelabRepo(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// analysisVersion invalidates cached analyses whose format or symbol naming changed.
const analysisVersion = "v3"

// getOrRunAnalysis returns the analysis of the files as they are on disk now: the cached one is
// used only while no Go file changed, which matters for the user's own projects.
func (m *Module) getOrRunAnalysis(rp *CodelabRepo, force bool) (*AnalysisResult, error) {
	if !dirExists(rp.LocalDir) {
		return nil, errors.New("仓库尚未克隆到本机")
	}
	m.analysisMu.Lock() // concurrent requests for one repository must not analyze it twice
	defer m.analysisMu.Unlock()
	key := rp.ID + "|" + analysisVersion + "|" + rp.Commit + "|" + rp.Subdir
	fp := sourceFingerprint(rp.LocalDir, rp.Subdir)
	if !force {
		if m.lastKey == key && m.lastAnalysis.Fingerprint == fp {
			return m.lastAnalysis, nil
		}
		if gz, _, err := m.Store.GetCodelabAnalysisCache(key); err == nil {
			if res, derr := DecompressAnalysis(gz); derr == nil && res.Fingerprint == fp {
				m.lastKey, m.lastAnalysis = key, res
				return res, nil
			}
		}
	}
	res, err := AnalyzeRepo(rp.LocalDir, rp.Subdir)
	if err != nil {
		return nil, err
	}
	res.Fingerprint = fp
	if gz, cerr := CompressAnalysis(res); cerr == nil {
		_ = m.Store.SaveCodelabAnalysisCache(key, gz)
	}
	m.lastKey, m.lastAnalysis = key, res
	return res, nil
}

func (m *Module) handleAnalyzeRepo(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	res, err := m.getOrRunAnalysis(rp, true)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleGetAnalysis(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	res, err := m.getOrRunAnalysis(rp, false)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"analyzed": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) handleReadFile(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil || rp.LocalDir == "" {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库未克隆"})
		return
	}
	full, rel, err := resolveSafeRepoPath(rp.LocalDir, r.URL.Query().Get("path"))
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, os.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "文件不存在"})
		return
	}
	if len(raw) > 2<<20 {
		raw = raw[:2<<20]
	}
	writeJSON(w, http.StatusOK, map[string]any{"path": filepath.ToSlash(rel), "content": string(raw)})
}

func (m *Module) handleCallGraph(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	res, err := m.getOrRunAnalysis(rp, false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sym := strings.TrimSpace(r.URL.Query().Get("symbol"))
	dir := r.URL.Query().Get("dir")
	if dir != "up" {
		dir = "down"
	}
	depth, _ := strconv.Atoi(r.URL.Query().Get("depth"))
	if depth <= 0 {
		cfg, _ := m.Store.GetCodelabSettings()
		depth = cfg.CallGraphDepth
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"symbol": sym,
		"dir":    dir,
		"edges":  ExpandCallGraph(res, sym, dir, depth),
	})
}

func (m *Module) handleFindSymbol(w http.ResponseWriter, r *http.Request) {
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	res, err := m.getOrRunAnalysis(rp, false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	name := strings.TrimSpace(r.URL.Query().Get("name"))
	var defs []SymbolDef
	for _, s := range res.Symbols {
		if s.Name == name || s.Full == name {
			defs = append(defs, s)
		}
	}
	callers := ExpandCallGraph(res, name, "up", 1)
	callees := ExpandCallGraph(res, name, "down", 1)
	writeJSON(w, http.StatusOK, map[string]any{"name": name, "defs": defs, "callers": callers, "callees": callees})
}

// ---------------------------------------------------------------- AI 导读

func (m *Module) handleGenMap(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	analysis, err := m.getOrRunAnalysis(rp, false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	readme := ""
	for _, name := range []string{"README.md", "readme.md"} {
		if full, _, rErr := resolveSafeRepoPath(rp.LocalDir, name); rErr == nil {
			if b, e := os.ReadFile(full); e == nil {
				readme = truncateRunes(string(b), 2500)
				break
			}
		}
	}
	summaryCtx := formatAnalysisSummary(analysis)
	prompt := fmt.Sprintf(`你正在为开源 Go 仓库「%s」生成架构地图（请严格输出 JSON）：
{
  "one_liner": "一句话说明这个项目的核心价值与设计哲学",
  "mermaid": "flowchart TD\n  ...",
  "summary_md": "中文 Markdown：模块划分、核心数据结构与职责、关键数据流（标注真实包名与核心类型）"
}

静态分析事实（严格以此为准，勿臆造不存在的包或类型）：
%s

README 摘要：
%s`, rp.DisplayName, summaryCtx, readme)

	res, err := m.AI.Stream(r.Context(), LLMRequest{
		System:   "你是 Go 架构专家，严格输出合法 JSON。",
		Messages: []LLMMessage{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	var parsed struct {
		OneLiner  string `json:"one_liner"`
		Mermaid   string `json:"mermaid"`
		SummaryMD string `json:"summary_md"`
	}
	raw := extractJSONObject(res.Text)
	if json.Unmarshal([]byte(raw), &parsed) != nil {
		parsed.SummaryMD = res.Text
		parsed.OneLiner = rp.DisplayName + " 架构解析（AI 生成）"
	}
	saved, err := m.Store.SaveCodelabMap(CodelabMap{
		RepoID:    rp.ID,
		Commit:    rp.Commit,
		OneLiner:  parsed.OneLiner,
		SummaryMD: parsed.SummaryMD,
		Mermaid:   parsed.Mermaid,
		Model:     res.Model,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleGenRoute(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	var body struct {
		Goal string `json:"goal"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Goal) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请填写阅读目标"})
		return
	}
	analysis, err := m.getOrRunAnalysis(rp, false)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	prompt := fmt.Sprintf(`为 Go 仓库「%s」制定一条 8-12 步的源码阅读路线，目标：%s。
严格输出 JSON 数组，每步格式：
{"file":"仓库内真实相对路径.go", "symbol":"核心类型或函数名", "line":1, "question":"带着这个问题读这一步", "est_min":10}

静态分析提供的真实文件与核心类型：
%s`, rp.DisplayName, body.Goal, formatAnalysisSummary(analysis))

	res, err := m.AI.Stream(r.Context(), LLMRequest{
		System:   "你是 Go 源码导读教练，只引用静态分析中真实存在的文件路径，严格输出 JSON 数组。",
		Messages: []LLMMessage{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	steps := validRouteSteps(extractJSONArray[CodelabRouteStep](res.Text), analysis)
	if len(steps) == 0 {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": "AI 没有给出可用的路线（步骤为空，或引用的文件不存在），请重试或换个说法"})
		return
	}
	saved, err := m.Store.SaveCodelabRoute(CodelabRoute{
		RepoID: rp.ID,
		Commit: rp.Commit,
		Goal:   strings.TrimSpace(body.Goal),
		Steps:  steps,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteRoute(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteCodelabRoute(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleToggleProgress(w http.ResponseWriter, r *http.Request) {
	routeID := chi.URLParam(r, "id")
	idx, _ := strconv.Atoi(chi.URLParam(r, "idx"))
	var body struct {
		Done  bool    `json:"done"`
		Notes *string `json:"notes"` // nil keeps the notes
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if rt, err := m.Store.GetCodelabRoute(routeID); err != nil || idx < 0 || idx >= len(rt.Steps) {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "路线或步骤不存在"})
		return
	}
	if body.Done {
		next := CodelabProgress{RouteID: routeID, StepIndex: idx}
		// Writing notes later must not move the day the step was finished.
		if cur, err := m.Store.GetCodelabProgress(CodelabProgressID(routeID, idx)); err == nil {
			next = *cur
		}
		if body.Notes != nil {
			next.Notes = strings.TrimSpace(*body.Notes)
		}
		p, err := m.Store.SaveCodelabProgress(next)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
			return
		}
		m.emitChanged()
		writeJSON(w, http.StatusOK, p)
		return
	}
	_ = m.Store.DeleteCodelabProgress(routeID, idx)
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleAsk(w http.ResponseWriter, r *http.Request) {
	if !m.aiReady() {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未配置 AI 服务"})
		return
	}
	rp, err := m.Store.GetCodelabRepo(chi.URLParam(r, "id"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	var body struct {
		File      string `json:"file"`
		StartLine int    `json:"start_line"`
		EndLine   int    `json:"end_line"`
		Question  string `json:"question"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Question) == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "问题不能为空"})
		return
	}
	analysis, _ := m.getOrRunAnalysis(rp, false)
	// Without a line the question is about the whole file.
	where, pruned := body.File, ""
	if body.StartLine >= 1 {
		body.EndLine = max(body.EndLine, body.StartLine)
		where = fmt.Sprintf("%s:%d-%d", body.File, body.StartLine, body.EndLine)
		pruned = BuildPrunedContext(analysis, rp.LocalDir, body.File, body.StartLine, body.EndLine)
	} else {
		body.StartLine, body.EndLine = 0, 0
		pruned = BuildFileContext(analysis, rp.LocalDir, body.File, fileContextLimit)
	}
	prompt := fmt.Sprintf("仓库：%s\n位置：%s\n\n%s\n\n读者提问：%s\n\n请用中文解释实现原理、设计意图、可能的替代方案及工程取舍，回答中请标注对应行号或符号名。",
		rp.DisplayName, where, pruned, body.Question)
	res, err := m.AI.Stream(r.Context(), LLMRequest{
		System:   "你是资深 Go 源码导读专家，回答严谨、聚焦代码事实。",
		Messages: []LLMMessage{{Role: "user", Content: prompt}},
	}, nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]string{"error": err.Error()})
		return
	}
	qa, err := m.Store.AddCodelabQA(CodelabQA{
		RepoID:    rp.ID,
		File:      body.File,
		StartLine: body.StartLine,
		EndLine:   body.EndLine,
		Question:  strings.TrimSpace(body.Question),
		Answer:    res.Text,
	})
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, qa)
}

// fileContextLimit is how much of one file (in characters) goes into a prompt.
const fileContextLimit = 12000

func (m *Module) handleExportNote(w http.ResponseWriter, r *http.Request) {
	if m.Notes == nil {
		writeJSON(w, http.StatusConflict, map[string]string{"error": "笔记模块未启用"})
		return
	}
	id := chi.URLParam(r, "id")
	rp, err := m.Store.GetCodelabRepo(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	maps, _ := m.Store.ListCodelabMaps(id)
	routes, _ := m.Store.ListCodelabRoutes(id)
	marks, _ := m.Store.ListCodelabMarks(id, "")
	qas, _ := m.Store.ListCodelabQA(id)

	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("# 源码阅读笔记 · %s\n\n", rp.DisplayName))
	sb.WriteString(fmt.Sprintf("- 仓库：%s\n- 版本：%s (`%s`)\n\n", rp.RemoteURL, rp.Ref, rp.Commit))
	if len(maps) > 0 {
		sb.WriteString("## 架构地图\n\n" + maps[0].OneLiner + "\n\n" + maps[0].SummaryMD + "\n\n")
		if maps[0].Mermaid != "" {
			sb.WriteString("```mermaid\n" + maps[0].Mermaid + "\n```\n\n")
		}
	}
	for _, rt := range routes {
		progs, _ := m.Store.ListCodelabProgress(rt.ID)
		pMap := map[int]CodelabProgress{}
		for _, p := range progs {
			pMap[p.StepIndex] = p
		}
		sb.WriteString(fmt.Sprintf("## 阅读路线：%s\n\n", rt.Goal))
		for i, st := range rt.Steps {
			chk := " "
			if _, ok := pMap[i]; ok {
				chk = "x"
			}
			sb.WriteString(fmt.Sprintf("- [%s] `%s` (%s) — %s\n", chk, st.File, st.Symbol, st.Question))
			if p, ok := pMap[i]; ok && p.Notes != "" {
				sb.WriteString("  - 心得：" + p.Notes + "\n")
			}
		}
		sb.WriteString("\n")
	}
	if len(marks) > 0 {
		sb.WriteString("## 行级代码笔记\n\n")
		for _, mk := range marks {
			kind := map[string]string{"question": "疑问", "important": "重点"}[mk.Kind]
			if kind == "" {
				kind = "笔记"
			}
			sb.WriteString(fmt.Sprintf("- `%s:%d` [%s] %s\n", mk.File, mk.Line, kind, mk.Content))
		}
		sb.WriteString("\n")
	}
	if len(qas) > 0 {
		sb.WriteString("## 源码问答记录\n\n")
		for _, q := range qas {
			sb.WriteString(fmt.Sprintf("### %s (`%s:%d`)\n\n%s\n\n", q.Question, q.File, q.StartLine, q.Answer))
		}
	}

	note, err := m.Notes.CreateFromMarkdown("", "源码笔记 · "+rp.DisplayName, sb.String())
	if err != nil {
		status := http.StatusInternalServerError
		if errors.Is(err, module.ErrModuleDisabled) {
			status = http.StatusConflict
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"note_id": note.ID})
}

func (m *Module) handleSaveMark(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rp, err := m.Store.GetCodelabRepo(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	var body CodelabMark
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	body.Content = strings.TrimSpace(body.Content)
	if body.Content == "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "笔记内容不能为空"})
		return
	}
	switch body.Kind {
	case "", "note", "question", "important":
	default:
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "未知的笔记类型"})
		return
	}
	if body.ID != "" { // editing: the location and version stay
		cur, err := m.Store.GetCodelabMark(body.ID)
		if err != nil || cur.RepoID != rp.ID {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "笔记不存在"})
			return
		}
		cur.Kind, cur.Content = body.Kind, body.Content
		body = *cur
	}
	body.RepoID = rp.ID
	if body.Commit == "" {
		body.Commit = rp.Commit
	}
	saved, err := m.Store.SaveCodelabMark(body)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, saved)
}

func (m *Module) handleDeleteMark(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteCodelabMark(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleDeleteQA(w http.ResponseWriter, r *http.Request) {
	if err := m.Store.DeleteCodelabQA(chi.URLParam(r, "id")); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (m *Module) handleToggleFileRead(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	rp, err := m.Store.GetCodelabRepo(id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "仓库不存在"})
		return
	}
	var body struct {
		Path string `json:"path"`
		Read bool   `json:"read"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if body.Read {
		rd, _ := m.Store.MarkCodelabFileRead(rp.ID, rp.Commit, body.Path)
		m.emitChanged()
		writeJSON(w, http.StatusOK, rd)
		return
	}
	_ = m.Store.UnmarkCodelabFileRead(rp.ID, rp.Commit, body.Path)
	m.emitChanged()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---------------------------------------------------------------- Helpers

var (
	gitSCPURLRe = regexp.MustCompile(`^[A-Za-z0-9._-]+@[A-Za-z0-9._-]+:[A-Za-z0-9._/@~-]+$`)
	gitRefRe    = regexp.MustCompile(`^[A-Za-z0-9._/@][A-Za-z0-9._/@+-]*$`)
)

func validateGitRemoteURL(raw string) error {
	s := strings.TrimSpace(raw)
	if s == "" {
		return errors.New("仓库地址不能为空")
	}
	if strings.HasPrefix(s, "-") {
		return errors.New("仓库地址不能以 - 开头")
	}
	if strings.ContainsAny(s, " \t\r\n\x00") {
		return errors.New("仓库地址包含非法空白或控制字符")
	}
	if gitSCPURLRe.MatchString(s) {
		return nil
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" {
		return errors.New("仓库地址格式不正确（仅支持 https://、http://、ssh:// 或 git@host:path）")
	}
	switch strings.ToLower(u.Scheme) {
	case "https", "http", "ssh":
		return nil
	default:
		return errors.New("不支持的仓库协议（仅支持 https://、http://、ssh:// 或 git@host:path）")
	}
}

func validateGitRef(ref string) error {
	s := strings.TrimSpace(ref)
	if s == "" {
		return nil
	}
	if strings.HasPrefix(s, "-") || strings.Contains(s, "..") || strings.Contains(s, "@{") || !gitRefRe.MatchString(s) {
		return errors.New("分支/标签/Commit 名称包含非法字符")
	}
	return nil
}

func safeCloneDest(cloneRoot, remoteURL string) (string, error) {
	ownerRepo := inferRepoDisplayName(remoteURL)
	if u, err := url.Parse(ownerRepo); err == nil && u.Scheme != "" {
		ownerRepo = strings.Trim(u.Host+"/"+strings.TrimLeft(u.Path, "/"), "/")
	}
	ownerRepo = strings.ReplaceAll(ownerRepo, "\\", "/")
	ownerRepo = strings.ReplaceAll(ownerRepo, ":", "/")
	var parts []string
	for _, seg := range strings.Split(ownerRepo, "/") {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." || seg == ".." {
			continue
		}
		parts = append(parts, seg)
	}
	if len(parts) == 0 {
		return "", errors.New("无法推导仓库克隆目录")
	}
	absRoot, err := filepath.Abs(filepath.Clean(cloneRoot))
	if err != nil {
		return "", err
	}
	dest := filepath.Join(append([]string{absRoot}, parts...)...)
	absDest, err := filepath.Abs(filepath.Clean(dest))
	if err != nil {
		return "", err
	}
	if absDest == absRoot || !strings.HasPrefix(absDest, absRoot+string(os.PathSeparator)) {
		return "", errors.New("克隆目录越界")
	}
	return absDest, nil
}

func inferRepoDisplayName(remote string) string {
	s := strings.TrimSuffix(strings.TrimSpace(remote), "/")
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimPrefix(s, "https://github.com/")
	s = strings.TrimPrefix(s, "http://github.com/")
	s = strings.TrimPrefix(s, "git@github.com:")
	s = strings.TrimPrefix(s, "local://")
	return s
}

func gitHeadCommit(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--short", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitCurrentRef(dir string) string {
	out, err := exec.Command("git", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitOriginURL(dir string) string {
	out, err := exec.Command("git", "-C", dir, "remote", "get-url", "origin").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func formatAnalysisSummary(a *AnalysisResult) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("Module: %s (mode: %s, packages: %d, files: %d)\n", a.ModulePath, a.Mode, len(a.Packages), len(a.Files)))
	sb.WriteString("核心包：\n")
	for i, p := range a.Packages {
		if i >= 15 {
			break
		}
		sb.WriteString(fmt.Sprintf("- %s (files:%d, loc:%d, inbound:%d)\n", p.ImportPath, p.Files, p.LOC, p.InboundDeps))
	}
	sb.WriteString("\n关键类型：\n")
	for i, t := range a.Types {
		if i >= 20 {
			break
		}
		sb.WriteString(fmt.Sprintf("- %s (%s, %s:%d, refs:%d, methods:%s)\n", t.Name, t.Kind, t.File, t.Line, t.RefCount, strings.Join(t.Methods, ",")))
	}
	sb.WriteString("\n入口：\n")
	for i, ep := range a.Entrypoints {
		if i >= 15 {
			break
		}
		sb.WriteString(fmt.Sprintf("- [%s] %s (%s:%d)\n", ep.Kind, ep.Name, ep.File, ep.Line))
	}
	return sb.String()
}

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.Index(s, "{"); i >= 0 {
		if j := strings.LastIndex(s, "}"); j > i {
			return s[i : j+1]
		}
	}
	return s
}
