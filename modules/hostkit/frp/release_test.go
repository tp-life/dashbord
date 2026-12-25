package frp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
)

func TestReleaseFetcher(t *testing.T) {
	body := []byte("fake-archive")
	sum := sha256.Sum256(body)
	good := hex.EncodeToString(sum[:])
	checksum := good
	var downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/latest":
			fmt.Fprint(w, `{"tag_name":"v0.65.0"}`)
		case "/v0.65.0/frp_sha256_checksums.txt":
			fmt.Fprintf(w, "%s  frp_0.65.0_linux_arm64.tar.gz\n%s  frp_0.65.0_linux_amd64.tar.gz\n", strings.Repeat("0", 64), checksum)
		case "/v0.65.0/frp_0.65.0_linux_amd64.tar.gz":
			downloads.Add(1)
			w.Write(body)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	f := &ReleaseFetcher{CacheDir: t.TempDir(), BaseURL: srv.URL, APIURL: srv.URL + "/latest"}
	ctx := context.Background()
	if v := f.Latest(ctx); v != "0.65.0" {
		t.Fatalf("latest %q", v)
	}
	emit := func(string) {}
	p, err := f.Fetch(ctx, "0.65.0", "linux", "amd64", emit)
	if err != nil || !p.Verified || p.SHA256 != good {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := f.Fetch(ctx, "0.65.0", "linux", "amd64", emit); err != nil || downloads.Load() != 1 {
		t.Fatalf("cache not reused: %v %d", err, downloads.Load())
	}
	// A tampered archive (checksum mismatch) is refused.
	checksum = strings.Repeat("a", 64)
	if _, err := f.Fetch(ctx, "0.65.0", "linux", "amd64", emit); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("mismatch accepted: %v", err)
	}
	if _, err := f.Fetch(ctx, "0.65.0", "linux", "mips", emit); err == nil {
		t.Fatal("bad arch accepted")
	}
}

func TestInstallScriptWithUploadedPackage(t *testing.T) {
	o := ServerOptions{Token: "tok-12345678", Version: "0.65.0"}
	if err := o.Normalize(); err != nil {
		t.Fatal(err)
	}
	s := WithUploadedPackage(o.RenderServerInstallScript(), "/tmp/dashbord-frp-x/frp.tar.gz", "0.65.0", strings.Repeat("b", 64))
	for _, want := range []string{"DASHBORD_PKG='/tmp/dashbord-frp-x/frp.tar.gz'", `sha256sum "$DASHBORD_PKG"`, "本机下载后上传"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q", want)
		}
	}
	for _, sc := range []string{s, o.RenderServerInstallScript()} {
		if out, err := exec.Command("bash", "-n", "-c", sc).CombinedOutput(); err != nil {
			t.Fatalf("syntax: %v %s", err, out)
		}
	}
	if LinuxArch("aarch64\n") != "arm64" || LinuxArch("riscv64") != "" {
		t.Fatal("arch map")
	}
}
