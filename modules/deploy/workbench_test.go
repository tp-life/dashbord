package deploy

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"encoding/pem"
	"github.com/tp-life/dashbord/modules/hostkit/model"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tp-life/dashbord/modules/deploy/deployer"
	"github.com/tp-life/dashbord/modules/deploy/deploytest"
	"github.com/tp-life/dashbord/pkg/workbench/crypto"

	"github.com/go-chi/chi/v5"
	"golang.org/x/crypto/ssh"
)

func TestSFTPPathAndDeleteProtection(t *testing.T) {
	p, err := ResolveSFTPPath("", "/home/ubuntu")
	if err != nil || p != "/home/ubuntu" {
		t.Fatalf("empty path -> home: got %q err=%v", p, err)
	}
	p, err = ResolveSFTPPath("~/app/../.ssh/config", "/home/ubuntu")
	if err != nil || p != "/home/ubuntu/.ssh/config" {
		t.Fatalf("tilde path: got %q err=%v", p, err)
	}
	if _, err := ResolveSFTPPath("/tmp/a\x00b", "/home/ubuntu"); err == nil {
		t.Fatalf("expected NUL byte in path to be rejected")
	}

	blocked := []string{"/", "~", "/home/ubuntu", "/home", "/etc", "/usr", "/var", "/root", "/Users", "/System"}
	for _, target := range blocked {
		if err := ValidateSFTPDeletePath(target, "/home/ubuntu"); err == nil {
			t.Errorf("expected ValidateSFTPDeletePath(%q) to fail, got nil", target)
		}
	}
	allowed := []string{"/home/ubuntu/app.log", "~/tmp/test", "/etc/caddy/conf.d/app.caddy", "/tmp/build.tar.gz"}
	for _, target := range allowed {
		if err := ValidateSFTPDeletePath(target, "/home/ubuntu"); err != nil {
			t.Errorf("expected ValidateSFTPDeletePath(%q) to succeed, got %v", target, err)
		}
	}
}

func TestIsLikelyBinary(t *testing.T) {
	if IsLikelyBinary([]byte("")) {
		t.Fatal("empty file should be text")
	}
	if IsLikelyBinary([]byte("# 配置\nserver_url: https://example.com\n\tport: 443\r\n")) {
		t.Fatal("UTF-8 YAML with Chinese should be text")
	}
	// Multi-byte UTF-8 spanning the 8192-byte sample cutoff
	bigUTF8 := append(bytes.Repeat([]byte("a"), 8191), []byte("中文字")...)
	if IsLikelyBinary(bigUTF8) {
		t.Fatal("valid UTF-8 split at 8KiB boundary should still be text")
	}
	if !IsLikelyBinary([]byte{0x7f, 'E', 'L', 'F', 0x02, 0x01, 0x01, 0x00}) {
		t.Fatal("ELF binary must be detected as binary")
	}
	if !IsLikelyBinary([]byte{0xff, 0xfe, 0xfd, 0xfc}) {
		t.Fatal("invalid UTF-8 bytes must be detected as binary")
	}
}

func TestSSHKeyDeriveAndMergeAuthorizedKeys(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "test-comment")
	if err != nil {
		t.Fatal(err)
	}
	pemBytes := pem.EncodeToMemory(block)

	pubLine, fp, err := DeriveAuthorizedKeyFromPrivateKey(string(pemBytes), "", "dashbord-main")
	if err != nil {
		t.Fatalf("derive failed: %v", err)
	}
	if !strings.HasPrefix(pubLine, "ssh-ed25519 ") || !strings.HasSuffix(pubLine, " dashbord-main") {
		t.Fatalf("unexpected pubLine: %q", pubLine)
	}
	if !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("unexpected fingerprint: %q", fp)
	}

	// Merge into empty file
	merged, added, _, err := MergeAuthorizedKeys("", pubLine)
	if err != nil || !added || !strings.Contains(merged, pubLine) {
		t.Fatalf("merge into empty failed: added=%v err=%v merged=%q", added, err, merged)
	}

	// Merge same key with different comment -> deduplicated
	sameKeyOtherComment := strings.TrimSuffix(pubLine, " dashbord-main") + " another-laptop"
	merged2, added2, _, err := MergeAuthorizedKeys(merged, sameKeyOtherComment)
	if err != nil || added2 {
		t.Fatalf("expected duplicate key with different comment to be skipped: added=%v err=%v", added2, err)
	}
	if merged2 != merged {
		t.Fatalf("expected unchanged authorized_keys on duplicate")
	}

	// Merge a second distinct key -> appended cleanly
	_, priv2, _ := ed25519.GenerateKey(rand.Reader)
	block2, _ := ssh.MarshalPrivateKey(priv2, "")
	pubLine2, _, err := DeriveAuthorizedKeyFromPrivateKey(string(pem.EncodeToMemory(block2)), "", "second")
	if err != nil {
		t.Fatal(err)
	}
	merged3, added3, _, err := MergeAuthorizedKeys(merged, pubLine2)
	if err != nil || !added3 {
		t.Fatalf("expected second distinct key to be added: added=%v err=%v", added3, err)
	}
	if !strings.Contains(merged3, pubLine) || !strings.Contains(merged3, pubLine2) {
		t.Fatalf("merged3 missing keys: %q", merged3)
	}

	// Invalid public key rejected
	if _, _, _, err := MergeAuthorizedKeys("", "not-a-valid-ssh-key"); err == nil {
		t.Fatal("expected invalid key to fail")
	}
}

func TestParseOpsSnapshotLinuxAndDarwin(t *testing.T) {
	linuxRaw := `===META===
OS=linux
UPTIME=up 3 days, 2 hours
LOAD=0.12 0.25 0.30
HAS_DOCKER=1
HAS_SYSTEMD=1
HAS_LAUNCHD=0
===PORTS===
tcp|0.0.0.0:443|users:(("caddy",pid=101,fd=7))
tcp|[::]:22|users:(("sshd",pid=55,fd=3))
===PROCS===
101 root 12.5 1.8 45000 /usr/bin/caddy run --config /etc/caddy/Caddyfile
===DOCKER===
abc123|nginx-web|nginx:alpine|running|Up 2 days|0.0.0.0:8080->80/tcp
===SERVICES===
● broken.service loaded failed failed Broken Service
caddy.service loaded active running Caddy Web Server
`
	snap := ParseOpsSnapshot(linuxRaw, true)
	if snap.Meta.OSFamily != "linux" || !snap.Meta.HasDocker || !snap.Meta.HasSystemd || !snap.Meta.SudoUsed {
		t.Fatalf("unexpected meta: %+v", snap.Meta)
	}
	if len(snap.Ports) != 2 || snap.Ports[0].Port != "22" || snap.Ports[0].Process != "sshd" || snap.Ports[1].Port != "443" {
		t.Fatalf("unexpected ports: %+v", snap.Ports)
	}
	if len(snap.Processes) != 1 || snap.Processes[0].PID != "101" || snap.Processes[0].CPU != 12.5 {
		t.Fatalf("unexpected procs: %+v", snap.Processes)
	}
	if len(snap.Containers) != 1 || snap.Containers[0].Name != "nginx-web" {
		t.Fatalf("unexpected containers: %+v", snap.Containers)
	}
	if len(snap.Services) != 2 || snap.Services[0].Name != "broken.service" || snap.Services[0].ActiveState != "failed" {
		t.Fatalf("expected failed service sorted first, got %+v", snap.Services)
	}
}

func TestWorkbenchHTTPEndpointsAndGuards(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := deploytest.OpenE(t, filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	srv := NewServer(st, &deployer.Engine{Store: st, ArtifactsDir: filepath.Join(dir, "artifacts")})
	r := chi.NewRouter()
	r.Route("/api", srv.Mount)

	doReq := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	host, err := st.CreateHost(model.HostInput{Name: "node1", Host: "10.0.0.9", Port: 22, Username: "root", AuthType: "password", Password: "pw"})
	if err != nil {
		t.Fatal(err)
	}

	// 1. GET/PUT /api/settings/host-actions
	rec := doReq(http.MethodGet, "/api/settings/host-actions", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET host-actions: %d %s", rec.Code, rec.Body.String())
	}
	rec = doReq(http.MethodPut, "/api/settings/host-actions", `{"extensions":{"frps":"show","tailscale":"hide"},"pinned_builtin":["workbench.sftp"]}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT host-actions: %d %s", rec.Code, rec.Body.String())
	}
	var settings model.HostActionsSettings
	if err := json.Unmarshal(rec.Body.Bytes(), &settings); err != nil {
		t.Fatal(err)
	}
	if !settings.EffectiveExtensions["frps"] || settings.EffectiveExtensions["tailscale"] {
		t.Fatalf("unexpected effective extensions: %+v", settings.EffectiveExtensions)
	}

	// 2. GET cached components
	rec = doReq(http.MethodGet, "/api/hosts/"+host.ID+"/components?cached=1", "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"headscale"`) {
		t.Fatalf("GET cached components: %d %s", rec.Code, rec.Body.String())
	}

	// 3. Uninstall without confirm=true must be rejected
	rec = doReq(http.MethodPost, "/api/hosts/"+host.ID+"/components/headscale/control", `{"action":"uninstall","confirm":false}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unconfirmed uninstall, got %d", rec.Code)
	}

	// 4. Reboot without confirm=true must be rejected
	rec = doReq(http.MethodPost, "/api/hosts/"+host.ID+"/ops/action", `{"action":"reboot","confirm":false}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unconfirmed reboot, got %d", rec.Code)
	}

	// 5. Ops service & logs path traversal / injection targets rejected
	rec = doReq(http.MethodPost, "/api/hosts/"+host.ID+"/ops/service", `{"kind":"systemd","name":"nginx; rm -rf /","action":"restart"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for unsafe service name, got %d", rec.Code)
	}
	rec = doReq(http.MethodGet, "/api/hosts/"+host.ID+"/ops/logs?kind=launchd&target=com.dashbord.../../../etc/passwd", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for launchd log traversal target, got %d", rec.Code)
	}

	// 6. PATCH /api/init-scripts/{id}/quick (including partial PATCH preserving pinned_to_host_menu)
	scripts, err := st.ListInitScripts()
	if err != nil || len(scripts) == 0 {
		t.Fatalf("expected seeded init scripts")
	}
	rec = doReq(http.MethodPatch, "/api/init-scripts/"+scripts[0].ID+"/quick", `{"pinned_to_host_menu":true,"exec_mode":"terminal"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PATCH quick script: %d %s", rec.Code, rec.Body.String())
	}
	var patched model.InitScript
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if !patched.PinnedToHostMenu || patched.ExecMode != "terminal" {
		t.Fatalf("unexpected patched script: %+v", patched)
	}
	// Partial PATCH without pinned_to_host_menu must keep pinned_to_host_menu=true
	rec = doReq(http.MethodPatch, "/api/init-scripts/"+scripts[0].ID+"/quick", `{"exec_mode":"task"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("partial PATCH quick script: %d %s", rec.Code, rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &patched)
	if !patched.PinnedToHostMenu || patched.ExecMode != "task" {
		t.Fatalf("partial PATCH unexpectedly reset pinned state: %+v", patched)
	}
}
