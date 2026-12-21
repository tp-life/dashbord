package proxyd

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/tp-life/dashbord/modules/hostkit/cmdkit"
)

func TestParseUnitShowAndExecStart(t *testing.T) {
	u := parseUnitShow(`LoadState=loaded
ActiveState=active
ExecStart={ path=/home/tp/Work/proxyd/bin/proxyd ; argv[]=/home/tp/Work/proxyd/bin/proxyd serve -c /root/.config/proxyd/config.yaml ; ignore_errors=no ; start_time=[n/a] }
`)
	if !u.Loaded || !u.Active || u.Binary != "/home/tp/Work/proxyd/bin/proxyd" || u.ConfigPath != "/root/.config/proxyd/config.yaml" {
		t.Fatalf("unit = %+v", u)
	}
	if u := parseUnitShow("LoadState=not-found\nActiveState=inactive\nExecStart=\n"); u.Loaded || u.Active {
		t.Fatalf("missing unit = %+v", u)
	}
	if _, cfg := parseExecStart(`{ argv[]=/bin/proxyd serve --config=/etc/p.yaml ; }`); cfg != "/etc/p.yaml" {
		t.Fatalf("cfg = %q", cfg)
	}
}

func TestParseConfigKeys(t *testing.T) {
	got := parseConfigKeys(`# comment
api-listen: 0.0.0.0:19091     # 监听
api-secret: "s3cr#et"
remote:
  api-secret: nested
mode: rule
`, "api-listen", "api-secret")
	if got["api-listen"] != "0.0.0.0:19091" || got["api-secret"] != "s3cr#et" {
		t.Fatalf("keys = %v", got)
	}
	if apiURL(got["api-listen"]) != "http://127.0.0.1:19091" || apiURL("") != "http://127.0.0.1:19091" || apiURL("[::1]:9") != "http://[::1]:9" {
		t.Fatal("apiURL")
	}
}

// fakeRunner records commands; files "installed" via `install SRC DEST` are captured by DEST.
type fakeRunner struct {
	mu      sync.Mutex
	cmds    []string
	files   map[string]string
	unit    string
	cfgPath string
	config  string
	plist   string // JSON returned by `plutil -convert json` (macOS); "" = no LaunchDaemon
	running bool   // `launchctl print` reports state = running
}

func (f *fakeRunner) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := c.Name + " " + strings.Join(c.Args, " ")
	if c.Sudo {
		line = "sudo " + line
	}
	f.cmds = append(f.cmds, line)
	switch {
	case c.Name == "systemctl" && len(c.Args) > 0 && c.Args[0] == "show":
		return []byte(f.unit), nil
	case c.Name == "plutil":
		if f.plist == "" {
			return nil, fmt.Errorf("exit status 1")
		}
		return []byte(f.plist), nil
	case c.Name == "launchctl" && len(c.Args) > 0 && c.Args[0] == "print":
		if f.plist == "" {
			return nil, fmt.Errorf("exit status 113")
		}
		if f.running {
			return []byte("state = running\n"), nil
		}
		return []byte("state = not running\n"), nil
	case strings.HasSuffix(c.Name, "proxyd") && len(c.Args) == 1 && c.Args[0] == "version":
		return []byte("proxyd v9.9.9 — test"), nil
	case c.Name == "test":
		if c.Args[len(c.Args)-1] == f.cfgPath && f.config != "" {
			return nil, nil
		}
		return nil, fmt.Errorf("exit status 1")
	case c.Name == "cat":
		if v, ok := f.files[c.Args[0]]; ok {
			return []byte(v), nil
		}
		return []byte(f.config), nil
	case c.Name == "install":
		src, dest := c.Args[len(c.Args)-2], c.Args[len(c.Args)-1]
		b, _ := os.ReadFile(src)
		f.files[dest] = string(b)
	}
	return nil, nil
}
func (f *fakeRunner) Stream(context.Context, cmdkit.Cmd) (io.ReadCloser, error) { return nil, nil }
func (f *fakeRunner) LookPath(string) bool                                      { return true }

func fakeRelease(t *testing.T, apiSrv *httptest.Server, corrupt bool, goos ...string) *httptest.Server {
	target := "linux"
	if len(goos) > 0 {
		target = goos[0]
	}
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("#!/bin/true\n")
	_ = tw.WriteHeader(&tar.Header{Name: "proxyd_9.9.9_" + target + "_" + runtime.GOARCH + "/proxyd", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	_, _ = tw.Write(body)
	_ = tw.Close()
	_ = gz.Close()
	archive := buf.Bytes()
	sum := sha256.Sum256(archive)
	hexsum := hex.EncodeToString(sum[:])
	if corrupt {
		hexsum = strings.Repeat("0", 64)
	}
	name := "proxyd_9.9.9_" + target + "_" + runtime.GOARCH + ".tar.gz"
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprintf(w, `{"tag_name":"v9.9.9","assets":[{"name":%q,"browser_download_url":"%s/a"},{"name":"SHA256SUMS","browser_download_url":"%s/sums"}]}`, name, srv.URL, srv.URL)
		case "/a":
			_, _ = w.Write(archive)
		case "/sums":
			fmt.Fprintf(w, "%s  %s\n", hexsum, name)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestInstallDownloadsRegistersAndReadsExistingConfig(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("linux amd64/arm64 only")
	}
	f := &fakeProxyd{meta: true}
	api := httptest.NewServer(f.handler())
	defer api.Close()
	listen := strings.TrimPrefix(api.URL, "http://")
	rel := fakeRelease(t, api, false)

	old := lookupBinary
	lookupBinary = func() string { return "" }
	defer func() { lookupBinary = old }()

	fr := &fakeRunner{files: map[string]string{}, unit: "LoadState=not-found\nActiveState=inactive\n", cfgPath: defaultConfigPath,
		config: "api-listen: " + listen + "\napi-secret: secret\n"}
	p := New()
	p.Local, p.ReleaseAPI, p.GOOS = fr, rel.URL+"/latest", "linux"
	var logs []string
	res, err := p.Install(context.Background(), func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) })
	if err != nil {
		t.Fatalf("install: %v\n%s", err, strings.Join(logs, "\n"))
	}
	if res.Settings["url"] != api.URL || res.Secrets["password"] != "secret" {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(fr.files[unitPath], "ExecStart="+installBinPath+" serve -c "+defaultConfigPath) {
		t.Fatalf("unit = %q", fr.files[unitPath])
	}
	if _, ok := fr.files[installBinPath]; !ok {
		t.Fatal("binary not installed")
	}
	if _, ok := fr.files[defaultConfigPath]; ok {
		t.Fatal("existing config must be kept")
	}
	all := strings.Join(fr.cmds, "\n")
	for _, want := range []string{"sudo systemctl daemon-reload", "sudo systemctl enable --now proxyd.service", "sudo cat " + defaultConfigPath} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in\n%s", want, all)
		}
	}
}

func TestInstallRejectsBadChecksum(t *testing.T) {
	if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") {
		t.Skip("linux amd64/arm64 only")
	}
	rel := fakeRelease(t, nil, true)
	old := lookupBinary
	lookupBinary = func() string { return "" }
	defer func() { lookupBinary = old }()
	fr := &fakeRunner{files: map[string]string{}, unit: "LoadState=not-found\n"}
	p := New()
	p.Local, p.ReleaseAPI = fr, rel.URL+"/latest"
	_, err := p.Install(context.Background(), func(string, ...any) {})
	if err == nil || !strings.Contains(err.Error(), "SHA256") {
		t.Fatalf("err = %v", err)
	}
	if _, ok := fr.files[installBinPath]; ok {
		t.Fatal("unverified binary must not be installed")
	}
}

func TestInstallAdoptsExistingService(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("linux only")
	}
	f := &fakeProxyd{meta: true}
	api := httptest.NewServer(f.handler())
	defer api.Close()
	fr := &fakeRunner{files: map[string]string{}, cfgPath: "/etc/px.yaml",
		unit:   "LoadState=loaded\nActiveState=inactive\nExecStart={ path=/opt/proxyd ; argv[]=/opt/proxyd serve -c /etc/px.yaml ; }\n",
		config: "api-listen: " + strings.TrimPrefix(api.URL, "http://") + "\napi-secret: 'secret'\n"}
	p := New()
	p.Local = fr
	if info := p.Detect(context.Background()); info.Action != "adopt" || !info.Installed || info.Version != "v9.9.9" {
		t.Fatalf("detect = %+v", info)
	}
	res, err := p.Install(context.Background(), func(string, ...any) {})
	if err != nil || res.Secrets["password"] != "secret" {
		t.Fatalf("adopt: %+v %v", res, err)
	}
	all := strings.Join(fr.cmds, "\n")
	if !strings.Contains(all, "sudo systemctl start proxyd.service") || !strings.Contains(all, "sudo cat /etc/px.yaml") || len(fr.files) != 0 {
		t.Fatalf("adopt must only start and read:\n%s\nfiles=%v", all, fr.files)
	}
}

func TestInstallOnMacRegistersLaunchDaemon(t *testing.T) {
	if runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64" {
		t.Skip("amd64/arm64 only")
	}
	f := &fakeProxyd{meta: true}
	api := httptest.NewServer(f.handler())
	defer api.Close()
	rel := fakeRelease(t, api, false, "darwin")
	old := lookupBinary
	lookupBinary = func() string { return "" }
	defer func() { lookupBinary = old }()

	fr := &fakeRunner{files: map[string]string{}, cfgPath: darwinConfigPath,
		config: "api-listen: " + strings.TrimPrefix(api.URL, "http://") + "\napi-secret: secret\n"}
	p := New()
	p.Local, p.ReleaseAPI, p.GOOS = fr, rel.URL+"/latest", "darwin"
	if info := p.Detect(context.Background()); !info.Supported || info.Action != "install" {
		t.Fatalf("detect = %+v", info)
	}
	var logs []string
	if _, err := p.Install(context.Background(), func(format string, a ...any) { logs = append(logs, fmt.Sprintf(format, a...)) }); err != nil {
		t.Fatalf("install: %v\n%s", err, strings.Join(logs, "\n"))
	}
	pl := fr.files[plistFor(launchdLabel)]
	for _, want := range []string{"<string>" + installBinPath + "</string><string>serve</string><string>-c</string><string>" + darwinConfigPath + "</string>", "<string>" + launchdLabel + "</string>"} {
		if !strings.Contains(pl, want) {
			t.Fatalf("plist missing %q:\n%s", want, pl)
		}
	}
	all := strings.Join(fr.cmds, "\n")
	for _, want := range []string{"sudo launchctl bootstrap system " + plistFor(launchdLabel), "sudo launchctl kickstart -k system/" + launchdLabel, "sudo cat " + darwinConfigPath} {
		if !strings.Contains(all, want) {
			t.Fatalf("missing %q in\n%s", want, all)
		}
	}
	if strings.Contains(all, "systemctl") || strings.Contains(all, "install -D") {
		t.Fatalf("linux-only commands used on macOS:\n%s", all)
	}
	if refs := p.Spec().Services; len(refs) != 1 || refs[0].Kind != "launchd" || refs[0].Ref != launchdLabel {
		t.Fatalf("service refs = %+v", refs)
	}
}

func TestInstallOnMacAdoptsExistingDaemon(t *testing.T) {
	f := &fakeProxyd{meta: true}
	api := httptest.NewServer(f.handler())
	defer api.Close()
	fr := &fakeRunner{files: map[string]string{}, cfgPath: "/etc/px.yaml",
		plist:  `{"Label":"com.dashbord.proxyd","ProgramArguments":["/opt/homebrew/bin/proxyd","serve","-c","/etc/px.yaml"]}`,
		config: "api-listen: " + strings.TrimPrefix(api.URL, "http://") + "\napi-secret: secret\n"}
	p := New()
	p.Local, p.GOOS = fr, "darwin"
	if info := p.Detect(context.Background()); info.Action != "adopt" || info.Running {
		t.Fatalf("detect = %+v", info)
	}
	if _, err := p.Install(context.Background(), func(string, ...any) {}); err != nil {
		t.Fatalf("adopt: %v", err)
	}
	all := strings.Join(fr.cmds, "\n")
	if !strings.Contains(all, "sudo launchctl kickstart system/"+launchdLabel) || !strings.Contains(all, "sudo cat /etc/px.yaml") || len(fr.files) != 0 {
		t.Fatalf("adopt must only start and read:\n%s\nfiles=%v", all, fr.files)
	}
}

func TestMacPrefersProxydLabelAndFallsBackToLegacy(t *testing.T) {
	old := plistExists
	defer func() { plistExists = old }()

	on := map[string]bool{}
	plistExists = func(p string) bool { return on[p] }
	p := New()
	p.GOOS = "darwin"
	ref := func() string { return p.Spec().Services[0].Ref }

	if got := ref(); got != launchdLabel {
		t.Fatalf("no plist: ref = %s, want %s", got, launchdLabel)
	}
	on[plistFor(legacyLaunchdLabel)] = true
	if got := ref(); got != legacyLaunchdLabel {
		t.Fatalf("legacy only: ref = %s, want %s", got, legacyLaunchdLabel)
	}
	on[plistFor(launchdLabel)] = true
	if got := ref(); got != launchdLabel {
		t.Fatalf("both: ref = %s, want %s", got, launchdLabel)
	}
}
