package codelab

import (
	"encoding/json"
	"fmt"
	"os"
	"path"
	"sort"
	"strings"
	"time"
)

// RepoProfile is a zero-token, language-agnostic structural snapshot of a repository (or its
// focused subdir). It is cached in cache.db (regenerable, never synced) and serves both the
// instant cold-start Overview UI and the AI explorer's initial orientation prompt.
type RepoProfile struct {
	Commit          string            `json:"commit"`
	Subdir          string            `json:"subdir"`
	TotalFiles      int               `json:"total_files"`
	Truncated       bool              `json:"truncated,omitempty"`
	PrimaryLanguage string            `json:"primary_language"`
	Languages       []LangStat        `json:"languages"`
	TechStack       []string          `json:"tech_stack"`
	TopDirs         []DirSummary      `json:"top_dirs"`
	Manifests       []ManifestSnippet `json:"manifests"`
	EntryCandidates []EntryCandidate  `json:"entry_candidates"`
	ReadmePath      string            `json:"readme_path,omitempty"`
	ReadmeExcerpt   string            `json:"readme_excerpt,omitempty"`
	PresetGoals     []PresetGoal      `json:"preset_goals"`
	HasGoAnalysis   bool              `json:"has_go_analysis"`
	AnalyzedAt      int64             `json:"analyzed_at"`
}

type LangStat struct {
	Name  string `json:"name"`
	Files int    `json:"files"`
	Bytes int64  `json:"bytes"`
}

type DirSummary struct {
	Path        string   `json:"path"`
	Files       int      `json:"files"`
	PrimaryLang string   `json:"primary_lang,omitempty"`
	SampleFiles []string `json:"sample_files,omitempty"`
}

type ManifestSnippet struct {
	Path    string `json:"path"`
	Snippet string `json:"snippet"`
}

type EntryCandidate struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
	Line   int    `json:"line,omitempty"`
}

type PresetGoal struct {
	Title       string `json:"title"`
	Goal        string `json:"goal"`
	Description string `json:"description,omitempty"`
}

var extToLanguage = map[string]string{
	".go":     "Go",
	".ts":     "TypeScript",
	".tsx":    "TypeScript",
	".mts":    "TypeScript",
	".cts":    "TypeScript",
	".js":     "JavaScript",
	".jsx":    "JavaScript",
	".mjs":    "JavaScript",
	".cjs":    "JavaScript",
	".py":     "Python",
	".rs":     "Rust",
	".java":   "Java",
	".kt":     "Kotlin",
	".c":      "C",
	".h":      "C/C++",
	".cc":     "C++",
	".cpp":    "C++",
	".hpp":    "C++",
	".cs":     "C#",
	".rb":     "Ruby",
	".php":    "PHP",
	".swift":  "Swift",
	".vue":    "Vue",
	".svelte": "Svelte",
	".lua":    "Lua",
	".sh":     "Shell",
	".sql":    "SQL",
	".proto":  "Protobuf",
	".css":    "CSS",
	".scss":   "SCSS",
	".html":   "HTML",
}

var manifestNames = map[string]string{
	"go.mod":           "Go Modules",
	"go.work":          "Go Workspace",
	"package.json":     "Node.js",
	"tsconfig.json":    "TypeScript",
	"cargo.toml":       "Rust / Cargo",
	"pyproject.toml":   "Python",
	"requirements.txt": "Python",
	"setup.py":         "Python",
	"pom.xml":          "Maven / Java",
	"build.gradle":     "Gradle",
	"build.gradle.kts": "Gradle Kotlin",
	"cmakelists.txt":   "CMake",
	"makefile":         "Make",
	"dockerfile":       "Docker",
	"composer.json":    "PHP / Composer",
	"gemfile":          "Ruby / Bundler",
}

func cleanSubdir(subdir string) string {
	s := strings.TrimSpace(strings.ReplaceAll(subdir, "\\", "/"))
	s = strings.Trim(path.Clean("/"+s), "/")
	if s == "." {
		return ""
	}
	return s
}

func inSubdir(relPath, subdir string) bool {
	if subdir == "" {
		return true
	}
	return relPath == subdir || strings.HasPrefix(relPath, subdir+"/")
}

func filterTreeBySubdir(files []treeFile, subdir string) []treeFile {
	sd := cleanSubdir(subdir)
	if sd == "" {
		return files
	}
	out := make([]treeFile, 0, len(files))
	for _, f := range files {
		if inSubdir(f.Path, sd) {
			out = append(out, f)
		}
	}
	return out
}

// BuildRepoProfile scans the repository on disk (within subdir if configured) without calling any
// LLM, returning a structured language-agnostic overview.
func BuildRepoProfile(repoDir, commit, subdir string, goRes *AnalysisResult) *RepoProfile {
	sd := cleanSubdir(subdir)
	allFiles, truncated := repoTree(repoDir)
	scoped := filterTreeBySubdir(allFiles, sd)
	if len(scoped) == 0 && sd != "" {
		scoped = allFiles
	}

	p := &RepoProfile{
		Commit:          commit,
		Subdir:          sd,
		TotalFiles:      len(scoped),
		Truncated:       truncated,
		Languages:       []LangStat{},
		TechStack:       []string{},
		TopDirs:         []DirSummary{},
		Manifests:       []ManifestSnippet{},
		EntryCandidates: []EntryCandidate{},
		PresetGoals:     []PresetGoal{},
		HasGoAnalysis:   goRes != nil && len(goRes.Packages) > 0,
		AnalyzedAt:      time.Now().UTC().Unix(),
	}

	langMap := map[string]*LangStat{}
	dirMap := map[string]*dirAccum{}
	stackSet := map[string]bool{}
	var manifestPaths []string

	for _, f := range scoped {
		relToScope := f.Path
		if sd != "" && strings.HasPrefix(f.Path, sd+"/") {
			relToScope = strings.TrimPrefix(f.Path, sd+"/")
		}
		ext := strings.ToLower(path.Ext(f.Path))
		base := strings.ToLower(path.Base(f.Path))

		lang := extToLanguage[ext]
		if lang != "" {
			st := langMap[lang]
			if st == nil {
				st = &LangStat{Name: lang}
				langMap[lang] = st
			}
			st.Files++
			st.Bytes += f.Size
		}

		// Top-level directory relative to scope
		topDir := "."
		if slash := strings.IndexByte(relToScope, '/'); slash > 0 {
			topDir = relToScope[:slash]
			if sd != "" {
				topDir = sd + "/" + topDir
			}
		} else if sd != "" {
			topDir = sd
		}
		da := dirMap[topDir]
		if da == nil {
			da = &dirAccum{path: topDir, langCounts: map[string]int{}}
			dirMap[topDir] = da
		}
		da.files++
		if lang != "" {
			da.langCounts[lang]++
		}
		if len(da.samples) < 4 && !strings.HasSuffix(base, "_test.go") && !strings.Contains(base, ".test.") && !strings.Contains(base, ".spec.") {
			da.samples = append(da.samples, f.Path)
		}

		// Manifests (at scope root or 1 level deep)
		depth := strings.Count(relToScope, "/")
		if depth <= 1 {
			if stack, ok := manifestNames[base]; ok {
				stackSet[stack] = true
				manifestPaths = append(manifestPaths, f.Path)
			} else if strings.HasPrefix(base, "vite.config.") {
				stackSet["Vite"] = true
			} else if strings.HasPrefix(base, "next.config.") {
				stackSet["Next.js"] = true
			}
		}
	}

	// Languages sorted by file count then bytes.
	for _, st := range langMap {
		p.Languages = append(p.Languages, *st)
	}
	sort.Slice(p.Languages, func(i, j int) bool {
		if p.Languages[i].Files != p.Languages[j].Files {
			return p.Languages[i].Files > p.Languages[j].Files
		}
		return p.Languages[i].Bytes > p.Languages[j].Bytes
	})
	if len(p.Languages) > 0 {
		p.PrimaryLanguage = p.Languages[0].Name
		stackSet[p.PrimaryLanguage] = true
	}

	// Read top manifest snippets (up to 4 manifests, 1200 runes each) and refine tech stack.
	sort.Slice(manifestPaths, func(i, j int) bool {
		di, dj := strings.Count(manifestPaths[i], "/"), strings.Count(manifestPaths[j], "/")
		if di != dj {
			return di < dj
		}
		return manifestPaths[i] < manifestPaths[j]
	})
	for _, mp := range manifestPaths {
		if len(p.Manifests) >= 4 {
			break
		}
		full, _, err := resolveSafeRepoPath(repoDir, mp)
		if err != nil {
			continue
		}
		raw, err := os.ReadFile(full)
		if err != nil {
			continue
		}
		txt := strings.TrimSpace(string(raw))
		if txt == "" {
			continue
		}
		detectStackFromManifest(strings.ToLower(path.Base(mp)), txt, stackSet)
		p.Manifests = append(p.Manifests, ManifestSnippet{
			Path:    mp,
			Snippet: truncateRunes(txt, 1200),
		})
	}

	for k := range stackSet {
		p.TechStack = append(p.TechStack, k)
	}
	sort.Strings(p.TechStack)

	// Top directories sorted by file count (limit 16).
	for _, da := range dirMap {
		bestLang, bestCnt := "", 0
		for l, c := range da.langCounts {
			if c > bestCnt {
				bestLang, bestCnt = l, c
			}
		}
		p.TopDirs = append(p.TopDirs, DirSummary{
			Path:        da.path,
			Files:       da.files,
			PrimaryLang: bestLang,
			SampleFiles: da.samples,
		})
	}
	sort.Slice(p.TopDirs, func(i, j int) bool {
		if p.TopDirs[i].Files != p.TopDirs[j].Files {
			return p.TopDirs[i].Files > p.TopDirs[j].Files
		}
		return p.TopDirs[i].Path < p.TopDirs[j].Path
	})
	if len(p.TopDirs) > 16 {
		p.TopDirs = p.TopDirs[:16]
	}

	// README excerpt (check subdir first, then repo root).
	readmeCandidates := []string{"README.md", "readme.md", "README.MD", "README.rst", "README.txt"}
	var checkReadmes []string
	if sd != "" {
		for _, r := range readmeCandidates {
			checkReadmes = append(checkReadmes, sd+"/"+r)
		}
	}
	checkReadmes = append(checkReadmes, readmeCandidates...)
	for _, rc := range checkReadmes {
		if full, _, err := resolveSafeRepoPath(repoDir, rc); err == nil {
			if raw, err := os.ReadFile(full); err == nil {
				p.ReadmePath = rc
				p.ReadmeExcerpt = truncateRunes(strings.TrimSpace(string(raw)), 3500)
				break
			}
		}
	}

	// Entry candidates: prefer Go static entrypoints if available, then universal heuristics.
	p.EntryCandidates = detectEntryCandidates(scoped, sd, goRes)

	// Zero-token preset reading goals.
	p.PresetGoals = buildPresetGoals(p)

	return p
}

type dirAccum struct {
	path       string
	files      int
	langCounts map[string]int
	samples    []string
}

func detectStackFromManifest(base, content string, stack map[string]bool) {
	if base == "package.json" {
		var pkg struct {
			Dependencies    map[string]string `json:"dependencies"`
			DevDependencies map[string]string `json:"devDependencies"`
		}
		if json.Unmarshal([]byte(content), &pkg) == nil {
			has := func(k string) bool {
				_, ok1 := pkg.Dependencies[k]
				_, ok2 := pkg.DevDependencies[k]
				return ok1 || ok2
			}
			for dep, label := range map[string]string{
				"react":       "React",
				"vue":         "Vue",
				"svelte":      "Svelte",
				"next":        "Next.js",
				"vite":        "Vite",
				"express":     "Express",
				"fastify":     "Fastify",
				"hono":        "Hono",
				"tailwindcss": "Tailwind CSS",
				"electron":    "Electron",
			} {
				if has(dep) {
					stack[label] = true
				}
			}
		}
	}
	if base == "pyproject.toml" || base == "requirements.txt" {
		low := strings.ToLower(content)
		for dep, label := range map[string]string{
			"fastapi": "FastAPI",
			"django":  "Django",
			"flask":   "Flask",
			"pytorch": "PyTorch",
			"torch":   "PyTorch",
			"pydantic": "Pydantic",
		} {
			if strings.Contains(low, dep) {
				stack[label] = true
			}
		}
	}
	if base == "cargo.toml" {
		low := strings.ToLower(content)
		for dep, label := range map[string]string{
			"tokio": "Tokio",
			"axum":  "Axum",
			"actix": "Actix",
			"serde": "Serde",
			"clap":  "Clap",
		} {
			if strings.Contains(low, dep) {
				stack[label] = true
			}
		}
	}
}

func detectEntryCandidates(files []treeFile, subdir string, goRes *AnalysisResult) []EntryCandidate {
	seen := map[string]bool{}
	var out []EntryCandidate
	add := func(filePath, reason string, line int) {
		if seen[filePath] || len(out) >= 10 {
			return
		}
		seen[filePath] = true
		out = append(out, EntryCandidate{Path: filePath, Reason: reason, Line: line})
	}

	// 1. Go static analysis entrypoints first.
	if goRes != nil {
		for _, ep := range goRes.Entrypoints {
			if inSubdir(ep.File, subdir) {
				label := firstNonEmpty(ep.Detail, ep.Name)
				add(ep.File, ep.Kind+": "+label, ep.Line)
			}
		}
	}

	// 2. Universal filename/path heuristics.
	type scored struct {
		path   string
		reason string
		score  int
	}
	var cands []scored
	for _, f := range files {
		rel := f.Path
		if subdir != "" && strings.HasPrefix(rel, subdir+"/") {
			rel = strings.TrimPrefix(rel, subdir+"/")
		}
		low := strings.ToLower(rel)
		base := path.Base(low)
		depth := strings.Count(rel, "/")
		if strings.Contains(low, "test") || strings.Contains(low, "spec") || strings.Contains(low, "example") {
			continue
		}
		switch {
		case base == "main.go" || base == "main.rs" || base == "main.py" || base == "main.ts" || base == "main.tsx" || base == "main.js" || base == "main.c" || base == "main.cpp":
			cands = append(cands, scored{f.Path, "程序主入口", 100 - depth*10})
		case base == "lib.rs" || base == "__init__.py" && depth <= 1:
			cands = append(cands, scored{f.Path, "核心库入口", 88 - depth*10})
		case (base == "index.ts" || base == "index.tsx" || base == "index.js" || base == "app.ts" || base == "app.tsx" || base == "app.py" || base == "server.ts" || base == "server.js" || base == "server.py") && depth <= 2:
			cands = append(cands, scored{f.Path, "应用/模块入口", 82 - depth*10})
		case base == "cli.py" || base == "cli.ts" || base == "cli.js" || base == "manage.py":
			cands = append(cands, scored{f.Path, "命令行入口", 80 - depth*10})
		case strings.HasPrefix(low, "cmd/") && strings.HasSuffix(low, ".go") && depth <= 2:
			cands = append(cands, scored{f.Path, "命令行入口", 78 - depth*5})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].path < cands[j].path
	})
	for _, c := range cands {
		add(c.path, c.reason, 1)
	}
	return out
}

func buildPresetGoals(p *RepoProfile) []PresetGoal {
	goals := []PresetGoal{
		{
			Title:       "核心主流程全景",
			Goal:        "从程序入口到核心业务逻辑的完整主流程与关键数据结构",
			Description: "适合第一次接触该项目，快速建立端到端心智模型",
		},
		{
			Title:       "架构分层与模块协作",
			Goal:        "梳理主要模块的职责边界、核心接口抽象以及模块间的数据流转",
			Description: "理解项目如何拆分关注点与解耦",
		},
	}
	if len(p.EntryCandidates) > 0 {
		goals = append(goals, PresetGoal{
			Title:       "启动初始化与配置加载",
			Goal:        fmt.Sprintf("从入口文件 %s 追踪初始化流程、依赖装配与核心生命周期", p.EntryCandidates[0].Path),
			Description: "搞清楚程序启动时做了哪些准备",
		})
	}
	if len(p.TopDirs) >= 2 {
		var names []string
		for _, d := range p.TopDirs {
			if d.Path != "." && d.Path != p.Subdir && len(names) < 3 {
				names = append(names, path.Base(d.Path))
			}
		}
		if len(names) > 0 {
			goals = append(goals, PresetGoal{
				Title:       "核心目录深入精读",
				Goal:        fmt.Sprintf("深入阅读关键目录（%s）中的核心实现与工程取舍", strings.Join(names, " / ")),
				Description: "聚焦实现密度最高的核心代码区",
			})
		}
	}
	return goals
}

// formatProfileSummary produces a compact, language-agnostic text summary for AI prompts,
// enriched with Go static analysis facts when available.
func formatProfileSummary(p *RepoProfile, goRes *AnalysisResult) string {
	var sb strings.Builder
	if p != nil {
		if p.Subdir != "" {
			fmt.Fprintf(&sb, "聚焦子目录：%s\n", p.Subdir)
		}
		fmt.Fprintf(&sb, "文件总数：%d | 主语言：%s", p.TotalFiles, p.PrimaryLanguage)
		if len(p.TechStack) > 0 {
			fmt.Fprintf(&sb, " | 技术栈：%s", strings.Join(p.TechStack, ", "))
		}
		sb.WriteString("\n")
		if len(p.Languages) > 0 {
			sb.WriteString("语言分布：")
			for i, l := range p.Languages {
				if i >= 6 {
					break
				}
				if i > 0 {
					sb.WriteString(", ")
				}
				fmt.Fprintf(&sb, "%s(%d)", l.Name, l.Files)
			}
			sb.WriteString("\n")
		}
		if len(p.TopDirs) > 0 {
			sb.WriteString("\n主要目录结构：\n")
			for _, d := range p.TopDirs {
				fmt.Fprintf(&sb, "- %s (%d files, %s) 示例：%s\n", d.Path, d.Files, d.PrimaryLang, strings.Join(d.SampleFiles, ", "))
			}
		}
		if len(p.EntryCandidates) > 0 {
			sb.WriteString("\n入口候选文件：\n")
			for _, e := range p.EntryCandidates {
				fmt.Fprintf(&sb, "- %s:%d (%s)\n", e.Path, max(e.Line, 1), e.Reason)
			}
		}
		if len(p.Manifests) > 0 {
			sb.WriteString("\n关键清单/配置文件节选：\n")
			for _, mf := range p.Manifests {
				fmt.Fprintf(&sb, "--- %s ---\n%s\n", mf.Path, truncateRunes(mf.Snippet, 600))
			}
		}
		if p.ReadmeExcerpt != "" {
			fmt.Fprintf(&sb, "\nREADME 节选（%s）：\n%s\n", p.ReadmePath, truncateRunes(p.ReadmeExcerpt, 2000))
		}
	}
	if goRes != nil && len(goRes.Packages) > 0 {
		sb.WriteString("\nGo 静态分析补充：\n")
		sb.WriteString(formatAnalysisSummary(goRes))
	}
	return sb.String()
}

// getOrBuildProfile returns the cached RepoProfile or builds and caches it in cache.db.
func (m *Module) getOrBuildProfile(rp *CodelabRepo, force bool) (*RepoProfile, error) {
	if rp.LocalDir == "" {
		return nil, fmt.Errorf("仓库尚未克隆到本机")
	}
	sd := cleanSubdir(rp.Subdir)
	fp := sourceFingerprint(rp.LocalDir, sd)
	key := fmt.Sprintf("%s|profile|v1|%s|%s|%s", rp.ID, rp.Commit, sd, fp)
	if !force {
		if gz, _, err := m.Store.GetCodelabAnalysisCache(key); err == nil {
			if raw, err := gzipDecompress(gz); err == nil {
				var prof RepoProfile
				if json.Unmarshal([]byte(raw), &prof) == nil && prof.TotalFiles >= 0 {
					return &prof, nil
				}
			}
		}
	}
	var goRes *AnalysisResult
	if res, err := m.getOrRunAnalysis(rp, false); err == nil && res != nil && len(res.Packages) > 0 {
		goRes = res
	}
	prof := BuildRepoProfile(rp.LocalDir, rp.Commit, sd, goRes)
	if raw, err := json.Marshal(prof); err == nil {
		if gz, err := gzipCompress(string(raw)); err == nil {
			_ = m.Store.SaveCodelabCacheEntry(rp.ID, "profile", key, gz)
		}
	}
	return prof, nil
}
