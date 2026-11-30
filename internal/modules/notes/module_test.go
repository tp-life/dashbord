package notes

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dashbord/internal/crypto"
	"dashbord/internal/store"
)

type fakeWriter struct {
	mu    *sync.Mutex
	files map[string]string
	fail  bool
}

func (f fakeWriter) WriteFile(ctx context.Context, p string, data []byte, mode uint32) (string, error) {
	if f.fail {
		return p, errors.New("permission denied")
	}
	f.mu.Lock()
	f.files[p] = string(data)
	f.mu.Unlock()
	return p, nil
}
func (f fakeWriter) Close() error { return nil }

func TestResolvePath(t *testing.T) {
	cases := map[[2]string]string{
		{"~/notes/", "周报 2026/11"}:   "~/notes/周报 2026-11.md",
		{"~", ""}:                    "~/note.md",
		{"/srv/www/a.md", "x"}:       "/srv/www/a.md",
		{"/srv/www//b/../c.md", "x"}: "/srv/www/c.md",
	}
	for in, want := range cases {
		if got := ResolvePath(in[0], in[1], "md"); got != want {
			t.Errorf("ResolvePath(%q,%q)=%q want %q", in[0], in[1], got, want)
		}
	}
}

func TestPublish(t *testing.T) {
	dir := t.TempDir()
	cipher, _ := crypto.LoadOrCreate(filepath.Join(dir, "k"))
	st, err := store.Open(filepath.Join(dir, "db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	good, _ := st.CreateHost(store.HostInput{Name: "good", Host: "10.0.0.1", Port: 22, Username: "u", AuthType: "password", Password: "p"})
	bad, _ := st.CreateHost(store.HostInput{Name: "bad", Host: "10.0.0.2", Port: 22, Username: "u", AuthType: "password", Password: "p"})

	files := map[string]string{}
	mu := &sync.Mutex{}
	m := New(st, t.TempDir())
	m.dial = func(ctx context.Context, h *store.Host) (remoteWriter, error) {
		return fakeWriter{mu: mu, files: files, fail: h.ID == bad.ID}, nil
	}
	n, _ := st.CreateNote(store.Note{Title: "Hello", Content: "# Hi\n\n<script>alert(1)</script>\n\n| a | b |\n|---|---|\n| 1 | 2 |"})
	if _, err := m.Publish(context.Background(), n.ID, nil); err == nil {
		t.Fatal("publishing without targets must fail")
	}
	t1, err := st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: good.ID, RemotePath: "~/notes/", Format: "md"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: good.ID, RemotePath: "/srv/www/hello.html", Format: "html"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.AddNoteTarget(store.NotePublishTarget{NoteID: n.ID, HostID: bad.ID, RemotePath: "/root/x.md", Format: "md"}); err != nil {
		t.Fatal(err)
	}
	res, err := m.Publish(context.Background(), n.ID, nil)
	if err != nil || len(res) != 3 {
		t.Fatalf("publish: %v %+v", err, res)
	}
	if !strings.HasPrefix(files["~/notes/Hello.md"], "# Hi") {
		t.Fatalf("md not written: %v", files)
	}
	html := files["/srv/www/hello.html"]
	if !strings.Contains(html, "<table>") || strings.Contains(html, "<script>") {
		t.Fatalf("html must render tables and drop raw html: %s", html)
	}
	fails, _ := st.FailedNoteTargets()
	if len(fails) != 1 || fails[0].HostName != "bad" {
		t.Fatalf("failure not recorded: %+v", fails)
	}
	// publishing one target only
	res, _ = m.Publish(context.Background(), n.ID, []string{t1.ID})
	if len(res) != 1 || !res[0].OK {
		t.Fatalf("single target publish: %+v", res)
	}
}
