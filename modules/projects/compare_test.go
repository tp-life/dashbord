// 多来源比较仅使用隔离项目库、本机 Git 与内存图片，不访问网络或启动外部编辑器。
package projects

import (
	"bytes"
	"encoding/json"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"dashbord/modules/projects/domain/repository"
)

// TestCompareSnapshots 接收 t（测试上下文），无返回值。清单先读正文、混淆同名标签和分支、混用暂存及工作树、版本漂移或读取非清单文件时失败。
func TestCompareSnapshots(t *testing.T) {
	p, st, ws := treeFixture(t)
	dir := ws.Base.Root
	fixtureGit(t, dir, "tag", "main")
	name := "sample [a].txt"
	// write 接收 value（本机文本），无返回值。失败立即终止，避免夹具缺失误报为删除。
	write := func(value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("committed")
	fixtureGit(t, dir, "add", "--", name)
	fixtureGit(t, dir, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "add")
	write("staged")
	fixtureGit(t, dir, "add", "--", name)
	write("working")
	// 先固定整秒，避免恢复时间时由文件系统截断纳秒，误把修改时间变化当成状态变更检查有效。
	path := filepath.Join(dir, name)
	stamp := time.Unix(1700000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	// request 接收 in（方向、版本与路径）和 code（期望状态），返回解码后的清单或详情，响应错误及缓存策略不符时失败。
	request := func(in compareRequest, code int) compareView {
		t.Helper()
		in.UpdatedAt = p.UpdatedAt
		w := taskRequest(t, st, "POST", p.ID+"/git/compare/view", in)
		if w.Code != code || !strings.Contains(w.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(in, w.Code, w.Body.String())
		}
		var v compareView
		if code == 200 && json.Unmarshal(w.Body.Bytes(), &v) != nil {
			t.Fatal(w.Body.String())
		}
		return v
	}
	tag := repository.CompareEnd{Kind: "tag", Ref: "refs/tags/main"}
	branch := repository.CompareEnd{Kind: "branch", Ref: "refs/heads/main"}
	head := repository.CompareEnd{Kind: "commit", Ref: "HEAD"}
	index := repository.CompareEnd{Kind: "index"}
	work := repository.CompareEnd{Kind: "worktree"}
	cases := []struct {
		a, b             repository.CompareEnd
		status, old, new string
	}{
		{tag, branch, "A", "", "+committed"}, {branch, tag, "D", "-committed", ""},
		{head, index, "M", "-committed", "+staged"}, {index, head, "M", "-staged", "+committed"},
		{index, work, "M", "-staged", "+working"}, {work, index, "M", "-working", "+staged"},
		{head, work, "M", "-committed", "+working"}, {work, head, "M", "-working", "+committed"},
	}
	for _, tc := range cases {
		in := compareRequest{Base: tc.a, Target: tc.b}
		v := request(in, 200)
		if len(v.Items) != 1 || v.Items[0].Status != tc.status || v.Items[0].Path != name || v.Detail != nil || v.Version == "" || v.Workspace == "" {
			t.Fatal(tc, v)
		}
		in.Version, in.Path = v.Version, name
		d := request(in, 200).Detail
		if d == nil || !strings.Contains(d.Patch, tc.old) || !strings.Contains(d.Patch, tc.new) {
			t.Fatal(tc, d)
		}
	}
	in := compareRequest{Base: index, Target: work}
	in.Version = request(in, 200).Version
	in.Path = ".gitignore"
	request(in, 409)
	in.Path = name
	// 先覆盖同一文件并恢复修改时间。除了清单请求，还需核对读取函数本身拒绝已经取得的旧版本。
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	before := compareState(info)
	write("updated")
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	info, err = os.Stat(path)
	if err != nil {
		t.Fatal("无法核对原地改写样本", err)
	}
	after := compareState(info)
	if before.ID != after.ID || before.Size != after.Size || before.Modified != after.Modified || before.Changed == after.Changed {
		t.Fatal("文件系统未提供可区分的原地改写样本")
	}
	if _, err := readComparedFile(dir, name, before); err != errCompareChanged {
		t.Fatal("读取接受了过期的文件状态", err)
	}
	request(in, 409)
	in.Version = request(compareRequest{Base: index, Target: work}, 200).Version
	if d := request(in, 200).Detail; d == nil || !strings.Contains(d.Patch, "+updated") {
		t.Fatal("重新比较没有得到保存后的内容")
	}
	// 文件大小、修改时间和可见差异可以保持相同。以另一文件原子替换后，旧清单不得交付新正文。
	replacement := filepath.Join(dir, "replacement")
	if err := os.WriteFile(replacement, []byte("changed\n"), info.Mode().Perm()); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	request(in, 409)
	in.Version = request(compareRequest{Base: index, Target: work}, 200).Version
	replaceFixtureDirectory(t, filepath.Join(dir, ".git"))
	request(in, 409)
	in.Version = request(compareRequest{Base: index, Target: work}, 200).Version
	write("new working content")
	request(in, 409)
	in.Path = "../other"
	request(in, 400)
	if got := fixtureGit(t, dir, "show", ":"+name); got != "staged" {
		t.Fatal("比较修改了索引", got)
	}
}

// TestCompareMediaAndLimits 接收 t（测试上下文），无返回值。图片误判、二进制误生成文本、大文件越过确认或截断标识丢失时失败。
func TestCompareMediaAndLimits(t *testing.T) {
	_, _, ws := treeFixture(t)
	root := ws.Base.Root
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 2, 3))); err != nil {
		t.Fatal(err)
	}
	// read 接收 raw（新文件内容）和 large（是否确认加载），返回从工作树读取的差异；文件读取或比较失败时中止。
	read := func(raw []byte, large bool) *compareDetail {
		t.Helper()
		path := "preview"
		if err := os.WriteFile(filepath.Join(root, path), raw, 0600); err != nil {
			t.Fatal(err)
		}
		info, err := compareStat(root, path)
		if err != nil {
			t.Fatal(err)
		}
		item := compareItem{Path: path, Status: "A", Left: compareObject{Mode: "000000"},
			Right: compareObject{Mode: "100644", Size: info.Size(), Modified: info.ModTime().UnixNano(), local: compareState(info)}}
		d, err := readCompareDetail(t.Context(), root, item, large)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	img := read(picture.Bytes(), false).Right.Image
	if img == nil || img.Width != 2 || img.Height != 3 || !strings.HasPrefix(img.Data, "data:image/png;base64,") {
		t.Fatal(img)
	}
	if d := read([]byte{0, 1, 2}, false); d.Right.Kind != "binary" || d.Patch != "" {
		t.Fatal(d)
	}
	data := bytes.Repeat([]byte("file content\n"), 50000)
	if d := read(data, false); !d.Deferred || d.Patch != "" || d.Right.Digest != "" {
		t.Fatal("大文件不应自动读取")
	}
	if d := read(data, true); d.Deferred || !d.Truncated || d.Patch == "" || !strings.HasSuffix(d.Patch, "\n") {
		t.Fatal("截断状态错误")
	}
	if d := read(make([]byte, sourceMaximum+1), true); d.Deferred || d.Reason == "" || d.Right.Digest != "" {
		t.Fatal("超过上限仍读取")
	}
}

// TestCompareEditorDrift 接收 t（测试上下文），无返回值。链接或不同版本的目标进入编辑器命令生成阶段时失败。
func TestCompareEditorDrift(t *testing.T) {
	_, st, ws := treeFixture(t)
	dir := ws.Base.Root
	if err := os.Symlink(".gitignore", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if _, err := compareStat(dir, "link"); err == nil {
		t.Fatal("不应读取符号链接")
	}
	info, err := compareStat(dir, ".gitignore")
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewWithStore(st).compareEditor("unavailable", dir, filepath.Join(dir, ".gitignore"), ".gitignore", compareDigest([]byte("different\n")), 1, compareState(info))
	if err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatal(err)
	}
}

// TestEditorSaveDuringLookup 接收 t（*testing.T，临时仓库上下文），无返回值。
// 在命令查找时分别模拟等长保存和撤权。若任一入口未先核对正文，或仍接受旧文件或旧权限，则测试失败。
func TestEditorSaveDuringLookup(t *testing.T) {
	p, st, ws := treeFixture(t)
	dir := ws.Base.Root
	path := filepath.Join(dir, ".gitignore")
	_, workspace, err := sourceWorkspace(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	head := fixtureGit(t, dir, "rev-parse", "HEAD")
	t.Setenv("DISPLAY", ":0")
	// 此用例不并行执行，临时替换包内查找入口并在退出时恢复。返回不存在的绝对路径，
	// 即使回归导致通过最后的检查，也不会启动开发机上真实安装的编辑器。
	original := lookPath
	t.Cleanup(func() { lookPath = original })
	stamp := time.Unix(1700000000, 0)
	// save 接收 content（string，等长文本），无返回值。保存失败立即中止，避免将不存在的目标当作版本漂移。
	save := func(content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	lookups := 0
	var revoke, denied string
	// 此路由只装配项目自己的打开入口。每次读取当前许可，模拟查找程序期间宿主撤回其中一项能力。
	m := NewWithStore(st)
	m.hostAllows = func(capability string) bool { return denied != capability }
	router := chi.NewRouter()
	m.mountOpeners(router)
	// 查找函数接收 name（string，程序名），返回模拟路径或系统查找错误。只在待打开的目标已通过正文核对后保存。
	lookPath = func(name string) (string, error) {
		if name != "code" {
			return original(name)
		}
		lookups++
		if revoke != "" {
			denied = revoke
		} else {
			save("other.tmp\n")
		}
		return filepath.Join(dir, "missing-editor"), nil
	}
	for _, source := range []bool{true, false} {
		save("local.tmp\n")
		body := map[string]any{"opener": "code", "path": ".gitignore", "expected_local_dir": p.LocalDir, "workspace": workspace, "line": 1}
		if source {
			body["head"] = head
		} else {
			body["digest"] = compareDigest([]byte("local.tmp\n"))
		}
		lookups = 0
		if res := taskRequest(t, st, "POST", p.ID+"/open", body); res.Code != 409 || lookups != 1 {
			t.Fatal("定位期间保存后应阻止启动", source, res.Code, lookups)
		}
		// 保持改写后的文件再次请求。此时应在正文核对阶段失败，不能到达程序查找。
		if res := taskRequest(t, st, "POST", p.ID+"/open", body); res.Code != 400 || lookups != 1 {
			t.Fatal("文件不符仍进入编辑器查找", source, res.Code, lookups)
		}
		// 恢复正确正文后，只改变权限。两个入口分别覆盖文件读取和程序启动权限，不能靠版本错误掩盖漏检。
		save("local.tmp\n")
		revoke = "projects.scripts"
		if source {
			revoke = "deploy.fs"
		}
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest("POST", "/projects-hub/"+p.ID+"/open", bytes.NewReader(data)))
		if rec.Code != 403 || lookups != 2 || denied != revoke {
			t.Fatal("编辑器查找期间撤权后未拒绝启动", source, rec.Code, lookups)
		}
		revoke, denied = "", ""
	}
}
