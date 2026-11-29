package deploy_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dashbord/internal/modules/deploy"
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
