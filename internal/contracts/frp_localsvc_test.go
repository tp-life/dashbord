// 宿主装配真实 FRP 与本机服务，在隔离库中验证各自定义的消息可以互通。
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

// TestFrpReachesLocalServicesThroughContracts 接收 t（*testing.T），无返回值。能力缺席、协议不兼容或登记不幂等时失败。
func TestFrpReachesLocalServicesThroughContracts(t *testing.T) {
	app, h := moduletest.NewHost(t, "frp", workbench.WithFeatures())
	wb, dir := h.Store(), t.TempDir()
	local, err := localsvc.New(wb, dir)
	if err != nil {
		t.Fatal(err)
	}
	frp := frpmod.New(wb, cmdkit.NewExecRunner(nil), nil, dir)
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
	// 先以 FRP 自己的注册消息登记，再通过所有者重复登记并核对同一条记录。只操作临时库，不启停系统单元。
	clientRef := frpmod.ServiceRef{Kind: "systemd", Scope: "user", Ref: "dashbord-frpc.service"}
	request := frpmod.UnitRegistration{ServiceRef: clientRef, Name: "frpc", GroupName: "frp", ConfigPaths: []string{dir + "/frpc.toml"}}
	if _, err := broker.Invoke[frpmod.UnitRegistration, struct{}](ctx, b, "frp", "local.register.v1", request); err != nil {
		t.Fatal(err)
	}
	services, err := local.Store().ListLocalServices()
	if err != nil || len(services) != 1 || services[0].GroupName != "frp" || len(services[0].ConfigPaths) != 1 || services[0].ConfigPaths[0] != request.ConfigPaths[0] {
		t.Fatalf("本机登记字段不完整 %v", err)
	}
	ref := localcontract.ServiceRef{Kind: localcontract.KindSystemd, Scope: "user", Ref: "dashbord-frpc.service"}
	reg := localcontract.Registration{ServiceRef: ref, Name: "frpc", GroupName: "frp"}
	first, err := localcontract.RegisterV1.Invoke(ctx, b, "frp", reg)
	if err != nil || !first.Existed || first.ID != services[0].ID {
		t.Fatalf("register = %+v, %v", first, err)
	}
	if res, err := localcontract.UnregisterV1.Invoke(ctx, b, "frp", ref); err != nil || res.Removed != 1 {
		t.Fatalf("unregister = %+v, %v", res, err)
	}
	if _, err := localcontract.ControlRefV1.Invoke(ctx, b, "frp", localcontract.ControlReq{ServiceRef: ref, Action: "enable"}); err == nil {
		t.Fatal("unsupported action accepted")
	}
}
