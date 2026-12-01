package projects

import (
	"path/filepath"
	"testing"
)

func TestDetectRunTargets(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "go.mod"), "module example.com/tool\n\ngo 1.22\n")
	write(t, filepath.Join(dir, "cmd/server/main.go"), "package main\nfunc main() {}\n")
	write(t, filepath.Join(dir, "cmd/cli/main.go"), "package main\nfunc main() {}\n")
	write(t, filepath.Join(dir, "internal/x/x.go"), "package x\n")
	write(t, filepath.Join(dir, "Makefile"), "build:\n\tgo build -o bin/server ./cmd/server\nrun:\n\t./bin/server\n")
	write(t, filepath.Join(dir, "web/package.json"), `{"scripts":{"dev":"vite","build":"vite build","start":"node server.js"}}`)

	got := map[string]RunSuggestion{}
	for _, s := range detectRunTargets(dir) {
		got[s.Label] = s
	}
	if s := got["Go · server"]; s.Build != "make build" || s.Command != "./bin/server" {
		t.Errorf("server: %+v (want make build, ./bin/server)", s)
	}
	if s := got["Go · cli"]; s.Build != "go build -o bin/cli ./cmd/cli" || s.Command != "./bin/cli" {
		t.Errorf("cli: %+v", s)
	}
	if s := got["npm start · web/"]; s.Build != "npm run build" || s.Command != "npm run start" || s.Dir != "web" {
		t.Errorf("npm start: %+v", s)
	}
	if _, ok := got["make run"]; !ok {
		t.Errorf("make run missing: %v", got)
	}

	// A main package at the root is named after the module.
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module github.com/me/app\n")
	write(t, filepath.Join(root, "main.go"), "// x\npackage main\n")
	write(t, filepath.Join(root, "Cargo.toml"), "[package]\nname = \"rsapp\"\nversion = \"0.1.0\"\n")
	labels := map[string]RunSuggestion{}
	for _, s := range detectRunTargets(root) {
		labels[s.Label] = s
	}
	if s := labels["Go · app"]; s.Build != "go build -o bin/app ." || s.Command != "./bin/app" {
		t.Errorf("root main: %+v", s)
	}
	if s := labels["Rust · rsapp"]; s.Command != "./target/release/rsapp" {
		t.Errorf("cargo: %+v", s)
	}
}
