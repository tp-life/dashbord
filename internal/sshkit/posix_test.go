package sshkit

import (
	"os/exec"
	"testing"
)

// The login shell parses the wrapped line; sh must then receive exactly the original command.
func TestPOSIXAcrossLoginShells(t *testing.T) {
	cmds := []string{
		`umask 077 && f=$(mktemp "${TMPDIR:-/tmp}/dashbord-XXXXXXXXXX") && rm -f "$f" && printf '%s' ok`,
		`true; rc=$?; exit $rc`,
		`printf '%s|%s|%s' 'it'"'"'s' "a\\b" '$HOME'`,
		"echo \"tab\there\" && echo 'x\\'y'",
	}
	for _, shell := range []string{"sh", "bash", "zsh", "fish", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		for _, c := range cmds {
			want, werr := exec.Command("sh", "-c", c).CombinedOutput()
			got, gerr := exec.Command(shell, "-c", POSIX(c)).CombinedOutput()
			if string(got) != string(want) || (werr == nil) != (gerr == nil) {
				t.Errorf("%s: %q\n got %q (%v)\nwant %q (%v)", shell, c, got, gerr, want, werr)
			}
		}
	}
}
