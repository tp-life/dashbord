package cmdkit

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestBuildSudoKeepsPasswordOffCommandStdin(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("running as root: sudo is not used")
	}
	r := newExecRunner(func() string { return "pw" })
	name, args, stdin := r.build(Cmd{Name: "cat", Sudo: true})
	if name != "sudo" || stdin != "pw\n" {
		t.Fatalf("got %s %v stdin=%q", name, args, stdin)
	}
	// Emulate sudo skipping the prompt (NOPASSWD / cached credentials): run what follows "--"
	// with the password still on stdin. The command must not see it.
	i := 0
	for i < len(args) && args[i] != "--" {
		i++
	}
	cmd := exec.Command(args[i+1], args[i+2:]...)
	cmd.Stdin = strings.NewReader(stdin)
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 0 {
		t.Fatalf("password leaked into the command's stdin: %q", out)
	}

	// Commands with their own input still receive it after the password line.
	_, args, stdin = r.build(Cmd{Name: "tee", Args: []string{"/x"}, Stdin: "data", Sudo: true})
	if stdin != "pw\ndata" || args[len(args)-2] != "tee" {
		t.Fatalf("got %v stdin=%q", args, stdin)
	}
}
