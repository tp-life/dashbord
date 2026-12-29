package deploy

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dashbord/modules/deploy/model"
)

type DetectedProject struct {
	Name                string                        `json:"name"`
	Slug                string                        `json:"slug"`
	ServiceType         string                        `json:"service_type"` // binary | frontend | script | docker
	Framework           string                        `json:"framework"`    // Human readable hint e.g. "Go (cmd/coinoption)"
	BuildCommand        string                        `json:"build_command"`
	ArtifactMappings    []deploymodel.ArtifactMapping `json:"artifact_mappings"`
	DefaultExecStart    string                        `json:"default_exec_start"`
	PostExtractCmd      string                        `json:"post_extract_cmd"`
	DefaultRemoteDir    string                        `json:"default_remote_dir"`
	DefaultDockerConfig deploymodel.DockerConfig      `json:"default_docker_config"`
	HasDockerfile       bool                          `json:"has_dockerfile"`
	HasComposeFile      string                        `json:"has_compose_file"`
	IsGitRepo           bool                          `json:"is_git_repo"`
	IsFile              bool                          `json:"is_file"`
	SuggestCaddy        bool                          `json:"suggest_caddy"`
	SuggestPort         string                        `json:"suggest_port"`
	Notes               string                        `json:"notes"`
}

func (s *Server) handleDetectProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	res, err := DetectLocalPath(body.Path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// DetectLocalPath inspects a local file or directory path and infers deployment configuration.
// Supports non-Git local deployments including single pre-compiled binaries, single scripts, and
// compiled output folders (e.g. Node.js dist/ or static frontend dist/).
func DetectLocalPath(rawPath string) (DetectedProject, error) {
	dir := strings.TrimSpace(rawPath)
	if dir == "" {
		return DetectedProject{}, errors.New("请提供项目目录或文件路径")
	}
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, strings.TrimPrefix(dir, "~"))
		}
	}
	dir = filepath.Clean(dir)
	st, err := os.Stat(dir)
	if err != nil {
		return DetectedProject{}, err
	}
	if !st.IsDir() {
		return detectSingleFile(dir), nil
	}
	return DetectLocalProject(dir), nil
}

func detectSingleFile(filePath string) DetectedProject {
	base := filepath.Base(filePath)
	ext := strings.ToLower(filepath.Ext(base))
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	name := stem
	if name == "" {
		name = base
	}
	slug := cleanSlug(name)
	if slug == "" {
		slug = cleanSlug(base)
	}
	if slug == "" {
		slug = "app"
	}

	res := DetectedProject{
		Name:             name,
		Slug:             slug,
		IsFile:           true,
		DefaultRemoteDir: "/opt/dashbord/apps/" + slug,
		DefaultDockerConfig: deploymodel.DockerConfig{
			DeployMode:    "dockerfile",
			Dockerfile:    "Dockerfile",
			ComposeFile:   "docker-compose.yml",
			RestartPolicy: "unless-stopped",
			Ports:         []string{},
			Volumes:       []string{},
			BuildArgs:     []deploymodel.EnvVar{},
		},
	}

	switch ext {
	case ".js", ".mjs", ".cjs":
		res.ServiceType = "script"
		res.Framework = "单文件 Node.js 脚本"
		// Portable relative mapping: Source "." resolves to project.LocalDir when LocalDir is a single file.
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: base, Executable: false}}
		res.DefaultExecStart = "node " + base
		res.SuggestCaddy = true
		res.SuggestPort = "3000"
		res.Notes = "检测到单个 Node.js 文件，无需 Git 与构建，直接上传到服务器并使用 node 运行"
	case ".py":
		res.ServiceType = "script"
		res.Framework = "单文件 Python 脚本"
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: base, Executable: false}}
		res.DefaultExecStart = "python3 " + base
		res.SuggestCaddy = true
		res.SuggestPort = "8000"
		res.Notes = "检测到单个 Python 脚本，无需 Git 与构建，直接上传运行"
	case ".sh":
		res.ServiceType = "script"
		res.Framework = "单文件 Shell 脚本"
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: base, Executable: true}}
		res.DefaultExecStart = "sh " + base
		res.Notes = "检测到单个 Shell 脚本，无需 Git 与构建，直接上传运行"
	default:
		res.ServiceType = "binary"
		res.Framework = "单文件 / 预编译二进制"
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: base, Executable: true}}
		res.DefaultExecStart = "./" + base
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到单个文件，无需 Git 与构建，将直接上传到服务器并赋予可执行权限运行"
	}
	return res
}

// inferLocalDirName returns a human-friendly project name for dir. When the user points directly at
// a generic build output folder (dist, build, out, release, bin, public), prefer its parent folder
// name so multiple deployed dist folders don't all default to "dist".
func inferLocalDirName(dir string) string {
	base := filepath.Base(dir)
	switch strings.ToLower(base) {
	case "dist", "build", "out", "output", "release", "bin", "public":
		parent := filepath.Base(filepath.Dir(dir))
		switch strings.ToLower(parent) {
		case "", ".", "/", "tmp", "var", "opt", "home", "users", "root", "desktop", "downloads", "documents":
			return base
		default:
			return parent
		}
	default:
		return base
	}
}

// DetectLocalProject inspects a local directory and infers optimal build command, mappings, and exec start.
func DetectLocalProject(dir string) DetectedProject {
	name := inferLocalDirName(dir)
	slug := cleanSlug(name)
	if slug == "" {
		slug = "app"
	}
	_, gitErr := os.Lstat(filepath.Join(dir, ".git"))
	res := DetectedProject{
		Name:             name,
		Slug:             slug,
		ServiceType:      "script",
		Framework:        "通用目录（免构建直接同步）",
		BuildCommand:     "",
		ArtifactMappings: []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}},
		DefaultRemoteDir: "/opt/dashbord/apps/" + slug,
		IsGitRepo:        gitErr == nil,
		DefaultDockerConfig: deploymodel.DockerConfig{
			DeployMode:    "dockerfile",
			Dockerfile:    "Dockerfile",
			ComposeFile:   "docker-compose.yml",
			RestartPolicy: "unless-stopped",
			Ports:         []string{},
			Volumes:       []string{},
			BuildArgs:     []deploymodel.EnvVar{},
		},
	}

	// Detect Docker files as metadata hints (available for any language project too)
	res.HasDockerfile = fileExists(filepath.Join(dir, "Dockerfile"))
	for _, cand := range []string{"docker-compose.yml", "docker-compose.yaml", "compose.yml", "compose.yaml"} {
		if fileExists(filepath.Join(dir, cand)) {
			res.HasComposeFile = cand
			res.DefaultDockerConfig.ComposeFile = cand
			break
		}
	}
	if res.HasComposeFile != "" {
		res.DefaultDockerConfig.DeployMode = "compose"
	} else if res.HasDockerfile {
		res.DefaultDockerConfig.DeployMode = "dockerfile"
	}

	// 1. Go project detection
	if fileExists(filepath.Join(dir, "go.mod")) {
		pkgTarget := "."
		binName := slug
		framework := "Go 项目 (根目录)"

		// Check cmd/<name>/main.go
		cmdDir := filepath.Join(dir, "cmd")
		if entries, err := os.ReadDir(cmdDir); err == nil {
			var candidates []string
			for _, e := range entries {
				if e.IsDir() && hasMainGo(filepath.Join(cmdDir, e.Name())) {
					candidates = append(candidates, e.Name())
				}
			}
			sort.Strings(candidates)
			if len(candidates) > 0 {
				chosen := candidates[0]
				for _, c := range candidates {
					if strings.EqualFold(c, slug) {
						chosen = c
						break
					}
				}
				pkgTarget = "./cmd/" + chosen
				binName = cleanSlug(chosen)
				framework = "Go 项目 (./cmd/" + chosen + ")"
			}
		} else if !hasMainGo(dir) {
			// Check ./server or ./backend
			for _, sub := range []string{"server", "backend", "api"} {
				if hasMainGo(filepath.Join(dir, sub)) {
					pkgTarget = "./" + sub
					framework = "Go 项目 (./" + sub + ")"
					break
				}
			}
		}

		execStart := "./" + binName
		// Helpful hint if main.go defines a --web flag
		if pkgTarget != "." {
			if mainBytes, err := os.ReadFile(filepath.Join(dir, strings.TrimPrefix(pkgTarget, "./"), "main.go")); err == nil {
				if strings.Contains(string(mainBytes), `flag.Bool("web"`) {
					execStart = "./" + binName + " --web --addr 127.0.0.1:8080"
				}
			}
		}

		res.ServiceType = "binary"
		res.Framework = framework
		res.BuildCommand = "CGO_ENABLED=0 GOOS=${TARGET_OS} GOARCH=${TARGET_ARCH} go build -trimpath -ldflags \"-s -w\" -o bin/" + binName + " " + pkgTarget
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: "bin/" + binName, Target: binName, Executable: true}}
		res.DefaultExecStart = execStart
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "已自动识别 Go 入口 " + pkgTarget + " 并开启 Linux 静态交叉编译"
		return res
	}

	// 2. Node / Frontend project detection
	if pkgRaw, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil {
		var pkg struct {
			Name         string            `json:"name"`
			Main         string            `json:"main"`
			Scripts      map[string]string `json:"scripts"`
			Dependencies map[string]string `json:"dependencies"`
			DevDeps      map[string]string `json:"devDependencies"`
		}
		_ = json.Unmarshal(pkgRaw, &pkg)

		pm := "npm"
		runBuild := "npm run build"
		if fileExists(filepath.Join(dir, "pnpm-lock.yaml")) {
			pm = "pnpm"
			runBuild = "pnpm build"
		} else if fileExists(filepath.Join(dir, "yarn.lock")) {
			pm = "yarn"
			runBuild = "yarn build"
		}

		isFrontend := hasAnyKey(pkg.Dependencies, "react", "vue", "svelte", "angular") ||
			hasAnyKey(pkg.DevDeps, "vite", "@vitejs/plugin-react", "@vitejs/plugin-vue", "webpack")

		if isFrontend && pkg.Scripts["build"] != "" {
			outDir := "dist"
			if fileExists(filepath.Join(dir, "build")) && !fileExists(filepath.Join(dir, "dist")) {
				outDir = "build"
			}
			res.ServiceType = "frontend"
			res.Framework = "前端静态站点 (" + pm + ")"
			res.BuildCommand = runBuild
			res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: outDir, Target: ".", Executable: false}}
			res.DefaultExecStart = ""
			res.SuggestCaddy = true
			res.SuggestPort = "8080"
			res.Notes = "已识别前端构建脚本（" + runBuild + " → " + outDir + "/），推荐配合 Caddy 托管"
			return res
		}

		// Backend Node.js service
		res.ServiceType = "script"
		res.Framework = "Node.js 后端服务 (" + pm + ")"
		if pkg.Scripts["build"] != "" {
			res.BuildCommand = runBuild
		}
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		if len(pkg.Dependencies) > 0 {
			if pm == "pnpm" {
				res.PostExtractCmd = "pnpm install --prod --frozen-lockfile || pnpm install --prod"
			} else {
				res.PostExtractCmd = "npm ci --omit=dev || npm install --omit=dev"
			}
		}
		if pkg.Scripts["start"] != "" {
			res.DefaultExecStart = pm + " start"
		} else if mainEntry := strings.TrimPrefix(strings.TrimSpace(pkg.Main), "./"); mainEntry != "" {
			res.DefaultExecStart = "node " + mainEntry
		} else if entry := detectNodeEntryFile(dir, true); entry != "" {
			res.DefaultExecStart = "node " + entry
		} else {
			res.DefaultExecStart = "node index.js"
		}
		res.SuggestCaddy = true
		res.SuggestPort = "3000"
		if res.PostExtractCmd != "" {
			res.Notes = "已识别 Node.js 服务，远端解压后自动安装生产依赖"
		} else {
			res.Notes = "已识别 Node.js 目录，无需安装依赖，可直接上传并运行 " + res.DefaultExecStart
		}
		return res
	}

	// 3. Python project detection
	if fileExists(filepath.Join(dir, "pyproject.toml")) || fileExists(filepath.Join(dir, "requirements.txt")) {
		entry := "main.py"
		for _, cand := range []string{"main.py", "app.py", "server.py", "run.py"} {
			if fileExists(filepath.Join(dir, cand)) {
				entry = cand
				break
			}
		}
		res.ServiceType = "script"
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		if fileExists(filepath.Join(dir, "uv.lock")) || fileExists(filepath.Join(dir, "pyproject.toml")) {
			res.Framework = "Python 项目 (uv / pyproject.toml)"
			res.PostExtractCmd = "uv sync --frozen || uv sync"
			res.DefaultExecStart = "uv run " + entry
		} else {
			res.Framework = "Python 项目 (requirements.txt)"
			res.PostExtractCmd = "python3 -m venv ../shared/venv && ../shared/venv/bin/pip install -r requirements.txt"
			res.DefaultExecStart = "../shared/venv/bin/python " + entry
		}
		res.SuggestCaddy = true
		res.SuggestPort = "8000"
		res.Notes = "已识别 Python 入口 " + entry + "，无需本地编译，直接增量同步代码并在远端安装依赖"
		return res
	}

	// 4. Already-built static HTML directory (has index.html at root)
	if fileExists(filepath.Join(dir, "index.html")) {
		res.ServiceType = "frontend"
		res.Framework = "已构建的静态站点目录 (index.html)"
		res.BuildCommand = ""
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到根目录已有 index.html，无需 Git 与构建，直接上传静态资源"
		return res
	}

	// 4.5 Already-compiled Node.js output directory (e.g. dist/ with index.js / main.js / server.js)
	if entry := detectNodeEntryFile(dir, false); entry != "" {
		res.ServiceType = "script"
		res.Framework = "已编译 Node.js 目录 (" + entry + ")"
		res.BuildCommand = ""
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		res.DefaultExecStart = "node " + entry
		res.PostExtractCmd = ""
		res.SuggestCaddy = true
		res.SuggestPort = "3000"
		res.Notes = "检测到已编译的 Node.js 入口 " + entry + "，无需 Git 与构建，直接上传到服务器运行"
		return res
	}

	// 5. Docker Compose / Dockerfile project (when no language-specific project matched first)
	if res.HasComposeFile != "" {
		res.ServiceType = "docker"
		res.Framework = "Docker Compose (" + res.HasComposeFile + ")"
		res.BuildCommand = ""
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		res.DefaultDockerConfig.DeployMode = "compose"
		res.DefaultDockerConfig.ComposeFile = res.HasComposeFile
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到 " + res.HasComposeFile + "，将同步目录到目标机并执行 docker compose up -d"
		return res
	}
	if res.HasDockerfile {
		res.ServiceType = "docker"
		res.Framework = "Docker 项目 (Dockerfile)"
		res.BuildCommand = ""
		res.ArtifactMappings = []deploymodel.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		res.DefaultDockerConfig.DeployMode = "dockerfile"
		res.DefaultDockerConfig.Dockerfile = "Dockerfile"
		res.DefaultDockerConfig.Ports = []string{"127.0.0.1:8080:8080"}
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到 Dockerfile，将增量同步源码到目标机并执行 docker build + docker run"
		return res
	}

	// 6. Pre-compiled binary directory (e.g. a release folder containing an ELF/Mach-O executable)
	if binName := detectPrebuiltBinary(dir, slug); binName != "" {
		res.ServiceType = "binary"
		res.Framework = "预编译二进制目录 (" + binName + ")"
		res.BuildCommand = ""
		res.ArtifactMappings = []deploymodel.ArtifactMapping{
			{Source: ".", Target: ".", Executable: false},
			{Source: binName, Target: binName, Executable: true},
		}
		res.DefaultExecStart = "./" + binName
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到预编译二进制 " + binName + "，无需 Git 与构建，直接上传并赋予可执行权限运行"
		return res
	}

	res.Notes = "未匹配特定构建框架，默认跳过构建直接上传目录内容"
	return res
}

func detectNodeEntryFile(dir string, includeDist bool) string {
	candidates := []string{
		"index.js", "main.js", "server.js", "app.js",
		"index.mjs", "main.mjs", "server.mjs", "app.mjs",
		"index.cjs", "main.cjs", "server.cjs", "app.cjs",
	}
	if includeDist {
		candidates = append(candidates,
			"dist/index.js", "dist/main.js", "dist/server.js", "dist/app.js",
			"dist/index.mjs", "dist/main.mjs", "dist/server.mjs",
		)
	}
	for _, c := range candidates {
		if fileExists(filepath.Join(dir, c)) {
			return c
		}
	}
	if !includeDist {
		// If there is a single JS entry file in the root of an output folder (e.g. dist/bundle.js), pick it.
		entries, err := os.ReadDir(dir)
		if err == nil {
			var jsFiles []string
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				name := e.Name()
				lower := strings.ToLower(name)
				if strings.HasSuffix(lower, ".js") || strings.HasSuffix(lower, ".mjs") || strings.HasSuffix(lower, ".cjs") {
					if strings.HasSuffix(lower, ".config.js") || strings.HasSuffix(lower, ".config.mjs") || strings.HasSuffix(lower, ".config.cjs") {
						continue
					}
					jsFiles = append(jsFiles, name)
				}
			}
			if len(jsFiles) == 1 {
				return jsFiles[0]
			}
		}
	}
	return ""
}

func detectPrebuiltBinary(dir, slug string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var bins []string
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		p := filepath.Join(dir, e.Name())
		if isCompiledBinaryFile(p) {
			bins = append(bins, e.Name())
		}
	}
	if len(bins) == 0 {
		return ""
	}
	sort.Strings(bins)
	for _, b := range bins {
		if strings.EqualFold(cleanSlug(b), slug) {
			return b
		}
	}
	return bins[0]
}

func isCompiledBinaryFile(p string) bool {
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
	// ELF (\x7fELF)
	if hdr[0] == 0x7f && hdr[1] == 'E' && hdr[2] == 'L' && hdr[3] == 'F' {
		return true
	}
	// Mach-O 32/64/Fat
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

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func hasMainGo(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".go") && !strings.HasSuffix(e.Name(), "_test.go") {
			data, err := os.ReadFile(filepath.Join(dir, e.Name()))
			if err == nil && strings.Contains(string(data), "package main") {
				return true
			}
		}
	}
	return false
}

func hasAnyKey(m map[string]string, keys ...string) bool {
	for _, k := range keys {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func cleanSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	lastDash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash && b.Len() > 0 {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "app"
	}
	return out
}
