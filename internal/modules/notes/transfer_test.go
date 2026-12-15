package notes

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dashbord/internal/store"
)

type upFile struct{ path, data string }

func makeZip(t *testing.T, files ...upFile) string {
	t.Helper()
	var b bytes.Buffer
	zw := zip.NewWriter(&b)
	for _, f := range files {
		w, err := zw.Create(f.path)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(w, f.data)
	}
	_ = zw.Close()
	return b.String()
}

func postImport(t *testing.T, h http.Handler, parent string, files ...upFile) (int, importResult) {
	t.Helper()
	var b bytes.Buffer
	mw := multipart.NewWriter(&b)
	_ = mw.WriteField("parent_id", parent)
	for _, f := range files {
		w, _ := mw.CreateFormFile("files", filepath.Base(f.path))
		_, _ = io.WriteString(w, f.data)
		_ = mw.WriteField("paths", f.path)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, "/api/notes/import", &b)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var res importResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	return rec.Code, res
}

func getURL(h http.Handler, method, u string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, u, nil))
	return rec
}

func byTitle(t *testing.T, st *store.Store) map[string]store.Note {
	t.Helper()
	l, err := st.ListNotesForExport()
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]store.Note{}
	for _, n := range l {
		out[n.Title] = n
	}
	return out
}

func TestExportImportRoundTrip(t *testing.T) {
	m, h := transferModule(t)
	img, err := m.storeImage(t.Context(), probePNG)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := m.st.CreateNote(store.Note{Title: "甲/乙 (1)", Icon: "🚀", Tags: []string{"工作"}})
	b, _ := m.st.CreateNote(store.Note{Title: "子页", ParentID: a.ID, Content: "![图](" + img + ")\n\n回到 [父页](#notes/" + a.ID + ")\n"})
	c, _ := m.st.CreateNote(store.Note{Title: "子页", ParentID: a.ID})
	lockedNote, _ := m.st.CreateNote(store.Note{Title: "机密", Content: "不能泄露"})
	body := "见 [子页](#notes/" + b.ID + ")、[机密](#notes/" + lockedNote.ID + ")\n\n```\n[x](子页.md)\n```\n"
	_, _ = m.st.UpdateNote(a.ID, store.NotePatch{Content: &body})
	if _, err := m.st.MoveNote(c.ID, a.ID, b.ID); err != nil {
		t.Fatal(err)
	}
	if err := m.LockNoteForTest(lockedNote.ID, "pw123456"); err != nil {
		t.Fatal(err)
	}

	rec := getURL(h, http.MethodGet, "/api/notes/export")
	if rec.Code != 200 {
		t.Fatal(rec.Code, rec.Body.String())
	}
	data := rec.Body.String()
	zr, err := zip.NewReader(strings.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		rc, _ := f.Open()
		txt, _ := io.ReadAll(rc)
		if strings.Contains(string(txt), "不能泄露") || strings.HasPrefix(f.Name, "机密") {
			t.Fatalf("locked note exported in %s", f.Name)
		}
		if f.Name == exportReadme && !strings.Contains(string(txt), "- 机密") {
			t.Fatalf("readme does not list the locked note: %s", txt)
		}
	}

	m2, h2 := transferModule(t)
	code, res := postImport(t, h2, "", upFile{"x.zip", data})
	if code != 200 || res.Created != 3 || res.Attachments != 1 || res.SkippedTotal != 0 {
		t.Fatalf("import = %d %+v", code, res)
	}
	l, _ := m2.st.ListNotesForExport()
	var na store.Note
	var subs []store.Note
	for _, n := range l {
		if n.Title == a.Title {
			na = n
		} else {
			subs = append(subs, n)
		}
	}
	if len(subs) != 2 || subs[0].ParentID != na.ID || subs[1].ParentID != na.ID || na.Icon != "🚀" || !reflect.DeepEqual(na.Tags, []string{"工作"}) ||
		!na.CreatedAt.Equal(a.CreatedAt.Truncate(time.Second)) {
		t.Fatalf("a = %+v\nsubs = %+v", na, subs)
	}
	withImg, empty := subs[0], subs[1]
	if withImg.Content == "" {
		withImg, empty = empty, withImg
	}
	if empty.SortOrder >= withImg.SortOrder {
		t.Fatal("order lost")
	}
	if withImg.Content != strings.ReplaceAll(b.Content, a.ID, na.ID) {
		t.Fatalf("sub = %q", withImg.Content)
	}
	if want := "见 [子页](#notes/" + withImg.ID + ")、机密\n\n```\n[x](子页.md)\n```\n"; na.Content != want {
		t.Fatalf("content = %q, want %q", na.Content, want)
	}
	if got, err := m2.readAsset(strings.TrimPrefix(img, localAssetPrefix)); err != nil || !bytes.Equal(got, probePNG) {
		t.Fatal("attachment lost", err)
	}
	// Only one page with its sub-pages: links leaving the export become text.
	if rec := getURL(h, http.MethodGet, "/api/notes/export?root="+b.ID); rec.Code != 200 {
		t.Fatal(rec.Code)
	} else if zr, _ := zip.NewReader(bytes.NewReader(rec.Body.Bytes()), int64(rec.Body.Len())); len(zr.File) != 3 {
		t.Fatalf("%d files", len(zr.File))
	}
	if rec := getURL(h, http.MethodGet, "/api/notes/export?root="+lockedNote.ID); rec.Code != 400 {
		t.Fatal("exported a locked note", rec.Code)
	}
}

func TestImportFolder(t *testing.T) {
	m, h := transferModule(t)
	parent, _ := m.st.CreateNote(store.Note{Title: "上级"})
	code, res := postImport(t, h, parent.ID,
		upFile{"库/首页.md", "\xef\xbb\xbf---\r\ntags: [a, b]\r\nauthor: 某人\r\n---\r\n# 首页\r\n\r\n[[笔记 一|别名]] ![[图.png|300]] [外](https://x.y) ![空](没有.png)\r\n"},
		upFile{"库/深/笔记 一.md", "[回](../首页.md#x) <img src=\"../%E5%9B%BE.png\" alt=\"a\"> `[[首页]]`"},
		upFile{"库/图.png", string(probePNG)},
		upFile{"库/没用.txt", "x"},
		upFile{"库/坏.md", "\xff\xfe\x00\x01"},
		upFile{"库/.obsidian/app.json", "{}"},
	)
	if code != 200 || res.Created != 4 || res.Attachments != 1 || res.SkippedTotal != 3 {
		t.Fatalf("import = %d %+v", code, res)
	}
	ns := byTitle(t, m.st)
	if ns["库"].ParentID != parent.ID || ns["深"].ParentID != ns["库"].ID || ns["笔记 一"].ParentID != ns["深"].ID {
		t.Fatalf("tree = %+v", ns)
	}
	img := localAssetPrefix + assetName(probePNG, "png")
	if want := "```yaml\nauthor: 某人\n```\n\n[别名](#notes/" + ns["笔记 一"].ID + ") ![图.png](" + img + ") [外](https://x.y) ![空](没有.png)\n"; ns["首页"].Content != want {
		t.Fatalf("content = %q\nwant %q", ns["首页"].Content, want)
	}
	if got := ns["笔记 一"].Content; !strings.HasPrefix(got, "[回](#notes/"+ns["首页"].ID+") <img src=\""+img+"\" alt=\"a\">") {
		t.Fatalf("content = %q", got)
	}
}

func TestImportRefusesBadInput(t *testing.T) {
	m, h := transferModule(t)
	for _, f := range []upFile{
		{"x.zip", makeZip(t, upFile{"../外面.md", "x"})},
		{"x.zip", makeZip(t, upFile{"/etc/x.md", "x"})},
		{"x.zip", makeZip(t, upFile{"C:\\x.md", "x"})},
		{"x.zip", "不是 zip"},
		{"x.zip", makeZip(t, upFile{"a.txt", "x"})},
		{"../x.md", "x"},
	} {
		if code, _ := postImport(t, h, "", f); code != 400 {
			t.Fatalf("%q accepted: %d", f.path, code)
		}
	}
	// A zip with more entries than allowed, and one that unpacks to too much.
	many := make([]upFile, maxImportFiles+1)
	for i := range many {
		many[i] = upFile{"a" + strings.Repeat("b", i%7) + time.Duration(i).String() + ".md", ""}
	}
	if code, _ := postImport(t, h, "", upFile{"x.zip", makeZip(t, many...)}); code != 400 {
		t.Fatal("too many files accepted")
	}
	if code, res := postImport(t, h, "", upFile{"x.zip", makeZip(t, upFile{"大.md", strings.Repeat("a", maxImportMD+1)}, upFile{"小.md", "x"})}); code != 200 || res.Created != 1 || res.SkippedTotal != 1 {
		t.Fatalf("oversized page: %d %+v", code, res)
	}
	lockedNote, _ := m.st.CreateNote(store.Note{Title: "机密"})
	_ = m.LockNoteForTest(lockedNote.ID, "pw123456")
	if code, _ := postImport(t, h, lockedNote.ID, upFile{"a.md", "x"}); code != 400 {
		t.Fatal("imported plain text under a locked page")
	}
}

func TestAssetCleanup(t *testing.T) {
	m, h := transferModule(t)
	add := func(text string) string {
		t.Helper()
		a, err := m.storeAttachment(t.Context(), []byte(text), text+".txt", "", "")
		if err != nil {
			t.Fatal(err)
		}
		name := strings.TrimPrefix(a.URL, localAssetPrefix)
		old := time.Now().Add(-48 * time.Hour)
		_ = os.Chtimes(filepath.Join(m.assetsDir, name), old, old)
		return name
	}
	scan := func() (rep cleanupReport) {
		t.Helper()
		rec := getURL(h, http.MethodGet, "/api/notes/assets-cleanup")
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &rep)
		return rep
	}
	inNote, inRev, inTrash, inLocked, inTodo, unused := add("note"), add("rev"), add("trash"), add("locked"), add("todo"), add("unused")
	fresh, _ := m.storeAttachment(t.Context(), []byte("fresh"), "f.txt", "", "")
	_, _ = m.st.CreateNote(store.Note{Title: "引用", Content: localAssetPrefix + inNote})
	rev, _ := m.st.CreateNote(store.Note{Title: "历史"})
	if _, _, err := m.st.SaveNoteRevision(rev.ID, "历史", "", "旧 "+localAssetPrefix+inRev, nil, "manual", "x"); err != nil {
		t.Fatal(err)
	}
	tr, _ := m.st.CreateNote(store.Note{Title: "删除", Content: localAssetPrefix + inTrash})
	_, _, _ = m.st.TrashNote(tr.ID, "x")
	if _, err := m.st.CreateScheduleTodo(store.ScheduleTodo{Title: "待办", Description: "![](" + localAssetPrefix + inTodo + ")"}); err != nil {
		t.Fatal(err)
	}
	lk, _ := m.st.CreateNote(store.Note{Title: "机密", Content: localAssetPrefix + inLocked})
	// Locked by an older version: its attachments were never recorded.
	if err := m.LockNoteForTest(lk.ID, "pw123456"); err != nil {
		t.Fatal(err)
	}
	if rep := scan(); len(rep.Blocked) != 1 || rep.Blocked[0].ID != lk.ID {
		t.Fatalf("blocked = %+v", rep.Blocked)
	}
	if rec := getURL(h, http.MethodPost, "/api/notes/assets-cleanup"); rec.Code != 409 {
		t.Fatal("cleaned up with an unknown locked note", rec.Code)
	}
	if code, _ := (apiClient{t, h}).do("POST", "/api/notes/"+lk.ID+"/unlock", "", `{"password":"pw123456"}`); code != 200 {
		t.Fatal("unlock", code)
	}
	rep := scan()
	if len(rep.Blocked) != 0 || len(rep.Unused) != 1 || rep.Unused[0].Name != unused || rep.Total != 7 {
		t.Fatalf("report = %+v", rep)
	}
	if rec := getURL(h, http.MethodPost, "/api/notes/assets-cleanup"); rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	for _, n := range []string{inNote, inRev, inTrash, inLocked, inTodo, strings.TrimPrefix(fresh.URL, localAssetPrefix)} {
		if _, err := os.Stat(filepath.Join(m.assetsDir, n)); err != nil {
			t.Fatalf("%s was removed", n)
		}
	}
	if len(scan().Quarantined) != 1 {
		t.Fatal("not quarantined")
	}
	// Opening it brings it back; it then counts as recent.
	if rec := getURL(h, http.MethodGet, localAssetPrefix+unused); rec.Code != 200 || rec.Body.String() != "unused" {
		t.Fatal("not restored on access", rec.Code)
	}
	if rep := scan(); len(rep.Quarantined) != 0 || len(rep.Unused) != 0 {
		t.Fatalf("report = %+v", rep)
	}
	// Expiry deletes what is still unused and keeps what is referenced again.
	again := add("again")
	_ = os.MkdirAll(m.quarantineDir(), 0o700)
	for _, n := range []string{unused, again} {
		old := time.Now().Add(-48 * time.Hour)
		_ = os.Chtimes(filepath.Join(m.assetsDir, n), old, old)
		if !m.quarantine(n, time.Now()) {
			t.Fatal("quarantine")
		}
	}
	_, _ = m.st.CreateNote(store.Note{Title: "又引用", Content: localAssetPrefix + again})
	m.expireQuarantine(time.Now().Add(29 * 24 * time.Hour))
	if len(scan().Quarantined) != 2 {
		t.Fatal("expired too early")
	}
	m.expireQuarantine(time.Now().Add(31 * 24 * time.Hour))
	if _, err := os.Stat(filepath.Join(m.assetsDir, again)); err != nil || len(scan().Quarantined) != 0 {
		t.Fatal("referenced file deleted on expiry", err)
	}
}

func transferModule(t *testing.T) (*Module, http.Handler) {
	m, _, h := newTestModule(t)
	return m, h
}
