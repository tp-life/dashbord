package contracts_test

import (
	"context"
	"testing"

	"github.com/tp-life/workbench"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/moduletest"

	frpmod "dashbord/modules/frp"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/localsvc"
	localcontract "dashbord/modules/localsvc/contract"
)

// Phase 2D: frp runs and lists its local frpc unit through 本机服务's capabilities instead of
// importing modules/localsvc.
func TestFrpReachesLocalServicesThroughContracts(t *testing.T) {
	app, h := moduletest.NewHost(t, "frp", workbench.WithFeatures())
	wb, dir := h.Store(), t.TempDir()
	local, err := localsvc.New(wb, dir)
	if err != nil {
		t.Fatal(err)
	}
	frp := frpmod.New(wb, cmdkit.NewExecRunner(nil), nil, nil, dir)
	if err := app.Register(local, frp); err != nil {
		t.Fatalf("register: %v", err)
	}
	if problems := app.ValidateTopology(); len(problems) > 0 {
		t.Fatalf("topology problems: %v", problems)
	}
	b := app.Broker()
	for _, id := range []string{localcontract.RefStatusV1.ID, localcontract.ControlRefV1.ID, localcontract.RegisterV1.ID, localcontract.UnregisterV1.ID} {
		if !broker.Available(b, id) {
			t.Errorf("%s not available", id)
		}
	}
	ctx := context.Background()
	ref := localcontract.ServiceRef{Kind: localcontract.KindSystemd, Scope: "user", Ref: "dashbord-frpc.service"}
	reg := localcontract.Registration{ServiceRef: ref, Name: "frpc", GroupName: "frp"}
	first, err := localcontract.RegisterV1.Invoke(ctx, b, "frp", reg)
	if err != nil || first.Existed {
		t.Fatalf("register = %+v, %v", first, err)
	}
	if again, err := localcontract.RegisterV1.Invoke(ctx, b, "frp", reg); err != nil || !again.Existed || again.ID != first.ID {
		t.Fatalf("second register = %+v, %v", again, err)
	}
	if res, err := localcontract.UnregisterV1.Invoke(ctx, b, "frp", ref); err != nil || res.Removed != 1 {
		t.Fatalf("unregister = %+v, %v", res, err)
	}
	if _, err := localcontract.ControlRefV1.Invoke(ctx, b, "frp", localcontract.ControlReq{ServiceRef: ref, Action: "enable"}); err == nil {
		t.Fatal("unsupported action accepted")
	}
}
