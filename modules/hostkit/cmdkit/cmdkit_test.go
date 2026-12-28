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
	name, args, stdin, pw := r.build(Cmd{Name: "cat", Sudo: true}, false)
	if name != "sudo" || stdin != "pw\n" || pw != "pw" {
		t.Fatalf("got %s %v stdin=%q pw=%q", name, args, stdin, pw)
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

	// Commands with their own input still receive it after the password line when sudo needs a password.
	_, args, stdin, _ = r.build(Cmd{Name: "tee", Args: []string{"/x"}, Stdin: "data", Sudo: true}, false)
	if stdin != "pw\ndata" || args[len(args)-2] != "tee" {
		t.Fatalf("got %v stdin=%q", args, stdin)
	}

	// When sudo is already passwordless (NOPASSWD / cached), never prepend the password to stdin.
	_, args, stdin, pw = r.build(Cmd{Name: "tee", Args: []string{"/x"}, Stdin: "data", Sudo: true}, true)
	if stdin != "data" || pw != "" || args[0] != "-n" {
		t.Fatalf("passwordless sudo should use -n without password on stdin: args=%v stdin=%q pw=%q", args, stdin, pw)
	}
}
