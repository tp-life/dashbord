package tailscale

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"dashbord/internal/connector"
	"dashbord/modules/hostkit/cmdkit"
)

type fakeRunner struct {
	mu    sync.Mutex
	calls []cmdkit.Cmd
	resp  map[string]string // first arg(s) joined by space -> stdout
	err   map[string]error
}

func (f *fakeRunner) key(c cmdkit.Cmd) string { return strings.Join(c.Args, " ") }

func (f *fakeRunner) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	for k, e := range f.err {
		if strings.HasPrefix(f.key(c), k) {
			return nil, e
		}
	}
	for k, v := range f.resp {
		if strings.HasPrefix(f.key(c), k) {
			return []byte(v), nil
		}
	}
	return nil, nil
}
func (f *fakeRunner) Stream(context.Context, cmdkit.Cmd) (io.ReadCloser, error) { return nil, nil }
func (f *fakeRunner) LookPath(string) bool                                      { return true }

const statusJSON = `# Warning: not stable
{"Version":"1.104.7","BackendState":"Running","TailscaleIPs":["100.64.0.2"],"MagicDNSSuffix":"tailnet.example",
 "CurrentTailnet":{"Name":"tailnet.example"},
 "Self":{"ID":"s","HostName":"me","DNSName":"me.tailnet.example.","Online":true,"TailscaleIPs":["100.64.0.2"]},
 "Peer":{"k1":{"ID":"a","HostName":"zeta","Online":false},"k2":{"ID":"b","HostName":"alpha","Online":true,"ExitNodeOption":true,"CurAddr":"1.2.3.4:41641"}}}`

const prefsJSON = `{"ControlURL":"https://hs.example.com","OperatorUser":"nobody-else","WantRunning":true,"RouteAll":true,"CorpDNS":true,
 "AdvertiseRoutes":["10.0.0.0/24","0.0.0.0/0","::/0"]}`

func newTest(t *testing.T, privilege string) (*Integration, *fakeRunner, http.Handler) {
	f := &fakeRunner{resp: map[string]string{"status": statusJSON, "debug prefs": prefsJSON, "version": "1.104.7\n  commit"}, err: map[string]error{}}
	in := New(nil, f)
	in.Configure(connector.Config{Enabled: true, Settings: map[string]string{"privilege": privilege, "login_servers": "https://a.example.com"}})
	r := chi.NewRouter()
	in.Mount(r)
	return in, f, r
}

func call(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
	return w
}

func TestStatusParsesAndSorts(t *testing.T) {
	_, _, h := newTest(t, privOperator)
	w := call(h, "GET", "/status", "")
	if w.Code != 200 {
		t.Fatalf("status: %d %s", w.Code, w.Body)
	}
	var st Status
	_ = json.Unmarshal(w.Body.Bytes(), &st)
	if st.BackendState != "Running" || st.Self.DNSName != "me.tailnet.example" || len(st.Peers) != 2 || st.Peers[0].HostName != "alpha" || !st.Peers[0].Direct {
		t.Fatalf("status = %+v", st)
	}
	if !st.Prefs.AdvertiseExitNode || len(st.Prefs.AdvertiseRoutes) != 1 || st.Prefs.ControlURL != "https://hs.example.com" {
		t.Fatalf("prefs = %+v", st.Prefs)
	}
	if len(st.LoginServers) != 1 {
		t.Fatalf("login servers = %v", st.LoginServers)
	}
}

func TestSetBuildsArgvAndValidates(t *testing.T) {
	_, f, h := newTest(t, privSudo)
	w := call(h, "POST", "/set", `{"exit_node":"alpha","accept_routes":false,"advertise_routes":["10.1.0.5/24"]}`)
	if w.Code != 200 {
		t.Fatalf("set: %d %s", w.Code, w.Body)
	}
	last := f.calls[len(f.calls)-1]
	if got := strings.Join(last.Args, " "); got != "set --exit-node=alpha --accept-routes=false --advertise-routes=10.1.0.0/24" || !last.Sudo {
		t.Fatalf("argv = %q sudo=%v", got, last.Sudo)
	}
	for _, body := range []string{`{"exit_node":"a; rm -rf /"}`, `{"advertise_routes":["0.0.0.0/0"]}`, `{"hostname":"bad_name!"}`, `{}`} {
		if w := call(h, "POST", "/set", body); w.Code != http.StatusBadRequest {
			t.Fatalf("%s should be rejected, got %d %s", body, w.Code, w.Body)
		}
	}
}

func TestAccessDeniedHint(t *testing.T) {
	_, f, h := newTest(t, privOperator)
	f.err["down"] = errors.New("tailscale: exit status 1: Access denied: prefs write access denied")
	w := call(h, "POST", "/down", "")
	if w.Code != http.StatusBadGateway || !strings.Contains(w.Body.String(), "operator") {
		t.Fatalf("expected operator hint: %d %s", w.Code, w.Body)
	}
	if f.calls[len(f.calls)-1].Sudo {
		t.Fatal("operator mode must not use sudo")
	}
}

func TestLoginWithAuthKeyUsesFile(t *testing.T) {
	_, f, h := newTest(t, privOperator)
	w := call(h, "POST", "/login", `{"login_server":"https://hs.example.com","auth_key":"hskey-auth-abcdefgh","hostname":"laptop"}`)
	if w.Code != 200 {
		t.Fatalf("login: %d %s", w.Code, w.Body)
	}
	got := strings.Join(f.calls[len(f.calls)-1].Args, " ")
	if strings.Contains(got, "hskey-auth-abcdefgh") || !strings.Contains(got, "--auth-key=file:") || !strings.Contains(got, "--login-server=https://hs.example.com") {
		t.Fatalf("auth key must be passed via file: %s", got)
	}
	if w := call(h, "POST", "/login", `{"auth_key":"bad key with spaces"}`); w.Code != http.StatusBadRequest {
		t.Fatalf("bad key accepted: %d", w.Code)
	}
}

func TestCheck(t *testing.T) {
	in, f, _ := newTest(t, privOperator)
	st := in.Check(context.Background(), in.config())
	if st.State != connector.StateOK || st.Version != "1.104.7" {
		t.Fatalf("check = %+v", st)
	}
	f.err["version"] = errors.New("not found")
	if st := in.Check(context.Background(), in.config()); st.State != connector.StateError {
		t.Fatalf("check should fail: %+v", st)
	}
}

func TestHeadscaleRegisterCommand(t *testing.T) {
	cases := map[string]string{
		"https://hs.example.com/register/AbCdEf123456":         "AbCdEf123456",
		"https://hs.example.com:8443/register/nodekey:abc123/": "nodekey:abc123",
		"https://login.tailscale.com/a/abcdef123":              "",
		"https://hs.example.com/register/bad key":              "",
		"": "",
	}
	for in, want := range cases {
		if got := headscaleRegisterKey(in); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
	if got := registerCommand("K123456", "alice"); got != "headscale nodes register --key K123456 --user alice" {
		t.Fatal(got)
	}
	if got := registerCommand("K123456", "a b"); !strings.HasSuffix(got, "--user <用户名>") {
		t.Fatal(got)
	}
}

type hsExec struct {
	users string
	calls []string
	regOK func(user string) bool
}

func (e *hsExec) Where() string { return "hs" }
func (e *hsExec) Run(_ context.Context, c cmdkit.Cmd) ([]byte, error) {
	line := strings.Join(c.Args, " ")
	e.calls = append(e.calls, line)
	switch {
	case strings.HasPrefix(line, "users list"):
		return []byte(e.users), nil
	case strings.HasPrefix(line, "users create"):
		e.users = `[{"id":"7","name":"bob"}]`
		return nil, nil
	case strings.HasPrefix(line, "nodes register"):
		if e.regOK(c.Args[len(c.Args)-1]) {
			return []byte("Node registered"), nil
		}
		return nil, errors.New("invalid user")
	}
	return nil, nil
}

func TestApproveNode(t *testing.T) {
	ctx := context.Background()
	// --user takes the numeric ID on this version: falls back after the name fails.
	e := &hsExec{users: "2025-01-01 WRN something\n" + `[{"id":3,"name":"alice"}]`, regOK: func(u string) bool { return u == "3" }}
	if _, err := approveNode(ctx, e, "KEY123", "alice", false); err != nil {
		t.Fatalf("approve: %v %v", err, e.calls)
	}
	// Missing user without create → errUserMissing; with create → created then registered.
	e = &hsExec{users: `[]`, regOK: func(u string) bool { return u == "bob" }}
	if _, err := approveNode(ctx, e, "KEY123", "bob", false); !errors.Is(err, errUserMissing) {
		t.Fatalf("want missing, got %v", err)
	}
	msg, err := approveNode(ctx, e, "KEY123", "bob", true)
	if err != nil || !strings.Contains(msg, "创建") {
		t.Fatalf("create: %q %v %v", msg, err, e.calls)
	}
}

func TestStatusCacheSWRAvoidsRepeatedCLI(t *testing.T) {
	in, f, h := newTest(t, privOperator)
	if w := call(h, "GET", "/status", ""); w.Code != 200 {
		t.Fatalf("first status: %d", w.Code)
	}
	callsAfterFirst := len(f.calls)
	if callsAfterFirst == 0 {
		t.Fatal("expected CLI calls on cold status")
	}

	// Second call within fresh TTL must hit cache without spawning CLI again.
	if w := call(h, "GET", "/status", ""); w.Code != 200 {
		t.Fatalf("cached status: %d", w.Code)
	}
	if len(f.calls) != callsAfterFirst {
		t.Fatalf("expected cache hit without extra CLI calls, got %d -> %d", callsAfterFirst, len(f.calls))
	}

	// Invalidate forces a fresh CLI read.
	in.invalidateCache()
	if w := call(h, "GET", "/status", ""); w.Code != 200 {
		t.Fatalf("post-invalidate status: %d", w.Code)
	}
	if len(f.calls) <= callsAfterFirst {
		t.Fatalf("expected fresh CLI call after invalidateCache")
	}
	_ = time.Second
}
