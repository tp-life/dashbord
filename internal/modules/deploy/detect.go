package deploy

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dashbord/internal/store"
)

type DetectedProject struct {
	Name                string                  `json:"name"`
	Slug                string                  `json:"slug"`
	ServiceType         string                  `json:"service_type"` // binary | frontend | script | docker
	Framework           string                  `json:"framework"`    // Human readable hint e.g. "Go (cmd/coinoption)"
	BuildCommand        string                  `json:"build_command"`
	ArtifactMappings    []store.ArtifactMapping `json:"artifact_mappings"`
	DefaultExecStart    string                  `json:"default_exec_start"`
	PostExtractCmd      string                  `json:"post_extract_cmd"`
	DefaultRemoteDir    string                  `json:"default_remote_dir"`
	DefaultDockerConfig store.DockerConfig      `json:"default_docker_config"`
	HasDockerfile       bool                    `json:"has_dockerfile"`
	HasComposeFile      string                  `json:"has_compose_file"`
	SuggestCaddy        bool                    `json:"suggest_caddy"`
	SuggestPort         string                  `json:"suggest_port"`
	Notes               string                  `json:"notes"`
}

func (s *Server) handleDetectProject(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	dir := strings.TrimSpace(body.Path)
	if dir == "" {
		writeErr(w, http.StatusBadRequest, errors.New("请提供项目目录路径"))
		return
	}
	if strings.HasPrefix(dir, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			dir = filepath.Join(home, dir[2:])
		}
	}
	dir = filepath.Clean(dir)
	st, err := os.Stat(dir)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if !st.IsDir() {
		// Single file selected
		base := filepath.Base(dir)
		slug := cleanSlug(strings.TrimSuffix(base, filepath.Ext(base)))
		writeJSON(w, http.StatusOK, DetectedProject{
			Name:             slug,
			Slug:             slug,
			ServiceType:      "binary",
			Framework:        "单文件 / 预编译二进制",
			BuildCommand:     "",
			ArtifactMappings: []store.ArtifactMapping{{Source: dir, Target: base, Executable: true}},
			DefaultExecStart: "./" + base,
			DefaultRemoteDir: "/opt/dashbord/apps/" + slug,
			Notes:            "检测到单个文件，将跳过本地构建直接上传部署",
		})
		return
	}

	res := DetectLocalProject(dir)
	writeJSON(w, http.StatusOK, res)
}

// DetectLocalProject inspects a local directory and infers optimal build command, mappings, and exec start.
func DetectLocalProject(dir string) DetectedProject {
	base := filepath.Base(dir)
	slug := cleanSlug(base)
	res := DetectedProject{
		Name:             base,
		Slug:             slug,
		ServiceType:      "script",
		Framework:        "通用目录（免构建直接同步）",
		BuildCommand:     "",
		ArtifactMappings: []store.ArtifactMapping{{Source: ".", Target: ".", Executable: false}},
		DefaultRemoteDir: "/opt/dashbord/apps/" + slug,
		DefaultDockerConfig: store.DockerConfig{
			DeployMode:    "dockerfile",
			Dockerfile:    "Dockerfile",
			ComposeFile:   "docker-compose.yml",
			RestartPolicy: "unless-stopped",
			Ports:         []string{},
			Volumes:       []string{},
			BuildArgs:     []store.EnvVar{},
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
		res.ArtifactMappings = []store.ArtifactMapping{{Source: "bin/" + binName, Target: binName, Executable: true}}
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
			res.ArtifactMappings = []store.ArtifactMapping{{Source: outDir, Target: ".", Executable: false}}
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
		res.ArtifactMappings = []store.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		if pm == "pnpm" {
			res.PostExtractCmd = "pnpm install --prod --frozen-lockfile || pnpm install --prod"
		} else {
			res.PostExtractCmd = "npm ci --omit=dev || npm install --omit=dev"
		}
		if pkg.Scripts["start"] != "" {
			res.DefaultExecStart = pm + " start"
		} else {
			res.DefaultExecStart = "node index.js"
		}
		res.SuggestCaddy = true
		res.SuggestPort = "3000"
		res.Notes = "已识别 Node.js 服务，远端解压后自动安装生产依赖"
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
		res.ArtifactMappings = []store.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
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
		res.ArtifactMappings = []store.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到根目录已有 index.html，将跳过构建直接同步静态资源"
		return res
	}

	// 5. Docker Compose / Dockerfile project (when no language-specific project matched first)
	if res.HasComposeFile != "" {
		res.ServiceType = "docker"
		res.Framework = "Docker Compose (" + res.HasComposeFile + ")"
		res.BuildCommand = ""
		res.ArtifactMappings = []store.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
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
		res.ArtifactMappings = []store.ArtifactMapping{{Source: ".", Target: ".", Executable: false}}
		res.DefaultDockerConfig.DeployMode = "dockerfile"
		res.DefaultDockerConfig.Dockerfile = "Dockerfile"
		res.DefaultDockerConfig.Ports = []string{"127.0.0.1:8080:8080"}
		res.SuggestCaddy = true
		res.SuggestPort = "8080"
		res.Notes = "检测到 Dockerfile，将增量同步源码到目标机并执行 docker build + docker run"
		return res
	}

	res.Notes = "未匹配特定构建框架，默认跳过构建直接同步目录内容"
	return res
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
