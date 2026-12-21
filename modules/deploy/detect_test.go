package deploy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/deploy"
)

func TestDetectLocalProject(t *testing.T) {
	// 1. Go cmd/<name> layout (like coinoption)
	goDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module example.com/demo\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(goDir, "cmd", "myapi"), 0o755)
	_ = os.WriteFile(filepath.Join(goDir, "cmd", "myapi", "main.go"), []byte("package main\nfunc main(){}\n"), 0o644)

	gotGo := deploy.DetectLocalProject(goDir)
	if gotGo.ServiceType != "binary" || !strings.Contains(gotGo.BuildCommand, "./cmd/myapi") {
		t.Fatalf("expected Go cmd/myapi build command, got: %+v", gotGo)
	}
	if len(gotGo.ArtifactMappings) != 1 || gotGo.ArtifactMappings[0].Source != "bin/myapi" {
		t.Fatalf("unexpected Go mappings: %+v", gotGo.ArtifactMappings)
	}

	// 2. Frontend Vite + pnpm layout
	feDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(feDir, "package.json"), []byte(`{"name":"web","scripts":{"build":"vite build"},"devDependencies":{"vite":"^6.0.0"}}`), 0o644)
	_ = os.WriteFile(filepath.Join(feDir, "pnpm-lock.yaml"), []byte("lockfileVersion: 9\n"), 0o644)

	gotFe := deploy.DetectLocalProject(feDir)
	if gotFe.ServiceType != "frontend" || gotFe.BuildCommand != "pnpm build" || !gotFe.SuggestCaddy {
		t.Fatalf("unexpected frontend detection: %+v", gotFe)
	}

	// 3. Python uv layout
	pyDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pyDir, "pyproject.toml"), []byte("[project]\nname='svc'\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pyDir, "app.py"), []byte("print('hi')\n"), 0o644)

	gotPy := deploy.DetectLocalProject(pyDir)
	if gotPy.ServiceType != "script" || gotPy.DefaultExecStart != "uv run app.py" {
		t.Fatalf("unexpected python detection: %+v", gotPy)
	}

	// 4. Docker Compose layout
	dcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dcDir, "docker-compose.yml"), []byte("services:\n  app:\n    image: nginx:alpine\n"), 0o644)
	gotDC := deploy.DetectLocalProject(dcDir)
	if gotDC.ServiceType != "docker" || gotDC.DefaultDockerConfig.DeployMode != "compose" || gotDC.HasComposeFile != "docker-compose.yml" {
		t.Fatalf("unexpected docker-compose detection: %+v", gotDC)
	}

	// 5. Dockerfile-only layout
	dfDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dfDir, "Dockerfile"), []byte("FROM alpine:latest\n"), 0o644)
	gotDF := deploy.DetectLocalProject(dfDir)
	if gotDF.ServiceType != "docker" || gotDF.DefaultDockerConfig.DeployMode != "dockerfile" || !gotDF.HasDockerfile {
		t.Fatalf("unexpected dockerfile detection: %+v", gotDF)
	}
}

func TestDetectLocalPathAndPrebuiltDirs(t *testing.T) {
	// 1. Single pre-compiled binary file -> portable Source "." mapping, +x, no build
	binDir := t.TempDir()
	binFile := filepath.Join(binDir, "my-server")
	_ = os.WriteFile(binFile, []byte("\x7fELFbinary"), 0o755)
	gotBin, err := deploy.DetectLocalPath(binFile)
	if err != nil {
		t.Fatalf("DetectLocalPath binary: %v", err)
	}
	if !gotBin.IsFile || gotBin.ServiceType != "binary" || gotBin.BuildCommand != "" || gotBin.DefaultExecStart != "./my-server" {
		t.Fatalf("unexpected single binary detection: %+v", gotBin)
	}
	if len(gotBin.ArtifactMappings) != 1 || gotBin.ArtifactMappings[0].Source != "." || gotBin.ArtifactMappings[0].Target != "my-server" || !gotBin.ArtifactMappings[0].Executable {
		t.Fatalf("expected portable mapping for single binary, got: %+v", gotBin.ArtifactMappings)
	}

	// 2. Single Node.js file -> node <file>
	jsFile := filepath.Join(binDir, "worker.mjs")
	_ = os.WriteFile(jsFile, []byte("console.log('hi')"), 0o644)
	gotJS, err := deploy.DetectLocalPath(jsFile)
	if err != nil {
		t.Fatalf("DetectLocalPath js: %v", err)
	}
	if gotJS.ServiceType != "script" || gotJS.DefaultExecStart != "node worker.mjs" || gotJS.BuildCommand != "" {
		t.Fatalf("unexpected single js detection: %+v", gotJS)
	}

	// 3. Compiled Node.js dist/ directory (non-Git, no package.json) -> infers parent name + node main.js
	nodeDist := filepath.Join(t.TempDir(), "billing-api", "dist")
	_ = os.MkdirAll(nodeDist, 0o755)
	_ = os.WriteFile(filepath.Join(nodeDist, "main.js"), []byte("console.log('server')"), 0o644)
	gotDist, err := deploy.DetectLocalPath(nodeDist)
	if err != nil {
		t.Fatalf("DetectLocalPath node dist: %v", err)
	}
	if gotDist.Name != "billing-api" || gotDist.Slug != "billing-api" {
		t.Fatalf("expected parent folder name billing-api for dist/, got name=%q slug=%q", gotDist.Name, gotDist.Slug)
	}
	if gotDist.ServiceType != "script" || gotDist.BuildCommand != "" || gotDist.DefaultExecStart != "node main.js" || gotDist.PostExtractCmd != "" || gotDist.IsGitRepo {
		t.Fatalf("unexpected compiled node dist detection: %+v", gotDist)
	}

	// 4. Compiled static frontend dist/ directory (index.html) -> frontend + parent name
	webDist := filepath.Join(t.TempDir(), "admin-portal", "dist")
	_ = os.MkdirAll(webDist, 0o755)
	_ = os.WriteFile(filepath.Join(webDist, "index.html"), []byte("<!doctype html>"), 0o644)
	gotWeb, err := deploy.DetectLocalPath(webDist)
	if err != nil {
		t.Fatalf("DetectLocalPath web dist: %v", err)
	}
	if gotWeb.Name != "admin-portal" || gotWeb.ServiceType != "frontend" || gotWeb.BuildCommand != "" {
		t.Fatalf("unexpected static dist detection: %+v", gotWeb)
	}

	// 5. Folder containing a pre-compiled ELF binary + sibling config (no go.mod, no .git)
	relDir := filepath.Join(t.TempDir(), "edge-agent")
	_ = os.MkdirAll(relDir, 0o755)
	_ = os.WriteFile(filepath.Join(relDir, "edge-agent"), []byte("\x7fELFagent"), 0o644)
	_ = os.WriteFile(filepath.Join(relDir, "config.yaml"), []byte("port: 8080\n"), 0o644)
	gotRel, err := deploy.DetectLocalPath(relDir)
	if err != nil {
		t.Fatalf("DetectLocalPath prebuilt binary dir: %v", err)
	}
	if gotRel.ServiceType != "binary" || gotRel.BuildCommand != "" || gotRel.DefaultExecStart != "./edge-agent" {
		t.Fatalf("unexpected prebuilt binary dir detection: %+v", gotRel)
	}
	if len(gotRel.ArtifactMappings) != 2 || !gotRel.ArtifactMappings[1].Executable || gotRel.ArtifactMappings[1].Target != "edge-agent" {
		t.Fatalf("expected +x mapping for prebuilt binary in dir, got: %+v", gotRel.ArtifactMappings)
	}

	// 6. Node package.json with main and no dependencies -> skips remote npm ci
	pkgOnlyDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pkgOnlyDir, "package.json"), []byte(`{"name":"lite","type":"module","main":"dist/server.js"}`), 0o644)
	gotPkg := deploy.DetectLocalProject(pkgOnlyDir)
	if gotPkg.ServiceType != "script" || gotPkg.DefaultExecStart != "node dist/server.js" || gotPkg.PostExtractCmd != "" {
		t.Fatalf("unexpected zero-dep node package detection: %+v", gotPkg)
	}
}
