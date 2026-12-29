package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/workbench/crypto"
	"github.com/tp-life/workbench/module"

	"dashbord/internal/config"
	"dashbord/internal/store"
)

// TestModuleDeclarationGate verifies that EVERY registered business module declares its
// Manifest(), all provided capabilities, and all optional/privileged host service & capability
// dependencies used in Go code (locked at zero pending modules, Phase 4).
func TestModuleDeclarationGate(t *testing.T) {
	dir := t.TempDir()
	cfg := config.Config{
		DataDir:      dir,
		ArtifactsDir: filepath.Join(dir, "artifacts"),
		ListenAddr:   "127.0.0.1:0",
		Profile:      config.ProfileDesktop,
		AllowExec:    true,
	}
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatalf("create temp key: %v", err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cip)
	if err != nil {
		t.Fatalf("open temp store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	host, err := newHostServices(&cfg, st, "", "")
	if err != nil {
		t.Fatalf("init host services: %v", err)
	}
	mods, err := assembleModules(host)
	if err != nil {
		t.Fatalf("assemble modules: %v", err)
	}
	srv := host.buildServer(mods)
	t.Cleanup(srv.Close)
	app, err := srv.App()
	if err != nil {
		t.Fatalf("build workbench app: %v", err)
	}

	if probs := app.ValidateTopology(); len(probs) > 0 {
		t.Fatalf("ValidateTopology failed:\n  %s", strings.Join(probs, "\n  "))
	}

	repoRoot := filepath.Join("..", "..")
	for _, m := range mods.builtins {
		id := m.ID()
		dirName := id
		if id == "local" {
			dirName = "localsvc"
		} else if id == "remote_access" {
			dirName = "remoteaccess"
		}

		// 1. Every business module must implement module.Describer explicitly.
		desc, ok := m.(module.Describer)
		if !ok {
			t.Errorf("module %q does not implement module.Describer (Manifest())", id)
			continue
		}
		rawMan := desc.Manifest()
		enrichedMan, _ := app.Manifest(id)

		// 2. Every capability provided on Broker must be declared in Manifest().Capabilities.
		if len(enrichedMan.Capabilities) > 0 && len(rawMan.Capabilities) == 0 {
			t.Errorf("module %q provides %d capabilities on Broker but Manifest().Capabilities is empty", id, len(enrichedMan.Capabilities))
		}

		// 3. Static Go AST scan: host service calls must be declared in Manifest().RequiresHost.
		modDir := filepath.Join(repoRoot, "modules", dirName)
		usedHost := scanGoHostUsage(t, modDir)
		for key := range usedHost {
			kind, name, _ := strings.Cut(key, ":")
			if !rawMan.RequiresHostItem(kind, name) {
				t.Errorf("module %q uses host %s %q in Go code without declaring it in Manifest().RequiresHost", id, kind, name)
			}
		}
	}
}

func scanGoHostUsage(t *testing.T, modDir string) map[string]bool {
	t.Helper()
	used := map[string]bool{}
	entries, err := os.ReadDir(modDir)
	if err != nil {
		t.Fatalf("read dir %s: %v", modDir, err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") || strings.HasSuffix(ent.Name(), "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(modDir, ent.Name()), nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", ent.Name(), err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			switch x := n.(type) {
			case *ast.CallExpr:
				sel, ok := x.Fun.(*ast.SelectorExpr)
				if !ok {
					return true
				}
				switch sel.Sel.Name {
				case "AI":
					if isHostCtxIdent(sel.X) {
						used["service:ai"] = true
					}
				case "Tokens":
					if isHostCtxIdent(sel.X) {
						used["service:tokens"] = true
					}
				case "ProxyResolver":
					if isHostCtxIdent(sel.X) {
						used["service:proxy"] = true
					}
				case "ObjectStore":
					if isHostCtxIdent(sel.X) {
						used["service:objstore"] = true
					}
				case "BlobChannel":
					if isHostCtxIdent(sel.X) {
						used["service:blob_channel"] = true
					}
				case "ASRConfigured", "TranscribeFile":
					if isServiceIdent(sel.X) {
						used["service:ai.asr"] = true
					}
				}
			case *ast.BasicLit:
				if x.Kind == token.STRING && x.Value == `"net.private"` {
					used["capability:net.private"] = true
				}
			}
			return true
		})
	}
	return used
}

func isHostCtxIdent(expr ast.Expr) bool {
	id, ok := expr.(*ast.Ident)
	return ok && (id.Name == "h" || id.Name == "host" || id.Name == "hc" || id.Name == "hostCtx")
}

func isServiceIdent(expr ast.Expr) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	return ok && (sel.Sel.Name == "svc" || sel.Sel.Name == "AI")
}
