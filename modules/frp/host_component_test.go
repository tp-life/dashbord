// 组件控制测试只渲染脚本和使用临时数据库，绝不在测试机上运行安装或卸载命令。
package frp

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

// TestFrpComponentActions 接收 t（测试上下文），无返回值。动作白名单、确认和系统适配不符合预期时失败。
func TestFrpComponentActions(t *testing.T) {
	for _, q := range []componentRequest{{Name: "frps", Action: "uninstall"}, {Name: "frpc", Action: "restart; invalid"}, {Name: "unknown", Action: "start"}} {
		if _, err := q.script(false); err == nil {
			t.Fatalf("错误地允许操作 %+v", q)
		}
	}
	q := componentRequest{Name: "frps", Action: "uninstall", Confirm: true}
	if _, err := q.script(true); err == nil {
		t.Fatal("不支持的系统不能卸载服务端")
	}
	q.Name = "frpc"
	if script, err := q.script(true); err != nil || !strings.Contains(script, "launchctl") {
		t.Fatalf("缺少苹果系统卸载脚本 %v", err)
	}
}

// TestFrpForgetComponent 接收 t（测试上下文），无返回值。使用串行隔离库检验引用保护、清理顺序及重复请求，数据库错误使测试失败。
func TestFrpForgetComponent(t *testing.T) {
	st := openStore(t)
	srv := &FrpServer{Managed: true, HostID: "server", Addr: "edge.test", BindPort: 7000}
	if err := st.UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	adopted := &FrpServer{HostID: "adopted", Addr: "adopted.test", BindPort: 7000}
	if err := st.UpsertFrpServer(adopted); err != nil {
		t.Fatal(err)
	}
	if err := st.checkServerUninstall(adopted.HostID); err == nil {
		t.Fatal("接管的服务端不应允许远端卸载")
	}
	cli := &FrpClient{HostID: "client", ServerID: srv.ID, Name: "demo"}
	if err := st.UpsertFrpClient(cli); err != nil {
		t.Fatal(err)
	}
	// 来自远端的墓碑同样不能破坏本机客户端，拒绝时保持原服务端记录。
	if deleted, err := st.SyncDeleteFrpServerBySyncID(FrpServerSyncEntityID(srv)); err != nil || deleted {
		t.Fatalf("合入墓碑时未保护客户端 %v", err)
	}
	if err := st.checkServerUninstall(srv.HostID); err == nil {
		t.Fatal("未阻止仍有客户端的服务端卸载")
	}
	if err := st.forgetComponent(srv.HostID, "frps"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetFrpServer(srv.ID); err != nil {
		t.Fatal("仍有引用的服务端被删除", err)
	}
	if err := st.forgetComponent(cli.HostID, "frpc"); err != nil {
		t.Fatal(err)
	}
	if err := st.checkServerUninstall(srv.HostID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.forgetComponent(srv.HostID, "frps"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := st.GetFrpServer(srv.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatal("无引用的服务端未清理", err)
	}
}

// TestFrpHostProviderDisabled 接收 t（测试上下文），无返回值。切换宿主策略后必须立即拒绝预检，权限失效不能被当作主机删除。
func TestFrpHostProviderDisabled(t *testing.T) {
	enabled := true
	// 接收模块标识并返回当前开关状态。测试串行调用，不需要额外的并发同步。
	b := broker.New(func(id string) bool { return id != "deploy" || enabled }, nil)
	// 接收上下文、宿主身份与原生查询，返回固定的最小只读投影，不读取数据库或建立连接。
	err := b.ProvideWithLocal("deploy", module.CapabilitySpec{ID: hostTargetV1, Effect: "read", Visibility: "compiled_only"}, nil, func(context.Context, broker.Caller, any) (any, error) {
		return []byte(`{"id":"edge","found":true,"name":"target"}`), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	m := &Module{bus: b}
	if v, err := m.hostTarget(t.Context(), "edge", false); err != nil || v.Name != "target" {
		t.Fatalf("预检失败 %v", err)
	}
	enabled = false
	if _, err := m.hostTarget(t.Context(), "edge", false); !broker.IsUnavailable(err) {
		t.Fatalf("停用后仍使用已有结果 %v", err)
	}
}
