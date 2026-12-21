package sshkit

import (
	"os"
	"os/exec"
	"path/filepath"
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
	tmpHome := t.TempDir()
	cleanEnv := append(os.Environ(),
		"HOME="+tmpHome,
		"XDG_CONFIG_HOME="+filepath.Join(tmpHome, "config"),
		"XDG_DATA_HOME="+filepath.Join(tmpHome, "data"),
		"XDG_STATE_HOME="+filepath.Join(tmpHome, "state"),
	)
	for _, shell := range []string{"sh", "bash", "zsh", "fish", "dash"} {
		if _, err := exec.LookPath(shell); err != nil {
			continue
		}
		for _, c := range cmds {
			wcmd := exec.Command("sh", "-c", c)
			wcmd.Env = cleanEnv
			want, werr := wcmd.CombinedOutput()

			args := []string{"-c", POSIX(c)}
			if shell == "fish" {
				args = []string{"--no-config", "-c", POSIX(c)}
			}
			gcmd := exec.Command(shell, args...)
			gcmd.Env = cleanEnv
			got, gerr := gcmd.CombinedOutput()
			if string(got) != string(want) || (werr == nil) != (gerr == nil) {
				t.Errorf("%s: %q\n got %q (%v)\nwant %q (%v)", shell, c, got, gerr, want, werr)
			}
		}
	}
}
