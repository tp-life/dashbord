package notes

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"html"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/store"
)

type apiClient struct {
	t *testing.T
	h http.Handler
}

func (c apiClient) do(method, path, token, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		req.Header.Set(unlockHeader, token)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestLockedNoteLifecycle(t *testing.T) {
	m, st, h := newTestModule(t)
	c := apiClient{t, h}
	n, _ := st.CreateNote(store.Note{Title: "密", Content: "银行卡 PIN 1234"})
	base := "/api/notes/" + n.ID

	if code, _ := c.do("POST", base+"/lock", "", `{"password":"12"}`); code != 400 {
		t.Fatalf("short password must fail: %d", code)
	}
	code, out := c.do("POST", base+"/lock", "", `{"password":"s3cret"}`)
	if code != 200 {
		t.Fatalf("lock: %d %v", code, out)
	}
	tok := out["token"].(string)

	// Nothing readable is left in the database row.
	raw, _ := st.GetNote(n.ID)
	l, _ := st.GetNoteLock(n.ID)
	if raw.Content != "" || l == nil || len(l.Sealed) == 0 || strings.Contains(string(l.Sealed), "PIN") {
		t.Fatalf("content must be sealed: %q %v", raw.Content, l)
	}
	if list, _ := st.ListNotes("PIN"); len(list) != 0 {
		t.Fatal("search must not see sealed content")
	}

	if _, out := c.do("GET", base, "", ""); out["content"] != "" || out["locked"] != true {
		t.Fatalf("locked note without session: %v", out)
	}
	if _, out := c.do("GET", base, tok, ""); out["content"] != "银行卡 PIN 1234" {
		t.Fatalf("with session: %v", out)
	}
	if code, _ := c.do("PUT", base, "", `{"content":"x"}`); code != http.StatusLocked {
		t.Fatalf("write without session must be 423, got %d", code)
	}
	if code, _ := c.do("PUT", base, tok, `{"content":"新内容 PIN 5678"}`); code != 200 {
		t.Fatal(code)
	}
	if _, out := c.do("GET", base, tok, ""); out["content"] != "新内容 PIN 5678" {
		t.Fatalf("sealed update: %v", out)
	}
	if code, _ := c.do("PUT", base, "", `{"title":"改名"}`); code != 200 {
		t.Fatal("metadata changes need no password")
	}
	if code, _ := c.do("GET", base+"/render", "", ""); code != http.StatusLocked {
		t.Fatal("render must need a session")
	}

	// Change password: old sessions end, old password stops working.
	if code, _ := c.do("POST", base+"/password", "", `{"password":"bad","new_password":"n3w-pass"}`); code != 400 {
		t.Fatal("wrong current password must fail")
	}
	code, out = c.do("POST", base+"/password", "", `{"password":"s3cret","new_password":"n3w-pass"}`)
	if code != 200 {
		t.Fatal(code, out)
	}
	if code, _ := c.do("POST", base+"/touch", tok, ""); code != http.StatusLocked {
		t.Fatal("old session must end after password change")
	}
	tok = out["token"].(string)
	if code, _ := c.do("POST", base+"/unlock", "", `{"password":"s3cret"}`); code != 400 {
		t.Fatal("old password must fail")
	}

	// Remove the password: plain again.
	if code, _ := c.do("POST", base+"/lock/remove", "", `{"password":"n3w-pass"}`); code != 200 {
		t.Fatal(code)
	}
	got, _ := st.GetNote(n.ID)
	if got.Locked || got.Content != "新内容 PIN 5678" {
		t.Fatalf("%+v", got)
	}
	_ = m
}

func TestUnlockThrottle(t *testing.T) {
	_, st, h := newTestModule(t)
	c := apiClient{t, h}
	n, _ := st.CreateNote(store.Note{Title: "x", Content: "y"})
	c.do("POST", "/api/notes/"+n.ID+"/lock", "", `{"password":"right-one"}`)
	for i := 0; i < 5; i++ {
		c.do("POST", "/api/notes/"+n.ID+"/unlock", "", `{"password":"wrong"}`)
	}
	_, out := c.do("POST", "/api/notes/"+n.ID+"/unlock", "", `{"password":"right-one"}`)
	if !strings.Contains(out["error"].(string), "次数过多") {
		t.Fatalf("expected throttle, got %v", out)
	}
}

var attrRe = regexp.MustCompile(`data-(salt|iter|nonce|data|check)="([^"]*)"`)

func TestPublishLockedNote(t *testing.T) {
	m, st, h := newTestModule(t)
	c := apiClient{t, h}
	code, up := upload(t, h, probePNG)
	if code != 200 {
		t.Fatal(code)
	}
	n, _ := st.CreateNote(store.Note{Title: "机密", Content: "# 标题\n\n口令是 hunter2\n\n![a](" + up["url"] + ")\n"})
	_, out := c.do("POST", "/api/notes/"+n.ID+"/lock", "", `{"password":"pw-1234"}`)
	tok := out["token"].(string)
	host, _ := st.CreateHost(store.HostInput{Name: "h", Host: "10.0.0.1", Port: 22, Username: "u", AuthType: "password", Password: "p"})
	files := map[string]string{}
	m.dial = func(ctx context.Context, h *store.Host) (remoteWriter, error) {
		return fakeWriter{mu: &sync.Mutex{}, files: files}, nil
	}
	st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: host.ID, RemotePath: "/srv/a.md", Format: "md"})
	st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: host.ID, RemotePath: "/srv/a.html", Format: "html"})

	if code, _ := c.do("POST", "/api/notes/"+n.ID+"/publish", "", ""); code != http.StatusLocked {
		t.Fatal("publishing a locked note needs a session")
	}
	code, out = c.do("POST", "/api/notes/"+n.ID+"/publish", tok, "")
	if code != 200 {
		t.Fatal(code, out)
	}
	res := out["results"].([]any)
	if r0 := res[0].(map[string]any); r0["ok"] == true || !strings.Contains(r0["error"].(string), "只能发布为网页") {
		t.Fatalf("md target must be refused: %v", r0)
	}
	if _, ok := files["/srv/a.md"]; ok {
		t.Fatal("plaintext markdown must not be written")
	}
	page := files["/srv/a.html"]
	if page == "" || strings.Contains(page, "hunter2") || strings.Contains(page, "assets/") || !strings.Contains(page, `id="unlock"`) {
		t.Fatalf("sealed page leaks or is missing:\n%.600s", page)
	}

	// The browser fallback (pure JS) must decrypt what Go sealed.
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not installed")
	}
	attrs := map[string]string{}
	for _, m := range attrRe.FindAllStringSubmatch(page, -1) {
		attrs[m[1]] = html.UnescapeString(m[2])
	}
	dir := t.TempDir()
	js, _ := filepath.Abs("unlock.js")
	script := `const f=require(process.argv[2]);const a=JSON.parse(process.argv[3]);const b=s=>Uint8Array.from(Buffer.from(s,'base64'));
const d={salt:b(a.salt),iter:+a.iter,nonce:b(a.nonce),data:b(a.data),check:a.check};
const bad=f.fallback(d,new TextEncoder().encode('nope'));const ok=f.fallback(d,new TextEncoder().encode(process.argv[4]));
process.stdout.write(JSON.stringify({bad:bad===null,html:ok?Buffer.from(ok).toString('utf8'):null}))`
	os.WriteFile(filepath.Join(dir, "t.js"), []byte(script), 0o600)
	aj, _ := json.Marshal(attrs)
	outb, err := exec.Command(node, filepath.Join(dir, "t.js"), js, string(aj), "pw-1234").Output()
	if err != nil {
		t.Fatal(err)
	}
	var r struct {
		Bad  bool    `json:"bad"`
		HTML *string `json:"html"`
	}
	json.Unmarshal(outb, &r)
	if !r.Bad || r.HTML == nil || !strings.Contains(*r.HTML, "口令是 hunter2") || !strings.Contains(*r.HTML, "data:image/png;base64,"+base64.StdEncoding.EncodeToString(probePNG)[:20]) {
		t.Fatalf("js fallback: %s", outb)
	}
}
