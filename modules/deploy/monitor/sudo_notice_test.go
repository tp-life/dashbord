package monitor

import (
	"errors"
	"strings"
	"testing"

	deploymodel "dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/model"
)

func TestSudoFailureNotice(t *testing.T) {
	mac := &deploymodel.Host{Username: "tp", OSFamily: model.OSDarwin, AuthType: "key"}
	cases := []struct {
		host *deploymodel.Host
		out  string
		want string
	}{
		{mac, "sudo: a password is required\n", "macOS 的 sudo 默认需要密码"},
		{&deploymodel.Host{Username: "tp", OSFamily: model.OSDarwin, SudoPassword: "x"}, "Sorry, try again.\nsudo: 1 incorrect password attempt\n", "sudo 密码不正确"},
		{&deploymodel.Host{Username: "tp", OSFamily: model.OSDarwin, SudoPassword: "x"}, "tp is not in the sudoers file.\n", "管理员"},
		{&deploymodel.Host{Username: "tp", OSFamily: "debian", SudoPassword: "x"}, "something odd", "something odd"},
	}
	for _, c := range cases {
		if got := sudoFailureNotice(c.host, "", c.out, errors.New("exit status 1")); !strings.Contains(got, c.want) {
			t.Errorf("%q -> %q, want %q", c.out, got, c.want)
		}
	}
	if lastLine("warn\n0\n") != "0" {
		t.Fatal("lastLine")
	}
}
