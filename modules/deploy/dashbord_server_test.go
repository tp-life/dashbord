package deploy

import (
	"testing"

	"dashbord/modules/hostkit/dashbordserver"
)

func TestDashbordServerRequestValidate(t *testing.T) {
	req := dashbordServerRequest{Options: dashbordserver.Options{Domain: "dash.example.com"}, PanelPassword: "short"}
	if err := req.validate(); err == nil {
		t.Fatal("short password accepted")
	}
	req.PanelPassword = "long enough pw"
	if err := req.validate(); err != nil {
		t.Fatal(err)
	}
}
