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

func (c apiClient) doHeaders(method, path string, headers map[string]string, body string) (int, map[string]any) {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	c.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func TestLockedParentCascadesToChildrenAndSubtreeLifecycle(t *testing.T) {
	m, st, h := newTestModule(t)
	c := apiClient{t, h}

	root, _ := st.CreateNote(store.Note{Title: "主笔记", Content: "主秘密 root-secret"})
	child, _ := st.CreateNote(store.Note{ParentID: root.ID, Title: "子笔记", Content: "子秘密 child-secret"})
	grand, _ := st.CreateNote(store.Note{ParentID: child.ID, Title: "孙笔记", Content: "孙秘密 grand-secret"})
	indep, _ := st.CreateNote(store.Note{ParentID: root.ID, Title: "独立加密子笔记", Content: "独立秘密 indep-secret"})

	// Pre-lock indep with its own password before locking root.
	if code, out := c.do("POST", "/api/notes/"+indep.ID+"/lock", "", `{"password":"indep-pass"}`); code != 200 {
		t.Fatalf("pre-lock indep: %d %v", code, out)
	}

	// 1. Lock root -> child and grand must also be encrypted; indep keeps its own password.
	code, out := c.do("POST", "/api/notes/"+root.ID+"/lock", "", `{"password":"parent-pass"}`)
	if code != 200 {
		t.Fatalf("lock root: %d %v", code, out)
	}
	tok := out["token"].(string)

	for _, id := range []string{root.ID, child.ID, grand.ID, indep.ID} {
		raw, _ := st.GetNote(id)
		if !raw.Locked || raw.Content != "" {
			t.Fatalf("note %s must be locked with empty plaintext in DB: %+v", id, raw)
		}
	}
	if list, _ := st.ListNotes("child-secret"); len(list) != 0 {
		t.Fatal("search must not find encrypted child content")
	}
	if list, _ := st.ListNotes("grand-secret"); len(list) != 0 {
		t.Fatal("search must not find encrypted grandchild content")
	}

	// Without token, child & grand are NOT publicly accessible.
	if _, got := c.do("GET", "/api/notes/"+child.ID, "", ""); got["locked"] != true || got["content"] != "" {
		t.Fatalf("child without token must be locked: %v", got)
	}
	if _, got := c.do("GET", "/api/notes/"+grand.ID, "", ""); got["locked"] != true || got["content"] != "" {
		t.Fatalf("grand without token must be locked: %v", got)
	}

	// With parent's unlock token, child & grand open seamlessly; indep does not.
	if _, got := c.do("GET", "/api/notes/"+child.ID, tok, ""); got["content"] != "子秘密 child-secret" || got["unlocked"] != true {
		t.Fatalf("child with parent token: %v", got)
	}
	if _, got := c.do("GET", "/api/notes/"+grand.ID, tok, ""); got["content"] != "孙秘密 grand-secret" || got["unlocked"] != true {
		t.Fatalf("grand with parent token: %v", got)
	}
	if _, got := c.do("GET", "/api/notes/"+indep.ID, tok, ""); got["content"] != "" {
		t.Fatalf("independent child must not unlock with parent token: %v", got)
	}

	// 2. Creating a new child under a locked parent requires unlock token and inherits encryption.
	if code, _ := c.do("POST", "/api/notes", "", `{"parent_id":"`+root.ID+`","title":"新子页","content":"new-child-secret"}`); code != http.StatusLocked {
		t.Fatalf("create child without parent token must be 423, got %d", code)
	}
	if _, err := m.CreateFromMarkdown(root.ID, "RSS导入", "body"); err == nil {
		t.Fatal("CreateFromMarkdown under locked parent must be refused")
	}
	code, created := c.do("POST", "/api/notes", tok, `{"parent_id":"`+root.ID+`","title":"新子页","content":"new-child-secret"}`)
	if code != 200 || created["locked"] != true || created["unlocked"] != true || created["content"] != "new-child-secret" {
		t.Fatalf("create child with parent token: %d %v", code, created)
	}
	newChildID := created["id"].(string)
	if raw, _ := st.GetNote(newChildID); !raw.Locked || raw.Content != "" {
		t.Fatalf("newly created child must be stored encrypted: %+v", raw)
	}
	if _, got := c.do("GET", "/api/notes/"+newChildID, "", ""); got["content"] != "" || got["locked"] != true {
		t.Fatalf("newly created child without token must stay locked: %v", got)
	}
	if _, got := c.do("GET", "/api/notes/"+newChildID, tok, ""); got["content"] != "new-child-secret" {
		t.Fatalf("newly created child with parent token must be readable: %v", got)
	}

	// 3. Moving an unlocked subtree under a locked parent requires parent's unlock token and seals it.
	outside, _ := st.CreateNote(store.Note{Title: "外部笔记", Content: "outside-secret"})
	outsideSub, _ := st.CreateNote(store.Note{ParentID: outside.ID, Title: "外部子笔记", Content: "outside-sub-secret"})
	if code, _ := c.do("PUT", "/api/notes/"+outside.ID, "", `{"parent_id":"`+root.ID+`"}`); code != http.StatusLocked {
		t.Fatalf("move unlocked note under locked parent without token must be 423, got %d", code)
	}
	code, moved := c.doHeaders("PUT", "/api/notes/"+outside.ID, map[string]string{parentUnlockHeader: tok}, `{"parent_id":"`+root.ID+`"}`)
	if code != 200 || moved["locked"] != true {
		t.Fatalf("move unlocked note with parent token: %d %v", code, moved)
	}
	for _, id := range []string{outside.ID, outsideSub.ID} {
		if raw, _ := st.GetNote(id); !raw.Locked || raw.Content != "" {
			t.Fatalf("moved note %s must be encrypted in DB: %+v", id, raw)
		}
	}

	// 4. Relocking invalidates access for root and all children at once.
	if code, _ := c.do("POST", "/api/notes/"+root.ID+"/relock", tok, ""); code != 200 {
		t.Fatalf("relock: %d", code)
	}
	if _, got := c.do("GET", "/api/notes/"+child.ID, tok, ""); got["content"] != "" {
		t.Fatalf("child must be locked again after relock: %v", got)
	}

	// 5. Auto-heal: a legacy unencrypted child inserted directly in DB gets encrypted on next parent unlock.
	legacyChild, _ := st.CreateNote(store.Note{ParentID: root.ID, Title: "旧未加密子页", Content: "legacy-secret"})
	code, out = c.do("POST", "/api/notes/"+root.ID+"/unlock", "", `{"password":"parent-pass"}`)
	if code != 200 {
		t.Fatalf("unlock root: %d %v", code, out)
	}
	tok = out["token"].(string)
	if raw, _ := st.GetNote(legacyChild.ID); !raw.Locked || raw.Content != "" {
		t.Fatalf("legacy unencrypted child must be auto-sealed on parent unlock: %+v", raw)
	}
	if _, got := c.do("GET", "/api/notes/"+legacyChild.ID, tok, ""); got["content"] != "legacy-secret" {
		t.Fatalf("healed child should be readable with parent token: %v", got)
	}
	// Child can also be unlocked directly with the same password in a fresh tab.
	if code, got := c.do("POST", "/api/notes/"+child.ID+"/unlock", "", `{"password":"parent-pass"}`); code != 200 || got["note"].(map[string]any)["content"] != "子秘密 child-secret" {
		t.Fatalf("direct child unlock: %d %v", code, got)
	}

	// 6. Changing password on root cascades to children sharing the password, while indep keeps its own.
	code, out = c.do("POST", "/api/notes/"+root.ID+"/password", "", `{"password":"parent-pass","new_password":"new-parent-pass"}`)
	if code != 200 {
		t.Fatalf("change password: %d %v", code, out)
	}
	if code, _ := c.do("POST", "/api/notes/"+child.ID+"/unlock", "", `{"password":"parent-pass"}`); code != 400 {
		t.Fatalf("old password must no longer unlock child: %d", code)
	}
	if code, _ := c.do("POST", "/api/notes/"+child.ID+"/unlock", "", `{"password":"new-parent-pass"}`); code != 200 {
		t.Fatalf("new password must unlock child: %d", code)
	}
	if code, _ := c.do("POST", "/api/notes/"+indep.ID+"/unlock", "", `{"password":"indep-pass"}`); code != 200 {
		t.Fatalf("independent child must still use its own password: %d", code)
	}

	// 7. Removing lock on a child while parent is locked is refused; removing lock on parent decrypts matching subtree.
	if code, _ := c.do("POST", "/api/notes/"+child.ID+"/lock/remove", "", `{"password":"new-parent-pass"}`); code != 400 {
		t.Fatalf("removing lock on child under locked parent must be refused, got %d", code)
	}
	if code, out := c.do("POST", "/api/notes/"+root.ID+"/lock/remove", "", `{"password":"new-parent-pass"}`); code != 200 {
		t.Fatalf("remove lock on root: %d %v", code, out)
	}
	for id, want := range map[string]string{
		root.ID:        "主秘密 root-secret",
		child.ID:       "子秘密 child-secret",
		grand.ID:       "孙秘密 grand-secret",
		newChildID:     "new-child-secret",
		outside.ID:     "outside-secret",
		outsideSub.ID:  "outside-sub-secret",
		legacyChild.ID: "legacy-secret",
	} {
		got, _ := st.GetNote(id)
		if got.Locked || got.Content != want {
			t.Fatalf("note %s after parent unlock remove: got locked=%v content=%q want=%q", id, got.Locked, got.Content, want)
		}
	}
	if got, _ := st.GetNote(indep.ID); !got.Locked || got.Content != "" {
		t.Fatalf("independent child must remain locked after parent remove: %+v", got)
	}
}

func TestLockedNoteConflictCopyWithLockAADAndLegacyFallback(t *testing.T) {
	_, st, h := newTestModule(t)
	c := apiClient{t, h}

	parent, _ := st.CreateNote(store.Note{Title: "每日复盘", Content: "复盘目录"})
	child, _ := st.CreateNote(store.Note{ParentID: parent.ID, Title: "20261202", Content: "原始 1202 内容"})
	if code, out := c.do("POST", "/api/notes/"+parent.ID+"/lock", "", `{"password":"my-secret"}`); code != 200 {
		t.Fatalf("lock parent: %d %v", code, out)
	}
	origRow, err := st.GetNoteForSync(child.ID)
	if err != nil || origRow.LockIter == 0 {
		t.Fatalf("expected locked child row: %v %+v", err, origRow)
	}

	// 1. Modern conflict copy carrying explicit LockAAD = origRow.ID.
	copyWithAAD := "copy-with-aad-1"
	if err := st.SyncUpsertNote(store.NoteSyncRow{
		ID: copyWithAAD, ParentID: parent.ID, Title: "20261202 (冲突副本)",
		LockIter: origRow.LockIter, LockSalt: origRow.LockSalt, LockData: origRow.LockData, LockAAD: child.ID,
	}); err != nil {
		t.Fatal(err)
	}
	// Wrong password must still fail.
	if code, _ := c.do("POST", "/api/notes/"+copyWithAAD+"/unlock", "", `{"password":"wrong-pass"}`); code != 400 {
		t.Fatalf("wrong password on conflict copy must fail, got %d", code)
	}
	// Correct password must unlock and decrypt the original ciphertext!
	code, out := c.do("POST", "/api/notes/"+copyWithAAD+"/unlock", "", `{"password":"my-secret"}`)
	if code != 200 || out["note"].(map[string]any)["content"] != "原始 1202 内容" {
		t.Fatalf("unlock conflict copy with LockAAD failed: %d %v", code, out)
	}
	tok := out["token"].(string)
	// Editing the conflict copy re-seals under copyWithAAD and clears lock_aad.
	if code, out := c.do("PUT", "/api/notes/"+copyWithAAD, tok, `{"content":"已合并的新内容"}`); code != 200 {
		t.Fatalf("update unlocked conflict copy failed: %d %v", code, out)
	}
	if l, _ := st.GetNoteLock(copyWithAAD); l == nil || l.AADID != "" {
		t.Fatalf("expected lock_aad cleared after re-seal, got %+v", l)
	}
	if code, out := c.do("POST", "/api/notes/"+copyWithAAD+"/unlock", "", `{"password":"my-secret"}`); code != 200 || out["note"].(map[string]any)["content"] != "已合并的新内容" {
		t.Fatalf("re-unlock after edit failed: %d %v", code, out)
	}

	// 2. Legacy conflict copy created BEFORE lock_aad existed (LockAAD == "", sync_conflicts row present).
	legacyWithConflict := "legacy-copy-with-conflict"
	if err := st.SyncUpsertNote(store.NoteSyncRow{
		ID: legacyWithConflict, ParentID: parent.ID, Title: "20261202 (旧冲突副本A)",
		LockIter: origRow.LockIter, LockSalt: origRow.LockSalt, LockData: origRow.LockData,
	}); err != nil {
		t.Fatal(err)
	}
	_ = st.AddSyncConflict(store.SyncConflict{
		ID: "c1", Module: store.SyncModNotes, EntityType: "note", EntityID: child.ID, CopyID: legacyWithConflict, Summary: "conflict",
	})
	code, out = c.do("POST", "/api/notes/"+legacyWithConflict+"/unlock", "", `{"password":"my-secret"}`)
	if code != 200 || out["note"].(map[string]any)["content"] != "原始 1202 内容" {
		t.Fatalf("legacy conflict copy unlock via sync_conflicts failed: %d %v", code, out)
	}
	if l, _ := st.GetNoteLock(legacyWithConflict); l == nil || l.AADID != child.ID {
		t.Fatalf("expected legacy conflict copy lock_aad healed to %s, got %+v", child.ID, l)
	}

	// 3. Legacy conflict copy synced to another Mac WITHOUT a sync_conflicts row (recovers via same salt+iter).
	legacyNoConflict := "legacy-copy-no-conflict"
	if err := st.SyncUpsertNote(store.NoteSyncRow{
		ID: legacyNoConflict, ParentID: parent.ID, Title: "20261202 (旧冲突副本B)",
		LockIter: origRow.LockIter, LockSalt: origRow.LockSalt, LockData: origRow.LockData,
	}); err != nil {
		t.Fatal(err)
	}
	// Unlocking the parent should ALSO auto-unlock and heal the legacy conflict copy child!
	code, out = c.do("POST", "/api/notes/"+parent.ID+"/unlock", "", `{"password":"my-secret"}`)
	if code != 200 {
		t.Fatalf("unlock parent: %d %v", code, out)
	}
	parentTok := out["token"].(string)
	if code, got := c.do("GET", "/api/notes/"+legacyNoConflict, parentTok, ""); code != 200 || got["content"] != "原始 1202 内容" {
		t.Fatalf("parent unlock should auto-unlock legacy conflict copy child: %d %v", code, got)
	}
	if l, _ := st.GetNoteLock(legacyNoConflict); l == nil || l.AADID != child.ID {
		t.Fatalf("expected parent unlock to heal lock_aad to %s, got %+v", child.ID, l)
	}
}

func TestLockedNoteRevisionsSecurityAndPasswordRotation(t *testing.T) {
	_, st, h := newTestModule(t)
	c := apiClient{t, h}
	n, err := st.CreateNote(store.Note{Title: "机密笔记", Content: "加锁前的明文内容"})
	if err != nil {
		t.Fatal(err)
	}
	// Save a plaintext manual revision before locking.
	rev1, _, err := st.SaveNoteRevision(n.ID, n.Title, n.Icon, n.Content, nil, "manual", "加锁前版本")
	if err != nil {
		t.Fatal(err)
	}

	// Lock the note.
	code, out := c.do("POST", "/api/notes/"+n.ID+"/lock", "", `{"password":"pass-one"}`)
	if code != 200 {
		t.Fatalf("lock failed: %d %v", code, out)
	}
	tok1 := out["token"].(string)

	// 1. Pre-lock revision must now be sealed on disk (no plaintext left in content_gz).
	rd, sealed, err := st.GetNoteRevision(n.ID, rev1.ID)
	if err != nil || !rd.Locked || len(sealed) == 0 || rd.Content != "" {
		t.Fatalf("expected pre-lock revision sealed on disk, got locked=%v sealedLen=%d content=%q err=%v", rd.Locked, len(sealed), rd.Content, err)
	}

	// 2. Without unlock token, reading or restoring any revision of a locked note must return 423.
	if code, _ := c.do("GET", "/api/notes/"+n.ID+"/revisions/"+rev1.ID, "", ""); code != http.StatusLocked {
		t.Fatalf("expected 423 for GET revision without unlock token, got %d", code)
	}
	if code, _ := c.do("POST", "/api/notes/"+n.ID+"/revisions/"+rev1.ID+"/restore", "", ""); code != http.StatusLocked {
		t.Fatalf("expected 423 for POST restore revision without unlock token, got %d", code)
	}

	// With unlock token, the revision decrypts cleanly.
	if code, got := c.do("GET", "/api/notes/"+n.ID+"/revisions/"+rev1.ID, tok1, ""); code != 200 || got["content"] != "加锁前的明文内容" {
		t.Fatalf("expected unlocked GET revision to decrypt, got %d %v", code, got)
	}

	// 3. Edit note and save an encrypted revision under pass-one, then rotate password to pass-two.
	if code, _ := c.do("PUT", "/api/notes/"+n.ID, tok1, `{"content":"密码1下的修订"}`); code != 200 {
		t.Fatalf("update failed: %d", code)
	}
	code, rev2Out := c.do("POST", "/api/notes/"+n.ID+"/revisions", tok1, `{"label":"密码1快照"}`)
	if code != 200 {
		t.Fatalf("create rev2 failed: %d %v", code, rev2Out)
	}
	rev2ID := rev2Out["id"].(string)

	code, rotOut := c.do("POST", "/api/notes/"+n.ID+"/password", "", `{"password":"pass-one","new_password":"pass-two"}`)
	if code != 200 {
		t.Fatalf("change password failed: %d %v", code, rotOut)
	}
	tok2 := rotOut["token"].(string)

	// Edit under pass-two so current body differs from rev2.
	if code, _ := c.do("PUT", "/api/notes/"+n.ID, tok2, `{"content":"密码2下的最新内容"}`); code != 200 {
		t.Fatalf("update under pass-two failed: %d", code)
	}

	// Restoring rev2 (created before password rotation) must succeed AND remain unlockable with pass-two!
	code, restOut := c.do("POST", "/api/notes/"+n.ID+"/revisions/"+rev2ID+"/restore", tok2, "")
	if code != 200 || restOut["content"] != "密码1下的修订" {
		t.Fatalf("restore re-encrypted rev2 failed: %d %v", code, restOut)
	}
	code, reUnlock := c.do("POST", "/api/notes/"+n.ID+"/unlock", "", `{"password":"pass-two"}`)
	if code != 200 || reUnlock["note"].(map[string]any)["content"] != "密码1下的修订" {
		t.Fatalf("note must remain decryptable under pass-two after restore: %d %v", code, reUnlock)
	}

	// 4. An undecryptable legacy sealed revision (wrong key) must be rejected instead of bricking the note!
	badRev, _, err := st.SaveNoteRevision(n.ID, n.Title, n.Icon, "", []byte("corrupted-ciphertext-from-old-key"), "manual", "损坏密文")
	if err != nil {
		t.Fatal(err)
	}
	tok2b := reUnlock["token"].(string)
	if code, _ := c.do("POST", "/api/notes/"+n.ID+"/revisions/"+badRev.ID+"/restore", tok2b, ""); code != http.StatusBadRequest {
		t.Fatalf("expected 400 when restoring undecryptable revision, got %d", code)
	}
}
