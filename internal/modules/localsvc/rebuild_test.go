package localsvc

import (
	"context"
	"os"
	"strings"
	"testing"

	"dashbord/internal/store"
)

func TestSupervisorBuild(t *testing.T) {
	data := t.TempDir()
	sup, err := newSupervisor(data, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cwd := t.TempDir()
	svc := &store.LocalService{ID: "svc1", Name: "app", Kind: store.LocalKindProcess,
		Spec:    store.LocalServiceSpec{Cwd: cwd, Command: "./app", Build: "echo compiling $APP_MODE && touch built"},
		EnvVars: []store.EnvVar{{Key: "APP_MODE", Value: "release"}}}

	if _, err := sup.Build(context.Background(), svc); err != nil {
		t.Fatalf("build: %v", err)
	}
	if _, err := os.Stat(cwd + "/built"); err != nil {
		t.Fatalf("build did not run in cwd: %v", err)
	}
	log, _ := os.ReadFile(sup.logPath("svc1"))
	if !strings.Contains(string(log), "compiling release") || !strings.Contains(string(log), "构建完成") {
		t.Fatalf("log missing build output:\n%s", log)
	}

	svc.Spec.Build = "echo 'main.go:3: undefined: foo' >&2; exit 2"
	tail, err := sup.Build(context.Background(), svc)
	if err == nil || !strings.Contains(tail, "undefined: foo") {
		t.Fatalf("failed build: err=%v tail=%q", err, tail)
	}

	// No build command: nothing to do.
	svc.Spec.Build = ""
	if _, err := sup.Build(context.Background(), svc); err != nil {
		t.Fatal(err)
	}
}
