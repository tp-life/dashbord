// 本文件仅使用内存组网目录和临时数据库，检查首次连接的向导决策，不拨号。
package remoteaccess

import (
	"context"
	"dashbord/modules/hostkit/cmdkit"
	"dashbord/modules/remoteaccess/domain"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

// TestFirstWizard 检查未保存档案时是否显示来源和身份确认。
// 参数 t（*testing.T）记录失败，无返回值。目录或准备请求失败、跳过首次确认均报错。
func TestFirstWizard(t *testing.T) {
	mod, _, r := newTestModule(t, false)
	_, views, err := mod.buildDeviceCatalog(t.Context())
	if err != nil || len(views) == 0 {
		t.Fatalf("模拟目录加载失败 %v", err)
	}
	for _, path := range []string{"/remote-access/devices", "/remote-access/sessions"} {
		list := doJSON(t, r, http.MethodGet, path, nil, nil)
		if list.Code != 200 || len(list.Result().Cookies()) != 0 {
			t.Fatalf("并行目录读取不能签发客户端身份 %s", path)
		}
	}
	w := doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{"device_id": views[0].ID, "purpose": "terminal"}, nil)
	var p preparedConnection
	if w.Code != http.StatusOK || json.Unmarshal(w.Body.Bytes(), &p) != nil {
		t.Fatalf("准备失败 %d", w.Code)
	}
	if p.CanOneClickConnect {
		t.Fatalf("首次跳过向导，账号 %s，档案 %q，信任 %v，协议 %s", p.Username, p.ProfileID, p.HostKeyVerified, p.Protocol)
	}
}

// TestPrepareBoundaries 验证终端协议及远端执行主机不能绕过中转授权。
// 参数 t（*testing.T）记录断言，无返回值。请求未被拒绝时报告测试失败。
func TestPrepareBoundaries(t *testing.T) {
	m, auth, r := newTestModule(t, false)
	snap, devs, err := m.buildDeviceCatalog(t.Context())
	if err != nil || len(devs) == 0 {
		t.Fatal("目录不可用")
	}
	body := map[string]any{"device_id": devs[0].ID, "purpose": "terminal", "protocol": "vnc"}
	const path = "/remote-access/connections/prepare"
	if w := doJSON(t, r, http.MethodPost, path, body, nil); w.Code != 400 {
		t.Errorf("终端错误接受 VNC，状态 %d", w.Code)
	}
	auth.server = true
	snap.Remote = true
	snap.ExecHostID = "jump"
	m.Catalog = StaticNetworkCatalog{Snap: snap}
	body["protocol"] = "ssh"
	if w := doJSON(t, r, http.MethodPost, path, body, nil); w.Code != 403 {
		t.Errorf("未授权中转，状态 %d", w.Code)
	}
}

// TestLiveRouteAndFilePermission 用临时策略验证 SSH 与 SFTP 独立授权及同账号内地址重用。
// 参数 t（*testing.T）收集结果，无返回值。缺授权、节点变化后仍可接入时报告失败。
func TestLiveRouteAndFilePermission(t *testing.T) {
	m, auth, _ := newTestModule(t, true)
	defer m.Close()
	snap, devices, err := m.buildDeviceCatalog(t.Context())
	if err != nil || len(devices) == 0 {
		t.Fatal("无法载入模拟网络")
	}
	d := devices[0]
	ls := &liveSession{Meta: domain.RemoteSession{ID: "route", DeviceID: d.ID, ScopeKey: scopeKeyFromSnapshot(snap), AuthGeneration: auth.gen, Protocol: domain.ProtocolSSH, Purpose: domain.PurposeTerminal, State: domain.SessionConnected, Route: domain.RouteSnapshot{ExecMode: "server_relay", TargetAddr: d.PrimaryIP, TargetPort: 22, ViaRelay: true}}, TargetKind: d.Identity.TargetKind, TargetKey: d.Identity.TargetKey, TargetAddr: d.PrimaryIP, ViaRelay: true, quotaKind: domain.PurposeTerminal}
	pol := domain.DefaultAccessPolicy()
	pol.AllowFileTransfer = true
	pol.RelayEnabled = true
	pol.RelayGrants = []domain.RelayGrant{{TargetKey: d.Identity.TargetKey, Protocols: []string{domain.ProtocolSSH}}}
	if _, err := m.st.SavePolicy(pol); err != nil {
		t.Fatal(err)
	}
	if _, err := m.recheckAccess(t.Context(), ls, false); err != nil {
		t.Fatal(err)
	}
	if _, err := m.recheckAccess(t.Context(), ls, true); !errors.Is(err, domain.ErrPolicyDenied) {
		t.Fatalf("SSH 授权不应允许文件访问 %v", err)
	}
	pol.RelayGrants[0].Protocols = append(pol.RelayGrants[0].Protocols, domain.ProtocolSFTP)
	if _, err := m.st.SavePolicy(pol); err != nil {
		t.Fatal(err)
	}
	if _, err := m.recheckAccess(t.Context(), ls, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.sessions.ReserveSession("owner", "", ls, pol.Quotas); err != nil {
		t.Fatal(err)
	}
	snap.Peers[0].IPs = []string{"100.64.0.99"}
	m.Catalog = StaticNetworkCatalog{Snap: snap}
	if _, err := m.sessions.IssueStreamTicket(ls.Meta.ID, "owner", auth.gen, 0, snap, pol); !errors.Is(err, domain.ErrIdentityChanged) {
		t.Fatalf("未拒绝旧路径 %v", err)
	}
	m.checkScopeChange(t.Context())
	if m.sessions.IsActive(ls.Meta.ID) {
		t.Fatal("同一网络地址更改后仍有活动会话")
	}
}

// TestRemoteAccessStopAndCapacity 并发争抢默认配额，并检查独立停用后的清理和恢复。
// 参数 t（*testing.T）记录断言，无返回值。超限、拒绝原因不正确或配额未归零均失败。
func TestRemoteAccessStopAndCapacity(t *testing.T) {
	m, _, router := newTestModule(t, false)
	enabled := true
	m.Enabled = func() bool { return enabled }
	defer m.Close()
	for round := 0; round < 3; round++ {
		var wg sync.WaitGroup
		for n := 0; n < 36; n++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for _, purpose := range []string{domain.PurposeTerminal, domain.PurposeDesktop} {
					id := fmt.Sprintf("%d-%s-%d", round, purpose, n)
					ls := &liveSession{Meta: domain.RemoteSession{ID: id, State: domain.SessionConnected, Purpose: purpose}, quotaKind: purpose}
					if _, _, err := m.sessions.ReserveSession("owner", id, ls, domain.QuotaPolicy{}); err != nil && !errors.Is(err, domain.ErrCapacityExceeded) {
						t.Error(err)
					}
				}
				if _, err := m.sessions.ReserveTransfer("transfer", "upload", "file", "", 0, nil); err != nil && !errors.Is(err, domain.ErrCapacityExceeded) {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		if a, b, c := m.sessions.QuotaStats(); a != 20 || b != 4 || c != 3 {
			t.Fatalf("配额异常 %d/%d/%d", a, b, c)
		}
		enabled = false
		m.Stop()
		if a, b, c := m.sessions.QuotaStats(); a+b+c != 0 {
			t.Fatalf("停用后未释放 %d/%d/%d", a, b, c)
		}
		if w := doJSON(t, router, http.MethodGet, "/remote-access/devices", nil, nil); w.Code != 409 {
			t.Fatalf("停用后返回 %d", w.Code)
		}
		enabled = true
		if w := doJSON(t, router, http.MethodGet, "/remote-access/devices", nil, nil); w.Code != 200 {
			t.Fatalf("恢复后返回 %d", w.Code)
		}
	}
}

// gatewayRecorder 只记录模拟网关命令，禁止测试操作宿主的 Docker 或系统服务。
type gatewayRecorder struct {
	cmdkit.Runner
	calls []string
	label string
}

// Run 记录命令 c（cmdkit.Cmd），ctx 为测试上下文。返回模拟检查结果或模拟安装冲突。
func (g *gatewayRecorder) Run(ctx context.Context, c cmdkit.Cmd) ([]byte, error) {
	g.calls = append(g.calls, strings.Join(c.Args, " "))
	switch c.Args[0] {
	case "inspect":
		return []byte(strings.Repeat("a", 64) + " " + g.label), nil
	case "run":
		return nil, errors.New("容器名称冲突")
	}
	return nil, ctx.Err()
}

// TestGatewayIsolation 验证安装碰撞、非托管实例、实际探测目标及执行主机隔离。
// 参数 t（*testing.T）负责测试失败处理，无返回值。模拟器收到越界命令或错误目标即失败。
func TestGatewayIsolation(t *testing.T) {
	m, _, _ := newTestModule(t, false)
	defer m.Close()
	rec := &gatewayRecorder{label: "another"}
	m.runner = rec
	gw := &domain.GatewayConfig{ID: "owned", Kind: "docker", Addr: "127.0.0.1:4822", Name: "local", ContainerName: "test-guacd", Managed: true, Enabled: true}
	if err := m.execGatewayAction(t.Context(), gw, "install_docker"); err == nil || len(rec.calls) != 1 || !strings.Contains(rec.calls[0], "--label dashbord.gateway=owned") {
		t.Fatalf("安装碰撞后执行额外操作 %v", rec.calls)
	}
	if err := m.execGatewayAction(t.Context(), gw, "stop"); !errors.Is(err, domain.ErrPolicyDenied) || len(rec.calls) != 2 {
		t.Fatalf("错误停止其他容器 %v", rec.calls)
	}
	rec.label = gw.ID
	if err := m.execGatewayAction(t.Context(), gw, "stop"); err != nil || rec.calls[len(rec.calls)-1] != "stop "+strings.Repeat("a", 64) {
		t.Fatalf("未锁定实例 %v", rec.calls)
	}
	route := domain.RouteSnapshot{TargetAddr: "100.64.0.20", TargetPort: 3390, ExecMode: "remote_host", ExecHostID: "jump-a"}
	if ok, _ := m.probeDockerGatewayRoute(t.Context(), *gw, route); !ok || !strings.HasSuffix(rec.calls[len(rec.calls)-1], "100.64.0.20 3390") {
		t.Fatal(rec.calls)
	}
	if _, err := m.st.SaveGateway(gw); err != nil {
		t.Fatal(err)
	}
	if _, err := m.gatewayForRoute("", route); err == nil {
		t.Fatal("不允许远端路径回退本机网关")
	}
	gw.ID = "remote"
	gw.Kind = "remote"
	gw.HostID = "jump-a"
	if _, err := m.st.SaveGateway(gw); err != nil {
		t.Fatal(err)
	}
	if selected, err := m.gatewayForRoute("", route); err != nil || selected.ID != "remote" {
		t.Fatalf("选择远程网关失败 %v", err)
	}
}

// TestTerminalSlowReader 模拟读端停顿期间两个输出泵写入超过旧通道容量的数据。
// 参数 t（*testing.T）报告序号跳变、遗漏或未声明的缓冲裁剪。无返回值，不需要真实 SSH 连接。
func TestTerminalSlowReader(t *testing.T) {
	m := new(Module)
	ls := &liveSession{buf: newTerminalRingBuffer(600, 4096), outCh: make(chan struct{}, 1)}
	var producers sync.WaitGroup
	for range 2 {
		producers.Go(func() {
			for range 250 {
				m.publishTerminalBytes(ls, []byte("x\n"))
			}
		})
	}
	producers.Wait()
	if len(ls.outCh) != 1 {
		t.Fatal("应合并待读通知")
	}
	<-ls.outCh
	chunks, gap, seq := ls.buf.Since(0)
	if len(chunks) != 500 || gap || seq != 500 || ls.Meta.LastSeq != seq {
		t.Fatal("短暂停顿导致输出丢失")
	}
	for i, ch := range chunks {
		if ch.Seq != uint64(i+1) {
			t.Fatal("输出乱序")
		}
	}
	for range 150 {
		m.publishTerminalBytes(ls, []byte("x\n"))
	}
	for _, from := range []uint64{0, 1, 49, 50, 500, 650} {
		chunks, gap, seq = ls.buf.Since(from)
		if gap != (from < 50) || seq != 650 || uint64(len(chunks)) != 650-max(50, from) {
			t.Fatalf("续接序号 %d 的缺口或数量不正确", from)
		}
	}
}

// TestMacRemoteLoginDefault 核对 macOS 远程登录的默认协议和手动覆盖，Linux 保留组网登录推荐。
// 参数 t（*testing.T）用于报告准备请求失败和协议串用。无返回值，使用内存目录，不连接真实设备。
func TestMacRemoteLoginDefault(t *testing.T) {
	m, _, r := newTestModule(t, false)
	defer m.Close()
	snap, _ := m.Catalog.Snapshot(t.Context())
	snap.Peers = snap.Peers[:1]
	for _, platform := range []string{"macOS", "Darwin", "linux"} {
		snap.Peers[0].OS = platform
		_, views, err := m.buildDeviceCatalog(t.Context())
		if err != nil || len(views) != 1 {
			t.Fatal("模拟目录不可用")
		}
		for _, explicit := range []string{"", "tailscale_ssh"} {
			want := domain.ProtocolSSH
			if platform == "linux" || explicit != "" {
				want = domain.ProtocolTailscaleSSH
			}
			w := doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{"device_id": views[0].ID, "purpose": "terminal", "protocol": explicit}, nil)
			var prep preparedConnection
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &prep) != nil || prep.Protocol != want || (want == domain.ProtocolSSH && prep.AuthType != domain.AuthPassword) || views[0].RecommendedDesktop != domain.ProtocolVNC {
				t.Errorf("%s 显式协议 %q，收到 %s/%s，桌面推荐 %s", platform, explicit, prep.Protocol, prep.AuthType, views[0].RecommendedDesktop)
			}
		}
	}
}
