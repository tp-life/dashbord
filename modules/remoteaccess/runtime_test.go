package remoteaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/remoteaccess/domain"
)

type stubAuthState struct {
	gen    string
	server bool
}

func (s *stubAuthState) AuthGeneration() string      { return s.gen }
func (s *stubAuthState) IsServerProfile() bool       { return s.server }
func (s *stubAuthState) LocalInstallAllowed() error  { return nil }
func (s *stubAuthState) LocalServicesAllowed() error { return nil }

func newTestModule(t *testing.T, serverProfile bool) (*Module, *stubAuthState, chi.Router) {
	t.Helper()
	dir := t.TempDir()
	cip, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "ra.db"), cip)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = wb.Close() })
	if err := wb.MigrateModule(SyncModRemoteAccess, Migrations()); err != nil {
		t.Fatal(err)
	}

	auth := &stubAuthState{gen: "gen-1", server: serverProfile}
	mod := New(wb, dir, nil)
	mod.AuthState = auth
	mod.Catalog = StaticNetworkCatalog{
		Snap: &NetworkSnapshot{
			Enabled:          true,
			Connected:        true,
			BackendState:     "Running",
			Where:            "本机",
			ControlURL:       "https://controlplane.tailscale.com",
			NetworkID:        "tailnet-demo",
			AccountScope:     "alice@example.com",
			SourceNodeName:   "mac-dev",
			SourceUser:       "alice",
			AuthorizedRoutes: []string{"10.10.0.0/24"},
			Peers: []NetworkPeer{
				{
					NodeID:   "node-ubuntu-1",
					HostName: "ubuntu-lab",
					DNSName:  "ubuntu-lab.tailnet-demo.ts.net",
					OS:       "linux",
					IPs:      []string{"100.64.0.10"},
					Online:   true,
				},
				{
					NodeID:   "node-win-1",
					HostName: "win-workstation",
					DNSName:  "win-workstation.tailnet-demo.ts.net",
					OS:       "windows",
					IPs:      []string{"100.64.0.20"},
					Online:   true,
				},
			},
		},
	}
	r := chi.NewRouter()
	mod.Mount(r)
	return mod, auth, r
}

func doJSON(t *testing.T, r http.Handler, method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.RemoteAddr = "127.0.0.1:50000"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestDeviceCatalogSubnetValidationAndProfileCRUD(t *testing.T) {
	mod, _, r := newTestModule(t, false)

	// 1. Live unmanaged devices are visible with terminal/desktop/files actions.
	w := doJSON(t, r, http.MethodGet, "/remote-access/devices", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("GET /devices = %d %s", w.Code, w.Body)
	}
	var listResp struct {
		Devices []DeviceView `json:"devices"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Devices) != 2 {
		t.Fatalf("expected 2 devices, got %d", len(listResp.Devices))
	}
	devID := listResp.Devices[0].ID

	// 2. Unauthorized subnet target must be rejected with 403 NO_ROUTE.
	w = doJSON(t, r, http.MethodPost, "/remote-access/devices", map[string]any{
		"identity": map[string]any{"target_kind": "subnet", "target_key": "192.168.99.5"},
		"alias":    "illegal-subnet",
	}, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("unauthorized subnet expected 403, got %d %s", w.Code, w.Body)
	}

	// 3. Authorized subnet target succeeds.
	w = doJSON(t, r, http.MethodPost, "/remote-access/devices", map[string]any{
		"identity":    map[string]any{"target_kind": "subnet", "target_key": "10.10.0.55"},
		"alias":       "nas-box",
		"subnet_cidr": "10.10.0.0/24",
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("authorized subnet expected 201, got %d %s", w.Code, w.Body)
	}

	// 4. Saving credentials when local policy disallows it must be rejected with 403 POLICY_DENIED.
	w = doJSON(t, r, http.MethodPost, "/remote-access/profiles", map[string]any{
		"device_id":       devID,
		"name":            "root-ssh",
		"purpose":         "terminal",
		"protocol":        "ssh",
		"username":        "root",
		"port":            22,
		"auth_type":       "password",
		"save_credential": true,
		"secret":          map[string]any{"credential_type": "password", "password": "secret"},
	}, nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("save_credential when disallowed expected 403, got %d %s", w.Code, w.Body)
	}

	// 5. Enable save credentials in local policy -> create profile -> version conflict returns 409.
	pol, _ := mod.st.GetPolicy()
	pol.AllowSaveCredentials = true
	_, _ = mod.st.SavePolicy(pol)

	w = doJSON(t, r, http.MethodPost, "/remote-access/profiles", map[string]any{
		"device_id":       devID,
		"name":            "root-ssh",
		"purpose":         "terminal",
		"protocol":        "ssh",
		"username":        "root",
		"port":            22,
		"auth_type":       "password",
		"save_credential": true,
		"set_as_default":  true,
		"secret":          map[string]any{"credential_type": "password", "password": "secret"},
	}, nil)
	if w.Code != http.StatusCreated {
		t.Fatalf("create profile expected 201, got %d %s", w.Code, w.Body)
	}
	var prof domain.ConnectionProfile
	_ = json.Unmarshal(w.Body.Bytes(), &prof)
	if !prof.HasSavedSecret || prof.Version != 1 {
		t.Fatalf("unexpected profile: %+v", prof)
	}

	// Stale version update -> 409 VERSION_CONFLICT.
	w = doJSON(t, r, http.MethodPut, "/remote-access/profiles/"+prof.ID, map[string]any{
		"device_id":        devID,
		"name":             "root-ssh-v2",
		"purpose":          "terminal",
		"protocol":         "ssh",
		"username":         "root",
		"port":             22,
		"auth_type":        "password",
		"expected_version": 99,
	}, nil)
	if w.Code != http.StatusConflict {
		t.Fatalf("stale version expected 409, got %d %s", w.Code, w.Body)
	}

	// Clear credential keeps profile intact.
	w = doJSON(t, r, http.MethodDelete, "/remote-access/profiles/"+prof.ID+"/credential", nil, nil)
	if w.Code != http.StatusOK {
		t.Fatalf("clear credential expected 200, got %d %s", w.Code, w.Body)
	}
	after, err := mod.st.GetProfile(prof.ID)
	if err != nil || after.HasSavedSecret {
		t.Fatalf("expected profile intact with cleared secret, got (%+v, %v)", after, err)
	}
}

func TestServerRelayPolicyAndQuotasAndAuthRotation(t *testing.T) {
	mod, auth, r := newTestModule(t, true)
	hdr := map[string]string{"X-RA-Client-Instance": "browser-instance-alpha-123456"}

	w := doJSON(t, r, http.MethodGet, "/remote-access/devices", nil, hdr)
	var listResp struct {
		Devices []DeviceView `json:"devices"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	winDev := listResp.Devices[1] // windows node

	// Server relay is disabled by default -> prepare must fail with 403 POLICY_DENIED.
	w = doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{
		"device_id": winDev.ID,
		"purpose":   "desktop",
		"protocol":  "rdp",
	}, hdr)
	if w.Code != http.StatusForbidden {
		t.Fatalf("server relay default-off expected 403, got %d %s", w.Code, w.Body)
	}

	// Enable relay and explicitly grant rdp on winDev.
	pol, _ := mod.st.GetPolicy()
	pol.RelayEnabled = true
	pol.RelayGrants = []domain.RelayGrant{{TargetKey: winDev.Identity.TargetKey, Protocols: []string{domain.ProtocolRDP}}}
	pol.Quotas.MaxDesktops = 1
	_, _ = mod.st.SavePolicy(pol)

	w = doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{
		"device_id": winDev.ID,
		"purpose":   "desktop",
		"protocol":  "rdp",
		"username":  "Admin",
	}, hdr)
	if w.Code != http.StatusOK {
		t.Fatalf("granted relay prepare expected 200, got %d %s", w.Code, w.Body)
	}
	var prep preparedConnection
	_ = json.Unmarshal(w.Body.Bytes(), &prep)

	// Create desktop session with idempotency request_id.
	w1 := doJSON(t, r, http.MethodPost, "/remote-access/sessions", map[string]any{
		"prepare_id": prep.ID,
		"request_id": "req-idem-1",
		"password":   "p@ss",
	}, hdr)
	if w1.Code != http.StatusCreated {
		t.Fatalf("create desktop session expected 201, got %d %s", w1.Code, w1.Body)
	}
	var sess domain.RemoteSession
	_ = json.Unmarshal(w1.Body.Bytes(), &sess)

	// Second desktop session exceeds MaxDesktops=1 -> 429 CAPACITY_EXCEEDED.
	w2Prep := doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{
		"device_id": winDev.ID, "purpose": "desktop", "protocol": "rdp", "username": "Admin",
	}, hdr)
	var prep2 preparedConnection
	_ = json.Unmarshal(w2Prep.Body.Bytes(), &prep2)
	w2 := doJSON(t, r, http.MethodPost, "/remote-access/sessions", map[string]any{
		"prepare_id": prep2.ID,
		"request_id": "req-idem-2",
		"password":   "p@ss",
	}, hdr)
	if w2.Code != http.StatusTooManyRequests {
		t.Fatalf("exceeding desktop quota expected 429, got %d %s", w2.Code, w2.Body)
	}

	// Issue single-use stream ticket for owner, reject another client instance.
	wAttOther := doJSON(t, r, http.MethodPost, "/remote-access/sessions/"+sess.ID+"/attach", map[string]any{}, map[string]string{"X-RA-Client-Instance": "other-client-99999999"})
	if wAttOther.Code != http.StatusUnauthorized {
		t.Fatalf("other client attach expected 401, got %d %s", wAttOther.Code, wAttOther.Body)
	}

	wAtt := doJSON(t, r, http.MethodPost, "/remote-access/sessions/"+sess.ID+"/attach", map[string]any{}, hdr)
	if wAtt.Code != http.StatusOK {
		t.Fatalf("owner attach expected 200, got %d %s", wAtt.Code, wAtt.Body)
	}
	var ticketCookie *http.Cookie
	for _, c := range wAtt.Result().Cookies() {
		if strings.HasPrefix(c.Name, "ra_st_") {
			ticketCookie = c
		}
	}
	if ticketCookie == nil || ticketCookie.Value == "" {
		t.Fatal("expected path-scoped HttpOnly stream ticket cookie")
	}

	// Simulate panel logout/rotation -> old stream ticket must immediately fail consumption.
	auth.gen = "gen-2"
	mod.OnAuthRotated()
	if _, err := mod.sessions.ConsumeStreamTicket(ticketCookie.Value, sess.ID, hashToken("browser-instance-alpha-123456"), auth.gen); err == nil {
		t.Fatal("stream ticket issued before auth rotation must be rejected")
	}

	// 登录代次轮换后先拒绝旧会话的直接启动，只有当前登录的原浏览器重新取得接入许可才恢复。
	if old := doJSON(t, r, http.MethodPost, "/remote-access/sessions/"+sess.ID+"/launch", nil, hdr); old.Code != http.StatusUnauthorized {
		t.Fatalf("旧代次原生启动应拒绝，实际 %d", old.Code)
	}
	if fresh := doJSON(t, r, http.MethodPost, "/remote-access/sessions/"+sess.ID+"/attach", map[string]any{}, hdr); fresh.Code != http.StatusOK {
		t.Fatalf("原浏览器重新认证失败 %d %s", fresh.Code, fresh.Body)
	}
	// 恢复后跨机启动仍不得向手机下发服务端回环地址。
	reqNative := httptest.NewRequest(http.MethodPost, "/remote-access/sessions/"+sess.ID+"/launch", nil)
	reqNative.RemoteAddr = "198.51.100.42:44321" // phone / remote browser
	reqNative.Header.Set("X-RA-Client-Instance", "browser-instance-alpha-123456")
	wNative := httptest.NewRecorder()
	r.ServeHTTP(wNative, reqNative)
	if wNative.Code != http.StatusOK {
		t.Fatalf("native launch check = %d %s", wNative.Code, wNative.Body)
	}
	var desc NativeLaunchDescriptor
	_ = json.Unmarshal(wNative.Body.Bytes(), &desc)
	if desc.Available || !desc.RecommendEmbedded {
		t.Fatalf("cross-host server-relay native launch must recommend embedded, got %+v", desc)
	}

	// Close session -> quota released -> new session allowed.
	wDel := doJSON(t, r, http.MethodDelete, "/remote-access/sessions/"+sess.ID, nil, hdr)
	if wDel.Code != http.StatusOK {
		t.Fatalf("delete session = %d", wDel.Code)
	}
	_, usedD, _ := mod.sessions.QuotaStats()
	if usedD != 0 {
		t.Fatalf("expected desktop quota released to 0, got %d", usedD)
	}
}

func TestRFBAndGuacReadOnlyFiltersAndRingBuffer(t *testing.T) {
	// 1. RFB read-only filter supports dynamic live toggling mid-session while staying frame-aligned.
	roFlag := false
	f := newRFBReadOnlyFilter(func() bool { return roFlag })
	f.handshakeOps = 4
	fbur := []byte{3, 1, 0, 0, 0, 0, 4, 0, 3, 0} // 10 bytes FramebufferUpdateRequest
	keyEv := []byte{4, 1, 0, 0, 0, 0, 0, 'a'}    // 8 bytes KeyEvent
	ptrEv := []byte{5, 1, 0, 10, 0, 20}          // 6 bytes PointerEvent

	// Initially writable -> all frames pass through.
	writableOut := f.FilterClientBytes(append(append([]byte(nil), fbur...), keyEv...))
	if !bytes.Equal(writableOut, append(append([]byte(nil), fbur...), keyEv...)) {
		t.Fatalf("writable RFB filter unexpectedly dropped frames")
	}

	// Flip to read-only mid-session -> KeyEvent(4) and PointerEvent(5) must be dropped immediately.
	roFlag = true
	out := f.FilterClientBytes(append(append(append([]byte(nil), fbur...), keyEv...), ptrEv...))
	if !bytes.Equal(out, fbur) {
		t.Fatalf("RFB read-only filter leaked input frames after live toggle: got %x, want %x", out, fbur)
	}

	// 2. Guacamole codec, internal tunnel opcode & read-only filter.
	inst := guacInstruction("select", "rdp")
	if inst != "6.select,3.rdp;" {
		t.Fatalf("guacInstruction = %q", inst)
	}
	if !isGuacInternalInstruction(guacInstruction("", "PING", "12345")) {
		t.Fatal("expected internal tunnel instruction to be recognized")
	}
	if !isGuacWriteInstruction(guacInstruction("key", "65", "1")) {
		t.Fatal("expected key instruction to be blocked in read-only mode")
	}
	if !isGuacWriteInstruction(guacInstruction("mouse", "100", "200", "1")) {
		t.Fatal("expected mouse instruction to be blocked in read-only mode")
	}
	if isGuacWriteInstruction(guacInstruction("sync", "12345")) {
		t.Fatal("sync instruction must be allowed in read-only mode")
	}

	// 3. Terminal ring buffer bounded replay and gap detection.
	ring := newTerminalRingBuffer(3, 64)
	s1 := ring.Append([]byte("line1\n"))
	_ = ring.Append([]byte("line2\n"))
	_ = ring.Append([]byte("line3\n"))
	_ = ring.Append([]byte("line4\n"))
	s5 := ring.Append([]byte("line5\n"))
	chunks, gap, latest := ring.Since(s1)
	if !gap || latest != s5 || len(chunks) == 0 {
		t.Fatalf("expected gap=true, latest=%d, non-empty chunks; got gap=%v latest=%d len=%d", s5, gap, latest, len(chunks))
	}

	// 4. History restart recovery marks unclosed rows as interrupted via module.Lifecycle Start().
	mod, _, _ := newTestModule(t, false)
	_ = mod.st.InsertHistoryStart(domain.HistoryEntry{
		SessionID: "s-unclosed", DeviceID: "d1", DeviceName: "lab", Protocol: "ssh", Purpose: "terminal", StartedAt: time.Now().UTC(), Result: "running",
	})
	mod.Start()
	defer mod.Stop()
	items, _, _ := mod.st.ListHistory("", "", "", 10, 0)
	if len(items) != 1 || items[0].Result != "interrupted" {
		t.Fatalf("expected unclosed history marked interrupted on restart, got %+v", items)
	}
}

func TestPreferencesAPIProfileUnsealAndIdleGatewaySweep(t *testing.T) {
	mod, _, _ := newTestModule(t, false)
	r := chi.NewRouter()
	mod.Mount(r)

	// 1. GET/PUT /api/remote-access/preferences 正常读写与越界值规范化
	wGet := doJSON(t, r, http.MethodGet, "/remote-access/preferences", nil, nil)
	if wGet.Code != http.StatusOK {
		t.Fatalf("GET preferences = %d %s", wGet.Code, wGet.Body)
	}
	wPut := doJSON(t, r, http.MethodPut, "/remote-access/preferences", map[string]any{
		"terminal": map[string]any{
			"fontSize":        16,
			"lineHeight":      1.4,
			"theme":           "nord",
			"cursorStyle":     "bar",
			"copyOnSelect":    false,
			"rightClickPaste": true,
			"scrollback":      8000,
			"defaultTmux":     true,
		},
		"desktop": map[string]any{
			"quality":         "hd",
			"scaleMode":       "original",
			"soundEnabled":    false,
			"clipboardMode":   "auto",
			"defaultOpenMode": "native",
			"touchMode":       "trackpad",
		},
	}, nil)
	if wPut.Code != http.StatusOK {
		t.Fatalf("PUT preferences = %d %s", wPut.Code, wPut.Body)
	}
	saved, err := mod.st.GetPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if saved.Terminal.Theme != "nord" || saved.Terminal.FontSize != 16 || saved.Desktop.Quality != "hd" || saved.Desktop.ClipboardMode != "auto" {
		t.Fatalf("unexpected saved preferences: %+v", saved)
	}

	// 2. 凭据清除与封存解封 HTTP 流程
	dev, err := mod.st.SaveDevice(&domain.RemoteDevice{
		Identity: domain.DeviceIdentity{
			ControlURL: "https://controlplane.tailscale.com", NetworkID: "corp.ts.net", AccountScope: "u@corp",
			TargetKind: domain.TargetKindNode, TargetKey: "node-ubuntu",
		},
		Alias: "Lab",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := mod.st.SaveProfile(&domain.ConnectionProfile{
		DeviceID: dev.ID, Name: "SSH", Purpose: domain.PurposeTerminal, Protocol: domain.ProtocolSSH,
		Username: "ubuntu", Port: 22, AuthType: domain.AuthPassword, SaveCredential: true,
	}, &domain.ProfileSecret{CredentialType: "password", Password: "secret"}, 0, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.st.SealDeviceCredentials(dev.ID); err != nil {
		t.Fatal(err)
	}
	gotProf, _ := mod.st.GetProfile(prof.ID)
	if !gotProf.CredentialSealed {
		t.Fatal("expected profile sealed after host key change")
	}
	wUnseal := doJSON(t, r, http.MethodPost, "/remote-access/profiles/"+prof.ID+"/unseal", nil, nil)
	if wUnseal.Code != http.StatusOK {
		t.Fatalf("POST unseal = %d %s", wUnseal.Code, wUnseal.Body)
	}
	gotProf, _ = mod.st.GetProfile(prof.ID)
	if gotProf.CredentialSealed {
		t.Fatal("expected profile unsealed")
	}
	wClear := doJSON(t, r, http.MethodDelete, "/remote-access/profiles/"+prof.ID+"/credential", nil, nil)
	if wClear.Code != http.StatusOK {
		t.Fatalf("DELETE credential = %d %s", wClear.Code, wClear.Body)
	}
	sec, _, _ := mod.st.GetProfileSecret(prof.ID)
	if sec != nil && (!sec.Cleared || sec.Password != "") {
		t.Fatalf("expected secret cleared, got %+v", sec)
	}

	// 3. 空闲网关自动停止检查：无运行网关或本地服务受限时安全跳过，不 panic。
	mod.lastDesktopAt = time.Now().Add(-2 * time.Hour)
	_, _ = mod.st.SaveGateway(&domain.GatewayConfig{
		Name: "IdleTest", Kind: "docker", Addr: "127.0.0.1:49999", Managed: true, Enabled: true, IdleStopMinutes: 10,
	})
	mod.sweepIdleGateways(context.Background())
}

func TestBatch3SecurityAndLifecycleRegression(t *testing.T) {
	mod, _, _ := newTestModule(t, false)
	r := chi.NewRouter()
	mod.Mount(r)

	// 1. 客户端实例归属严格校验：缺失实例凭证或他人凭证不得访问会话/传输/删除接口。
	ownerHeaders := map[string]string{"X-RA-Client-Instance": "client-owner-instance-A"}
	otherHeaders := map[string]string{"X-RA-Client-Instance": "client-other-instance-B"}

	wPrep := doJSON(t, r, http.MethodPost, "/remote-access/connections/prepare", map[string]any{
		"device_id": func() string {
			wList := doJSON(t, r, http.MethodGet, "/remote-access/devices", nil, ownerHeaders)
			var resp struct {
				Devices []DeviceView `json:"devices"`
			}
			_ = json.Unmarshal(wList.Body.Bytes(), &resp)
			return resp.Devices[0].ID
		}(),
		"purpose":  domain.PurposeDesktop,
		"protocol": domain.ProtocolVNC,
	}, ownerHeaders)
	if wPrep.Code != http.StatusOK {
		t.Fatalf("prepare = %d %s", wPrep.Code, wPrep.Body)
	}
	var prepResp struct {
		PrepareID string `json:"prepare_id"`
		DeviceID  string `json:"device_id"`
	}
	_ = json.Unmarshal(wPrep.Body.Bytes(), &prepResp)

	// 不带实例凭证访问他人 prepare_id 必须返回 401。
	wNoInstCreate := doJSON(t, r, http.MethodPost, "/remote-access/sessions", map[string]any{
		"prepare_id": prepResp.PrepareID,
	}, nil)
	if wNoInstCreate.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 when creating session without matching client instance, got %d %s", wNoInstCreate.Code, wNoInstCreate.Body)
	}

	wSess := doJSON(t, r, http.MethodPost, "/remote-access/sessions", map[string]any{
		"prepare_id": prepResp.PrepareID,
		"password":   "vncpass",
	}, ownerHeaders)
	if wSess.Code != http.StatusCreated {
		t.Fatalf("create desktop session = %d %s", wSess.Code, wSess.Body)
	}
	var sess domain.RemoteSession
	_ = json.Unmarshal(wSess.Body.Bytes(), &sess)

	// 缺省头或他人头访问 GET / PATCH / DELETE 必须全部返回 401。
	if w := doJSON(t, r, http.MethodGet, "/remote-access/sessions/"+sess.ID, nil, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("GET session without client instance = %d, want 401", w.Code)
	}
	if w := doJSON(t, r, http.MethodPut, "/remote-access/sessions/"+sess.ID, map[string]any{"title": "hijack"}, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("PUT session without client instance = %d, want 401", w.Code)
	}
	if w := doJSON(t, r, http.MethodDelete, "/remote-access/sessions/"+sess.ID, nil, otherHeaders); w.Code != http.StatusUnauthorized {
		t.Fatalf("DELETE session by other client = %d, want 401", w.Code)
	}

	// 2. 封存档案不可被普通编辑静默解封，且创建会话时阻断自动凭据使用。
	prof, err := mod.st.SaveProfile(&domain.ConnectionProfile{
		DeviceID: prepResp.DeviceID, Name: "SealedSSH", Purpose: domain.PurposeTerminal,
		Protocol: domain.ProtocolTailscaleSSH, Username: "ubuntu", Port: 22, AuthType: domain.AuthTailscaleSSH,
	}, nil, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := mod.st.SealProfileCredential(prof.ID); err != nil {
		t.Fatal(err)
	}
	wEdit := doJSON(t, r, http.MethodPut, "/remote-access/profiles/"+prof.ID, map[string]any{
		"device_id":        prof.DeviceID,
		"name":             "RenamedOnly",
		"purpose":          prof.Purpose,
		"protocol":         prof.Protocol,
		"username":         prof.Username,
		"port":             prof.Port,
		"auth_type":        prof.AuthType,
		"expected_version": prof.Version,
	}, ownerHeaders)
	if wEdit.Code != http.StatusOK {
		t.Fatalf("PUT profile rename = %d %s", wEdit.Code, wEdit.Body)
	}
	afterEdit, _ := mod.st.GetProfile(prof.ID)
	if !afterEdit.CredentialSealed {
		t.Fatal("routine profile rename must NOT silently unseal credential_sealed")
	}

	// 3. EnforcePolicy 对位于当前授权路由（10.10.0.0/24）内的子网会话不得误杀，对越界子网（10.20.0.5）则立即撤权。
	subnetOK := &liveSession{
		Meta: domain.RemoteSession{
			ID: "sub-sess-ok", Purpose: domain.PurposeTerminal, Protocol: domain.ProtocolSSH, State: domain.SessionConnected,
		},
		TargetKind:       domain.TargetKindSubnet,
		TargetKey:        "10.10.0.5",
		TargetAddr:       "10.10.0.5",
		AuthorizedRoutes: []string{"10.10.0.0/24"},
		quotaKind:        domain.PurposeTerminal,
	}
	subnetRevoked := &liveSession{
		Meta: domain.RemoteSession{
			ID: "sub-sess-out", Purpose: domain.PurposeTerminal, Protocol: domain.ProtocolSSH, State: domain.SessionConnected,
		},
		TargetKind:       domain.TargetKindSubnet,
		TargetKey:        "10.20.0.5",
		TargetAddr:       "10.20.0.5",
		AuthorizedRoutes: []string{"10.20.0.0/24"},
		quotaKind:        domain.PurposeTerminal,
	}
	mod.sessions.mu.Lock()
	mod.sessions.sessions[subnetOK.Meta.ID] = subnetOK
	mod.sessions.sessions[subnetRevoked.Meta.ID] = subnetRevoked
	mod.sessions.usedTerminals += 2
	mod.sessions.mu.Unlock()
	pol, _ := mod.st.GetPolicy()
	mod.sessions.EnforcePolicy(pol)
	if !mod.sessions.IsActive(subnetOK.Meta.ID) {
		t.Fatal("EnforcePolicy falsely terminated an authorized subnet session")
	}
	if mod.sessions.IsActive(subnetRevoked.Meta.ID) {
		t.Fatal("EnforcePolicy should revoke subnet session no longer in live authorized routes")
	}
}

func TestBatch4APIsReorderConflictVersionAndDrive(t *testing.T) {
	mod, _, r := newTestModule(t, false)
	ownerHeaders := map[string]string{"X-RA-Client-Instance": "batch4-owner-instance-01"}
	otherHeaders := map[string]string{"X-RA-Client-Instance": "batch4-other-instance-02"}

	// 1. 409 VERSION_CONFLICT 响应包含 current_version
	d1, err := mod.st.SaveDevice(&domain.RemoteDevice{
		Identity: domain.DeviceIdentity{
			ControlURL: "https://controlplane.tailscale.com", NetworkID: "tailnet-demo", AccountScope: "alice@example.com",
			TargetKind: domain.TargetKindNode, TargetKey: "node-ubuntu-1",
		},
		Alias: "V1",
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	d1.Alias = "V2"
	d1, err = mod.st.SaveDevice(d1, d1.Version)
	if err != nil {
		t.Fatal(err)
	}
	wConf := doJSON(t, r, http.MethodPut, "/remote-access/devices/"+d1.ID, map[string]any{
		"alias":            "Stale",
		"expected_version": 1,
	}, ownerHeaders)
	if wConf.Code != http.StatusConflict {
		t.Fatalf("expected 409 conflict, got %d %s", wConf.Code, wConf.Body)
	}
	var confBody struct {
		Code           string `json:"code"`
		CurrentVersion int    `json:"current_version"`
	}
	_ = json.Unmarshal(wConf.Body.Bytes(), &confBody)
	if confBody.Code != "VERSION_CONFLICT" || confBody.CurrentVersion != d1.Version {
		t.Fatalf("expected VERSION_CONFLICT with current_version=%d, got %+v", d1.Version, confBody)
	}

	// 2. 批量排序 API
	g1, _ := mod.st.SaveGroup(&domain.DeviceGroup{Kind: "device", Name: "G1", SortOrder: 10}, 0)
	g2, _ := mod.st.SaveGroup(&domain.DeviceGroup{Kind: "device", Name: "G2", SortOrder: 20}, 0)
	wReorder := doJSON(t, r, http.MethodPost, "/remote-access/groups/reorder", map[string]any{
		"items": []map[string]any{
			{"id": g2.ID, "sort_order": 5},
			{"id": g1.ID, "sort_order": 15},
		},
	}, ownerHeaders)
	if wReorder.Code != http.StatusOK {
		t.Fatalf("POST groups/reorder = %d %s", wReorder.Code, wReorder.Body)
	}
	gotG2, _ := mod.st.GetGroup(g2.ID)
	if gotG2.SortOrder != 5 {
		t.Fatalf("expected g2 sort_order=5, got %d", gotG2.SortOrder)
	}

	// 3. GET /commands/{id} 支持读取未修改内置命令
	cmds, _ := mod.st.ListEffectiveCommands()
	if len(cmds) == 0 {
		t.Fatal("expected builtin commands")
	}
	wCmd := doJSON(t, r, http.MethodGet, "/remote-access/commands/"+cmds[0].ID, nil, ownerHeaders)
	if wCmd.Code != http.StatusOK {
		t.Fatalf("GET builtin command = %d %s", wCmd.Code, wCmd.Body)
	}

	// 4. RDP 隔离虚拟盘列表与跨客户端/只读拒绝
	driveDir := t.TempDir()
	driveSess := &liveSession{
		Meta: domain.RemoteSession{
			ID:           "rdp-drive-sess",
			Purpose:      domain.PurposeDesktop,
			Protocol:     domain.ProtocolRDP,
			State:        domain.SessionConnected,
			ClientDigest: hashToken("batch4-owner-instance-01"),
		},
		driveDir:  driveDir,
		quotaKind: domain.PurposeDesktop,
	}
	mod.sessions.mu.Lock()
	mod.sessions.sessions[driveSess.Meta.ID] = driveSess
	mod.sessions.mu.Unlock()

	if w := doJSON(t, r, http.MethodGet, "/remote-access/sessions/"+driveSess.Meta.ID+"/drive/list", nil, otherHeaders); w.Code != http.StatusUnauthorized {
		t.Fatalf("other client drive list = %d, want 401", w.Code)
	}
	if w := doJSON(t, r, http.MethodGet, "/remote-access/sessions/"+driveSess.Meta.ID+"/drive/list", nil, ownerHeaders); w.Code != http.StatusOK {
		t.Fatalf("owner drive list = %d %s", w.Code, w.Body)
	}
	driveSess.mu.Lock()
	driveSess.Meta.ReadOnly = true
	driveSess.mu.Unlock()
	if w := doJSON(t, r, http.MethodGet, "/remote-access/sessions/"+driveSess.Meta.ID+"/drive/list", nil, ownerHeaders); w.Code != http.StatusForbidden {
		t.Fatalf("readonly drive list = %d, want 403", w.Code)
	}
}
