package projects

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"dashbord/internal/modules/deploy"
	"dashbord/internal/store"

	"github.com/go-chi/chi/v5"
)

func TestLocalNonGitImportStatusAndBindLocal(t *testing.T) {
	st := testStore(t)

	m := New(st)
	m.DetectPath = func(p string) (LocalDetectInfo, error) {
		d, err := deploy.DetectLocalPath(p)
		if err != nil {
			return LocalDetectInfo{}, err
		}
		return LocalDetectInfo{
			Name:                d.Name,
			Slug:                d.Slug,
			ServiceType:         d.ServiceType,
			Framework:           d.Framework,
			BuildCommand:        d.BuildCommand,
			ArtifactMappings:    d.ArtifactMappings,
			DefaultExecStart:    d.DefaultExecStart,
			PostExtractCmd:      d.PostExtractCmd,
			DefaultRemoteDir:    d.DefaultRemoteDir,
			DefaultDockerConfig: d.DefaultDockerConfig,
		}, nil
	}
	r := chi.NewRouter()
	m.Mount(r)

	// 1. Import single pre-compiled binary without .git
	binFile := filepath.Join(t.TempDir(), "my-daemon")
	if err := os.WriteFile(binFile, []byte("\x7fELFfake"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec := doJSONReq(t, r, http.MethodPost, "/projects-hub/import-local", map[string]any{
		"path": binFile,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("import-local binary failed: %d %s", rec.Code, rec.Body.String())
	}
	var binResp struct {
		Project store.Project `json:"project"`
		Existed bool          `json:"existed"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &binResp); err != nil {
		t.Fatal(err)
	}
	if binResp.Existed || binResp.Project.Kind != store.ProjectKindDeploy || binResp.Project.ServiceType != "binary" {
		t.Fatalf("unexpected imported binary project: %+v", binResp)
	}
	if binResp.Project.DefaultExecStart != "./my-daemon" || binResp.Project.BuildCommand != "" {
		t.Fatalf("unexpected binary exec/build defaults: %+v", binResp.Project)
	}
	if binResp.Project.Git == nil || binResp.Project.Git.IsRepo || binResp.Project.Git.Error != "" {
		t.Fatalf("non-git binary project should have clean non-repo status, got: %+v", binResp.Project.Git)
	}

	// Status endpoint on single binary returns 200 OK (not 400 "不是 git 仓库")
	stRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/"+binResp.Project.ID+"/git/status", nil)
	if stRec.Code != http.StatusOK {
		t.Fatalf("git/status on single binary failed: %d %s", stRec.Code, stRec.Body.String())
	}
	var stBody Status
	_ = json.Unmarshal(stRec.Body.Bytes(), &stBody)
	if stBody.IsRepo || stBody.Error != "" {
		t.Fatalf("expected clean non-repo status, got: %+v", stBody)
	}

	// Re-importing the exact same path returns existed=true
	dupRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/import-local", map[string]any{"path": binFile})
	if dupRec.Code != http.StatusOK {
		t.Fatalf("duplicate import-local expected 200, got %d %s", dupRec.Code, dupRec.Body.String())
	}

	// 2. Import compiled Node.js dist folder without .git
	distDir := filepath.Join(t.TempDir(), "shop-api", "dist")
	if err := os.MkdirAll(distDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(distDir, "index.js"), []byte("console.log('ready')"), 0o644)

	distRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/import-local", map[string]any{
		"path": distDir,
	})
	if distRec.Code != http.StatusCreated {
		t.Fatalf("import-local dist failed: %d %s", distRec.Code, distRec.Body.String())
	}
	var distResp struct {
		Project store.Project `json:"project"`
	}
	_ = json.Unmarshal(distRec.Body.Bytes(), &distResp)
	if distResp.Project.Name != "shop-api" || distResp.Project.ServiceType != "script" || distResp.Project.DefaultExecStart != "node index.js" {
		t.Fatalf("unexpected imported dist project: %+v", distResp.Project)
	}
	if distResp.Project.Git == nil || distResp.Project.Git.IsRepo || distResp.Project.Git.Error != "" {
		t.Fatalf("non-git dist project should have clean non-repo status, got: %+v", distResp.Project.Git)
	}

	// Status endpoint on non-git dist dir returns 200 OK with is_repo=false, error=""
	distStRec := doJSONReq(t, r, http.MethodGet, "/projects-hub/"+distResp.Project.ID+"/git/status", nil)
	if distStRec.Code != http.StatusOK {
		t.Fatalf("git/status on non-git dist failed: %d %s", distStRec.Code, distStRec.Body.String())
	}

	// 3. Deploy project without local_dir (e.g. synced from another device) can bind to a non-Git dir or single file
	syncedProj, err := st.CreateProject(store.Project{
		Name:        "Synced Local App",
		Slug:        "synced-local-app",
		ServiceType: "binary",
		Kind:        store.ProjectKindDeploy,
	})
	if err != nil {
		t.Fatal(err)
	}
	otherBin := filepath.Join(t.TempDir(), "synced-bin")
	_ = os.WriteFile(otherBin, []byte("\x7fELF"), 0o755)
	bindRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+syncedProj.ID+"/bind-local", map[string]any{
		"local_dir": otherBin,
	})
	if bindRec.Code != http.StatusOK {
		t.Fatalf("bind-local single file to local deploy project failed: %d %s", bindRec.Code, bindRec.Body.String())
	}
	var bound store.Project
	_ = json.Unmarshal(bindRec.Body.Bytes(), &bound)
	if bound.LocalDir != otherBin || bound.Git == nil || bound.Git.IsRepo || bound.Git.Error != "" {
		t.Fatalf("unexpected bound single-file project: %+v", bound)
	}

	// Remote Git project still rejects binding to a non-Git folder
	gitRef, _ := st.CreateProject(store.Project{Name: "Remote Git", Kind: store.ProjectKindCode})
	remoteURL := "https://github.com/acme/remote.git"
	_, _ = st.UpdateProjectMeta(gitRef.ID, store.ProjectMeta{RepoRemote: &remoteURL})
	nonGitDir := t.TempDir()
	badBind := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+gitRef.ID+"/bind-local", map[string]any{
		"local_dir": nonGitDir,
	})
	if badBind.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when binding non-git dir to remote git project, got %d: %s", badBind.Code, badBind.Body.String())
	}

	// 4. POST /projects-hub/scan discovers both Git repos and non-Git local projects (e.g. dist/, binary dir, plain folder)
	scanRoot := t.TempDir()
	gitProjDir := filepath.Join(scanRoot, "repo-a")
	nonGitNodeDist := filepath.Join(scanRoot, "web-srv", "dist")
	nonGitBinDir := filepath.Join(scanRoot, "bin-tool")
	plainCustomDir := filepath.Join(scanRoot, "plain-custom")
	_ = os.MkdirAll(filepath.Join(gitProjDir, ".git"), 0o755)
	_ = os.MkdirAll(nonGitNodeDist, 0o755)
	_ = os.WriteFile(filepath.Join(nonGitNodeDist, "index.js"), []byte("console.log('dist')"), 0o644)
	_ = os.MkdirAll(nonGitBinDir, 0o755)
	_ = os.WriteFile(filepath.Join(nonGitBinDir, "tool"), []byte("\x7fELFtool"), 0o755)
	_ = os.MkdirAll(plainCustomDir, 0o755)
	_ = os.WriteFile(filepath.Join(plainCustomDir, "readme.txt"), []byte("hello"), 0o644)

	scanRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/scan", map[string]any{
		"root":  scanRoot,
		"depth": 3,
	})
	if scanRec.Code != http.StatusOK {
		t.Fatalf("scan failed: %d %s", scanRec.Code, scanRec.Body.String())
	}
	var scanBody struct {
		Candidates []Candidate `json:"candidates"`
	}
	if err := json.Unmarshal(scanRec.Body.Bytes(), &scanBody); err != nil {
		t.Fatal(err)
	}
	byDir := map[string]Candidate{}
	for _, c := range scanBody.Candidates {
		byDir[c.Dir] = c
	}
	if !byDir[gitProjDir].IsGit {
		t.Fatalf("expected git repo in scan results: %+v", scanBody.Candidates)
	}
	if c, ok := byDir[nonGitNodeDist]; !ok || c.IsGit {
		t.Fatalf("expected non-git node dist in scan results: %+v", scanBody.Candidates)
	}
	if c, ok := byDir[nonGitBinDir]; !ok || c.IsGit {
		t.Fatalf("expected non-git binary dir in scan results: %+v", scanBody.Candidates)
	}

	// 5. POST /projects-hub/import accepts non-Git directories (both detected dist/ and plain arbitrary folder) without error!
	impRec := doJSONReq(t, r, http.MethodPost, "/projects-hub/import", map[string]any{
		"dirs": []string{nonGitNodeDist, nonGitBinDir, plainCustomDir},
	})
	if impRec.Code != http.StatusOK {
		t.Fatalf("batch import non-git dirs failed: %d %s", impRec.Code, impRec.Body.String())
	}
	var impRes []importResult
	if err := json.Unmarshal(impRec.Body.Bytes(), &impRes); err != nil {
		t.Fatal(err)
	}
	if len(impRes) != 3 {
		t.Fatalf("expected 3 import results, got %d", len(impRes))
	}
	for _, item := range impRes {
		if item.Error != "" || item.Project == nil {
			t.Fatalf("non-git import should succeed without error, got: %+v", item)
		}
		if item.Project.Kind != store.ProjectKindDeploy {
			t.Fatalf("expected non-git imported project to be deployable, got kind=%q", item.Project.Kind)
		}
		if item.Project.Git == nil || item.Project.Git.IsRepo || item.Project.Git.Error != "" {
			t.Fatalf("expected clean non-repo git snapshot, got %+v", item.Project.Git)
		}
	}
}

func TestBindLocalSameGitRepoDifferentSubdirs(t *testing.T) {
	bareURL, repoRoot := createBareGitRepo(t, "monorepo")
	subA := filepath.Join(repoRoot, "services", "api")
	subB := filepath.Join(repoRoot, "services", "web")
	if err := os.MkdirAll(subA, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(subB, 0o755); err != nil {
		t.Fatal(err)
	}

	m, r := newTestProjectsRouter(t, nil)

	// Simulate two deploy projects synced from another machine that share the same Git remote
	// and therefore have empty local_dir on this device.
	projA, err := m.st.CreateProject(store.Project{Name: "monorepo-api", Slug: "monorepo-api", Kind: store.ProjectKindDeploy})
	if err != nil {
		t.Fatal(err)
	}
	projB, err := m.st.CreateProject(store.Project{Name: "monorepo-web", Slug: "monorepo-web", Kind: store.ProjectKindDeploy})
	if err != nil {
		t.Fatal(err)
	}
	projC, err := m.st.CreateProject(store.Project{Name: "monorepo-dup", Slug: "monorepo-dup", Kind: store.ProjectKindDeploy})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{projA.ID, projB.ID, projC.ID} {
		if _, err := m.st.UpdateProjectMeta(id, store.ProjectMeta{RepoRemote: &bareURL}); err != nil {
			t.Fatal(err)
		}
	}

	// Bind first project to services/api -> must keep the exact subdirectory (not repoRoot).
	recA := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+projA.ID+"/bind-local", map[string]any{
		"local_dir": subA,
	})
	if recA.Code != http.StatusOK {
		t.Fatalf("bind subA failed: %d %s", recA.Code, recA.Body.String())
	}
	var boundA store.Project
	_ = json.Unmarshal(recA.Body.Bytes(), &boundA)
	if !sameDir(boundA.LocalDir, subA) {
		t.Fatalf("projA local_dir = %q, want %q", boundA.LocalDir, subA)
	}

	// Bind second project to services/web in the same git repo -> must succeed.
	recB := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+projB.ID+"/bind-local", map[string]any{
		"local_dir": subB,
	})
	if recB.Code != http.StatusOK {
		t.Fatalf("bind subB failed: %d %s", recB.Code, recB.Body.String())
	}
	var boundB store.Project
	_ = json.Unmarshal(recB.Body.Bytes(), &boundB)
	if !sameDir(boundB.LocalDir, subB) {
		t.Fatalf("projB local_dir = %q, want %q", boundB.LocalDir, subB)
	}

	// Binding another project to the exact same subdirectory subA must still return 409 Conflict.
	recDup := doJSONReq(t, r, http.MethodPost, "/projects-hub/"+projC.ID+"/bind-local", map[string]any{
		"local_dir": subA,
	})
	if recDup.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict for duplicate subdir, got %d: %s", recDup.Code, recDup.Body.String())
	}
}
