// 使用真实宿主总线验证穿透与部署的双向原生协议。所有操作停在预览或任务互斥阶段，不访问真实主机。
package contracts_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/tp-life/workbench/broker"

	deploymodel "dashbord/modules/deploy/model"
	frpmod "dashbord/modules/frp"
)

// TestFrpHostCapabilities 接收 t（测试上下文），无返回值。越权、泄漏凭据、原生协议不匹配或缺失引用处理错误时失败。
func TestFrpHostCapabilities(t *testing.T) {
	e := newWeakRefsEnv(t)
	host, err := e.st.DeployRecords().CreateHost(deploymodel.HostInput{Name: "edge", Host: "192.0.2.2", Port: 22, Username: "internal-user", AuthType: "password", Password: "private-password"})
	if err != nil {
		t.Fatal(err)
	}
	b := e.app.Broker()
	ctx := context.Background()
	msg := json.RawMessage(`{"id":"` + host.ID + `"}`)
	caller := broker.BuiltinCaller("frp")
	for _, id := range []string{"deploy.host_target.v1", "deploy.host_job.v1", "deploy.host_dial.v1", "deploy.ensure_caddy.v1", "deploy.upsert_wildcard_dns.v1", "frp.host_component.v1", "frp.host_probe.v1", "deploy.ssh_target.v1", "deploy.host_links.v1", "deploy.connector_target.v1"} {
		if !broker.Available(b, id) {
			t.Fatalf("未装配 %s", id)
		}
		if _, err := b.CallLocal(ctx, broker.BuiltinCaller("unrelated"), id, msg); err == nil {
			t.Fatalf("允许未授权调用 %s", id)
		}
		if _, err := b.Call(ctx, caller, id, msg); err == nil {
			t.Fatalf("通用入口允许调用 %s", id)
		}
	}
	raw, err := b.CallLocal(ctx, caller, "deploy.host_target.v1", msg)
	if err != nil {
		t.Fatal(err)
	}
	data, ok := raw.([]byte)
	var fields map[string]any
	if !ok || json.Unmarshal(data, &fields) != nil || fields["found"] != true || fields["host"] != host.Host || fields["id"] != host.ID || len(fields) != 5 || strings.Contains(string(data), "private-password") || strings.Contains(string(data), "internal-user") {
		t.Fatal("主机预检字段不符合最小投影")
	}
	if _, err := b.CallLocal(ctx, caller, "deploy.host_target.v1", json.RawMessage(`{"id":"__local__"}`)); err == nil {
		t.Fatal("预检接受了本机")
	}
	meta := e.do(t, http.MethodGet, "/api/hosts/"+host.ID+"/components?cached=1", "")
	if meta.Code != 200 || !strings.Contains(meta.Body.String(), "/etc/frp/frpc.toml") {
		t.Fatalf("主机未获取组件展示信息 %d %s", meta.Code, meta.Body)
	}
	preview := e.do(t, http.MethodPost, "/api/frps/preview?host_id="+host.ID, `{"token":"private-preview-token","dashboard_pass":"private-preview-pass"}`)
	if preview.Code != 200 || !strings.Contains(preview.Body.String(), "config") || strings.Contains(preview.Body.String(), "private-preview") {
		t.Fatalf("安装预览失败或泄漏凭据，状态 %d", preview.Code)
	}
	// 占住真实队列目标，验证安装闭包与部署任务协议匹配，不启动网络连接。
	release := make(chan struct{})
	defer close(release)
	// 接收任务上下文、目标和日志出口，无远端副作用，测试结束后返回成功。
	if _, err := e.deploy.InitTasks.StartJob(host.ID, "占用", func(context.Context, *deploymodel.Host, func(string)) error { <-release; return nil }); err != nil {
		t.Fatal(err)
	}
	busy := e.do(t, http.MethodPost, "/api/hosts/"+host.ID+"/frps", `{}`)
	if busy.Code != 400 || !strings.Contains(busy.Body.String(), "运行中的初始化任务") {
		t.Fatalf("未走主机互斥 %d %s", busy.Code, busy.Body)
	}
	srv := &frpmod.FrpServer{HostID: "missing-host", Addr: "edge.test", BindPort: 7000}
	if err := e.st.FrpStore().UpsertFrpServer(srv); err != nil {
		t.Fatal(err)
	}
	patch := e.do(t, http.MethodPut, "/api/frp/servers/"+srv.ID, `{"addr":"edge.test","bind_port":7001,"token":"recovered-token-123"}`)
	got, err := e.st.FrpStore().GetFrpServer(srv.ID)
	if err != nil || patch.Code != 200 || got.BindPort != 7001 || got.Token != "recovered-token-123" || !got.HasToken || got.SecretUnreadable {
		t.Fatalf("无法修复已确认缺失的主机引用 %d %v %s", patch.Code, err, patch.Body)
	}
}
