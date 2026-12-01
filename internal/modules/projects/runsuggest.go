package projects

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// RunSuggestion is a way to run the project as a long-lived local service (项目 › 本机运行):
// Build produces the program (empty: nothing to build), Command starts it.
type RunSuggestion struct {
	Label   string `json:"label"`
	Build   string `json:"build"`
	Command string `json:"command"`
	Dir     string `json:"dir"` // repository-relative working directory
	Note    string `json:"note,omitempty"`
}

var (
	goPackageMain = regexp.MustCompile(`(?m)^package\s+main\b`)
	goModule      = regexp.MustCompile(`(?m)^module\s+(\S+)`)
	cargoName     = regexp.MustCompile(`(?ms)^\[package\][^\[]*?^name\s*=\s*"([^"]+)"`)
)

// detectRunTargets proposes build + start commands: Go main packages (bin/<name>), Cargo binaries,
// package.json start / dev and Makefile / justfile run targets.
func detectRunTargets(dir string) []RunSuggestion {
	var out []RunSuggestion
	makeT := map[string]bool{}
	for _, mk := range []string{"GNUmakefile", "Makefile", "makefile"} {
		if names := makeTargets(filepath.Join(dir, mk)); len(names) > 0 {
			for _, n := range names {
				makeT[n] = true
			}
			break
		}
	}
	makeText := ""
	for _, mk := range []string{"GNUmakefile", "Makefile", "makefile"} {
		if raw, err := readHead(filepath.Join(dir, mk), 256<<10); err == nil {
			makeText = string(raw)
			break
		}
	}

	if raw, err := readHead(filepath.Join(dir, "go.mod"), 64<<10); err == nil {
		mod := ""
		if m := goModule.FindSubmatch(raw); m != nil {
			mod = string(m[1])
		}
		type mainPkg struct{ name, pkg string }
		var mains []mainPkg
		if hasMainPackage(dir) && mod != "" {
			mains = append(mains, mainPkg{name: filepath.Base(mod), pkg: "."})
		}
		if ents, err := os.ReadDir(filepath.Join(dir, "cmd")); err == nil {
			for _, e := range ents {
				if e.IsDir() && hasMainPackage(filepath.Join(dir, "cmd", e.Name())) {
					mains = append(mains, mainPkg{name: e.Name(), pkg: "./cmd/" + e.Name()})
				}
			}
		}
		for _, m := range mains {
			bin := "bin/" + m.name
			build := "go build -o " + bin + " " + m.pkg
			// The project's own build target, when it produces this binary.
			if makeT["build"] && (exists(filepath.Join(dir, bin)) || strings.Contains(makeText, m.name)) {
				build = "make build"
			}
			out = append(out, RunSuggestion{
				Label: "Go · " + m.name, Build: build, Command: "./" + bin, Dir: ".",
				Note: "按需在启动命令后追加参数（例如以服务方式运行的开关、监听地址）",
			})
		}
	}

	if raw, err := readHead(filepath.Join(dir, "Cargo.toml"), 64<<10); err == nil {
		if m := cargoName.FindSubmatch(raw); m != nil {
			name := string(m[1])
			out = append(out, RunSuggestion{Label: "Rust · " + name, Build: "cargo build --release", Command: "./target/release/" + name, Dir: "."})
		}
	}

	for _, sub := range []string{".", "web", "frontend", "ui", "client", "app", "server", "backend"} {
		names := packageScripts(filepath.Join(dir, sub, "package.json"))
		if len(names) == 0 {
			continue
		}
		has := map[string]bool{}
		for _, n := range names {
			has[n] = true
		}
		pm := packageManager(filepath.Join(dir, sub), dir)
		where := ""
		if sub != "." {
			where = " · " + sub + "/"
		}
		if has["start"] {
			build := ""
			if has["build"] {
				build = pm + " run build"
			}
			out = append(out, RunSuggestion{Label: pm + " start" + where, Build: build, Command: pm + " run start", Dir: sub})
		}
		for _, n := range []string{"serve", "preview", "dev"} {
			if has[n] {
				label := pm + " " + n + where
				if n == "dev" {
					label += "（开发模式）"
				}
				out = append(out, RunSuggestion{Label: label, Command: pm + " run " + n, Dir: sub})
			}
		}
	}

	for _, t := range []string{"run", "serve", "start"} {
		if makeT[t] {
			out = append(out, RunSuggestion{Label: "make " + t, Command: "make " + t, Dir: "."})
		}
	}
	return out
}

// hasMainPackage reports whether dir holds a non-test Go file of package main.
func hasMainPackage(dir string) bool {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range ents {
		n := e.Name()
		if e.IsDir() || !strings.HasSuffix(n, ".go") || strings.HasSuffix(n, "_test.go") {
			continue
		}
		if raw, err := readHead(filepath.Join(dir, n), 32<<10); err == nil && goPackageMain.Match(raw) {
			return true
		}
	}
	return false
}
