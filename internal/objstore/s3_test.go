package objstore

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// AWS documentation example "GET Object" (sig-v4-header-based-auth).
func TestSignMatchesAWSExample(t *testing.T) {
	c, err := New(Config{Endpoint: "https://s3.amazonaws.com", Bucket: "examplebucket", Region: "us-east-1",
		AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY"})
	if err != nil {
		t.Fatal(err)
	}
	c.now = func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }
	req, _ := http.NewRequest(http.MethodGet, c.ObjectURL("test.txt"), nil)
	req.Header.Set("Range", "bytes=0-9")
	c.Sign(req, nil)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := req.Header.Get("Authorization"); got != want {
		t.Fatalf("got  %s\nwant %s", got, want)
	}
}

func TestURLs(t *testing.T) {
	c, _ := New(Config{Endpoint: "cos.ap-shanghai.myqcloud.com", Bucket: "img-125", AccessKey: "a", SecretKey: "b"})
	if u := c.ObjectURL("notes/2026/a b.png"); u != "https://img-125.cos.ap-shanghai.myqcloud.com/notes/2026/a%20b.png" {
		t.Fatal(u)
	}
	c, _ = New(Config{Endpoint: "https://acc.r2.cloudflarestorage.com", Bucket: "img", AccessKey: "a", SecretKey: "b", PathStyle: true, PublicBase: "img.example.com/"})
	if u := c.ObjectURL("x.png"); u != "https://acc.r2.cloudflarestorage.com/img/x.png" {
		t.Fatal(u)
	}
	if u := c.PublicURL("x.png"); u != "https://img.example.com/x.png" {
		t.Fatal(u)
	}
}

func TestPutAgainstServer(t *testing.T) {
	var got struct{ method, path, ctype, acl, body, auth string }
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got.method, got.path, got.ctype, got.acl, got.body, got.auth = r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.Header.Get("x-amz-acl"), string(b), r.Header.Get("Authorization")
		if strings.Contains(r.URL.Path, "deny") {
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `<Error><Code>AccessDenied</Code><Message>Access Denied</Message></Error>`)
		}
	}))
	defer srv.Close()
	c, _ := New(Config{Endpoint: srv.URL, Bucket: "b", AccessKey: "a", SecretKey: "s", PathStyle: true, PublicACL: true})
	if err := c.Put(context.Background(), "n/x.png", []byte("PNG"), "image/png"); err != nil {
		t.Fatal(err)
	}
	if got.method != "PUT" || got.path != "/b/n/x.png" || got.ctype != "image/png" || got.acl != "public-read" || got.body != "PNG" || !strings.Contains(got.auth, "SignedHeaders=cache-control;content-type;host;x-amz-acl;x-amz-content-sha256;x-amz-date") {
		t.Fatalf("%+v", got)
	}
	err := c.Put(context.Background(), "deny.png", []byte("x"), "image/png")
	if err == nil || !strings.Contains(err.Error(), "AccessDenied · Access Denied") {
		t.Fatalf("error should summarise S3 XML: %v", err)
	}
}
