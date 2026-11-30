package svcmgr

import "testing"

func TestParseLaunchdStatus(t *testing.T) {
	cases := []struct {
		name, out, want string
	}{
		{"missing", "__MISSING__\n", "stopped"},
		{"unloaded", "__UNLOADED__\n__RUNATLOAD__=true\n", "stopped"},
		{"running", "system/com.dashbord.api = {\n\tstate = running\n\tpid = 4242\n}\n__RUNATLOAD__=true\n", "running"},
		{"crashed", "system/com.dashbord.api = {\n\tstate = not running\n\tlast exit code = 1\n}\n__RUNATLOAD__=false\n", "failed"},
		{"exited ok", "system/com.dashbord.api = {\n\tstate = not running\n\tlast exit code = 0\n}\n", "stopped"},
	}
	for _, c := range cases {
		got, msg := parseLaunchdStatus(c.out)
		if got != c.want {
			t.Errorf("%s: status = %q (%s), want %q", c.name, got, msg, c.want)
		}
	}
}
