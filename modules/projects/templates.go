// 项目工作流模板仅生成候选正文。已存在的文件须在受限工作流目录内读取，不能展示链接目标。
package projects

import (
	"os"
	"path/filepath"
	"strings"
)

// WorkflowTemplate is a GitHub Actions workflow the panel can write into a repository.
type WorkflowTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	File        string `json:"file"` // repository-relative path
	Content     string `json:"content"`
	Exists      bool   `json:"exists"`
	Existing    string `json:"existing,omitempty"`
}

const workflowsDir = ".github/workflows"

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// nodeDir finds the directory holding package.json (root or a common frontend subdirectory).
func nodeDir(dir string) (string, bool) {
	for _, sub := range []string{".", "web", "frontend", "ui", "client", "app"} {
		if exists(filepath.Join(dir, sub, "package.json")) {
			return sub, true
		}
	}
	return "", false
}

// goMainPackage returns the package to build for releases: the first ./cmd/<name>, else the root.
func goMainPackage(dir, fallback string) (pkg, bin string) {
	entries, err := os.ReadDir(filepath.Join(dir, "cmd"))
	if err == nil {
		for _, e := range entries {
			if e.IsDir() {
				return "./cmd/" + e.Name(), e.Name()
			}
		}
	}
	return ".", fallback
}

// workflowTemplates 接收 dir、name（string，本机工作树与项目名称），返回匹配的模板与可读原文。
// 目录缺失时仍可新建，现有文件不可读时不提供覆盖依据，保存前独立核对。
func workflowTemplates(dir, name string) []WorkflowTemplate {
	var out []WorkflowTemplate
	if exists(filepath.Join(dir, "go.mod")) {
		pkg, bin := goMainPackage(dir, slugify(name))
		out = append(out, WorkflowTemplate{
			ID: "go", Name: "Go：测试与多架构发布",
			Description: "推送和 PR 时运行 go vet / go test；推送 v* 标签时为 linux / darwin × amd64 / arm64 构建 " + bin + " 并创建 GitHub Release",
			File:        workflowsDir + "/go.yml",
			Content:     goTemplate(pkg, bin),
		})
	}
	if sub, ok := nodeDir(dir); ok {
		out = append(out, WorkflowTemplate{
			ID: "node", Name: "前端：安装依赖并构建",
			Description: "推送和 PR 时安装依赖、构建，并把 dist 作为构建产物上传（保留 7 天）",
			File:        workflowsDir + "/frontend.yml",
			Content:     nodeTemplate(sub, packageManager(filepath.Join(dir, sub), dir), hasPackageManagerField(filepath.Join(dir, sub, "package.json"))),
		})
	}
	if exists(filepath.Join(dir, "Dockerfile")) {
		out = append(out, WorkflowTemplate{
			ID: "docker", Name: "Docker：构建并推送到 GHCR",
			Description: "推送到默认分支或 v* 标签时用 buildx 构建 linux/amd64 + arm64 镜像，推送到 ghcr.io/<owner>/<repo>",
			File:        workflowsDir + "/docker.yml",
			Content:     dockerTemplate,
		})
	}
	out = append(out, WorkflowTemplate{
		ID: "basic", Name: "通用：自定义脚本",
		Description: "推送、PR 和手动运行时执行一组命令，按项目实际情况修改 run 步骤",
		File:        workflowsDir + "/ci.yml",
		Content:     basicTemplate,
	})
	root, err := openCIDirectory(dir, nil)
	if err != nil {
		return out
	}
	defer root.Close()
	for i := range out {
		if raw, err := readCIFile(root, filepath.Base(out[i].File)); err == nil {
			out[i].Exists, out[i].Existing = true, string(raw)
		}
	}
	return out
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('-')
		}
	}
	if b.Len() == 0 {
		return "app"
	}
	return strings.Trim(b.String(), "-")
}

func packageManager(dirs ...string) string {
	for _, d := range dirs {
		switch {
		case exists(filepath.Join(d, "pnpm-lock.yaml")):
			return "pnpm"
		case exists(filepath.Join(d, "yarn.lock")):
			return "yarn"
		case exists(filepath.Join(d, "bun.lockb")), exists(filepath.Join(d, "bun.lock")):
			return "bun"
		case exists(filepath.Join(d, "package-lock.json")):
			return "npm"
		}
	}
	return "npm"
}

func goTemplate(pkg, bin string) string {
	return `name: Go

on:
  push:
    branches: ["**"]
    tags: ["v*"]
  pull_request:
  workflow_dispatch:

permissions:
  contents: write

jobs:
  test:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - run: go vet ./...
      - run: go test ./...

  release:
    if: startsWith(github.ref, 'refs/tags/v')
    needs: test
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: actions/setup-go@v5
        with:
          go-version-file: go.mod
      - name: Build
        run: |
          mkdir -p dist
          for os in linux darwin; do
            for arch in amd64 arm64; do
              CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "-s -w" -o "dist/` + bin + `-$os-$arch" ` + pkg + `
            done
          done
      - name: Release
        env:
          GH_TOKEN: ${{ github.token }}
        run: gh release create "$GITHUB_REF_NAME" dist/* --generate-notes --verify-tag
`
}

// hasPackageManagerField reports whether package.json pins its package manager ("packageManager").
func hasPackageManagerField(path string) bool {
	raw, err := readHead(path, 256<<10)
	return err == nil && strings.Contains(string(raw), `"packageManager"`)
}

func nodeTemplate(sub, pm string, pinned bool) string {
	wd := ""
	cachePath := "package-lock.json"
	if sub != "." {
		wd = "\n    defaults:\n      run:\n        working-directory: " + sub
	}
	install, build := "npm ci", "npm run build"
	setup := ""
	switch pm {
	case "pnpm":
		install, build, cachePath = "pnpm install --frozen-lockfile", "pnpm build", "pnpm-lock.yaml"
		// pnpm/action-setup needs a version: from package.json "packageManager", or given here.
		setup = "      - uses: pnpm/action-setup@v4\n        with:\n"
		if pinned {
			setup += "          package_json_file: " + strings.TrimPrefix(sub+"/package.json", "./") + "\n"
		} else {
			setup += "          version: 10\n"
		}
	case "yarn":
		install, build, cachePath = "yarn install --frozen-lockfile", "yarn build", "yarn.lock"
	case "bun":
		install, build, cachePath = "bun install --frozen-lockfile", "bun run build", ""
		setup = "      - uses: oven-sh/setup-bun@v2\n"
	}
	dist := "dist"
	if sub != "." {
		dist = sub + "/dist"
		if cachePath != "" {
			cachePath = sub + "/" + cachePath
		}
	}
	node := "      - uses: actions/setup-node@v4\n        with:\n          node-version: lts/*\n"
	if cachePath != "" && pm != "bun" {
		node += "          cache: " + pm + "\n          cache-dependency-path: " + cachePath + "\n"
	}
	return `name: Frontend

on:
  push:
    branches: ["**"]
  pull_request:
  workflow_dispatch:

jobs:
  build:
    runs-on: ubuntu-latest` + wd + `
    steps:
      - uses: actions/checkout@v4
` + setup + node + `      - run: ` + install + `
      - run: ` + build + `
      - uses: actions/upload-artifact@v4
        with:
          name: dist
          path: ` + dist + `
          retention-days: 7
`
}

const dockerTemplate = `name: Docker

on:
  push:
    branches: [main, master]
    tags: ["v*"]
  workflow_dispatch:

permissions:
  contents: read
  packages: write

jobs:
  image:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - uses: docker/setup-qemu-action@v3
      - uses: docker/setup-buildx-action@v3
      - uses: docker/login-action@v3
        with:
          registry: ghcr.io
          username: ${{ github.actor }}
          password: ${{ secrets.GITHUB_TOKEN }}
      - id: meta
        uses: docker/metadata-action@v5
        with:
          images: ghcr.io/${{ github.repository }}
          tags: |
            type=ref,event=branch
            type=semver,pattern={{version}}
            type=sha
      - uses: docker/build-push-action@v6
        with:
          context: .
          platforms: linux/amd64,linux/arm64
          push: true
          tags: ${{ steps.meta.outputs.tags }}
          labels: ${{ steps.meta.outputs.labels }}
          cache-from: type=gha
          cache-to: type=gha,mode=max
`

const basicTemplate = `name: CI

on:
  push:
    branches: ["**"]
  pull_request:
  workflow_dispatch:

jobs:
  build:
    runs-on: ubuntu-latest
    steps:
      - uses: actions/checkout@v4
      - name: Build
        run: |
          echo "在这里写构建命令，例如 make build"
      - name: Test
        run: |
          echo "在这里写测试命令，例如 make test"
`
