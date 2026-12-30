// 源码浏览用例在临时仓库运行，不加载阅读模块、不启动编辑器，也不连接网络。
package projects

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestProjectSourceSnapshot 输入 t（测试上下文），无返回值。未提交内容混入、路径通配、来源错位或过期请求仍被接受时失败。
func TestProjectSourceSnapshot(t *testing.T) {
	p, st, ws := treeFixture(t)
	root := ws.Base.Root
	if err := os.Mkdir(filepath.Join(root, "source"), 0700); err != nil {
		t.Fatal(err)
	}
	path := "source/[a] sample.txt"
	for name, content := range map[string]string{path: "first\n\tauthor text\nlast", "source/a sample.txt": "other", "source/binary": "a\x00b", "source/large": strings.Repeat("a", sourceLimit+1)} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, root, "add", "source")
	fixtureGit(t, root, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "files")
	head := fixtureGit(t, root, "rev-parse", "HEAD")
	if err := os.WriteFile(filepath.Join(root, path), []byte("working tree"), 0600); err != nil {
		t.Fatal(err)
	}
	var workspace string
	// read 输入 name（相对路径）、mode（读取方式）、base（基线提交）和 status（预期状态）。返回成功页，状态或缓存策略不符时失败。
	read := func(name, mode, base string, status int) sourcePageView {
		t.Helper()
		q := url.Values{"workspace": {workspace}, "updated_at": {p.UpdatedAt.Format(time.RFC3339Nano)}, "head": {base}, "skip": {"0"}, "path": {name}, "mode": {mode}}
		res := taskRequest(t, st, "GET", p.ID+"/git/source?"+q.Encode(), nil)
		if res.Code != status || !strings.Contains(res.Header().Get("Cache-Control"), "no-store") {
			t.Fatal(name, mode, res.Code, res.Body.String())
		}
		var page sourcePageView
		if status == 200 && json.Unmarshal(res.Body.Bytes(), &page) != nil {
			t.Fatal(res.Body.String())
		}
		return page
	}
	page := read("", "browse", "", 200)
	if page.Head != head || page.Mode != "browse" || page.Workspace == "" || len(page.Children) != 2 {
		t.Fatal(page)
	}
	read(path, "history", head, 409)
	// 旧客户端未发送工作树字段，保留已有只读入口，但不能省略完整提交或项目版本。
	legacy := url.Values{"updated_at": {p.UpdatedAt.Format(time.RFC3339Nano)}, "head": {head}, "skip": {"0"}, "path": {path}, "mode": {"history"}}
	if res := taskRequest(t, st, "GET", p.ID+"/git/source?"+legacy.Encode(), nil); res.Code != 200 {
		t.Fatal("旧版只读历史不可用", res.Code)
	}
	workspace = page.Workspace
	if page := read("source", "browse", head, 200); len(page.Children) != 4 {
		t.Fatal(page)
	}
	if page := read(path, "blame", head, 200); page.Count != 3 || len(page.Origins) != 3 || page.Origins[1].SHA != head || page.Origins[1].Author != "fixture" || page.Lines[1] != "\tauthor text" {
		t.Fatal(page)
	}
	for _, name := range []string{"source/binary", "source/large"} {
		if page := read(name, "browse", head, 200); page.Deferred != (name == "source/large") || (!page.Deferred && page.Reason == "") || len(page.Lines) > 0 {
			t.Fatal("不应显示不完整正文", page)
		}
		if page := read(name, "history", head, 200); len(page.History) != 1 || page.History[0].SHA != head {
			t.Fatal("文件历史不可用", page)
		}
	}
	for _, name := range []string{"../private", "source/../.git/config", "/absolute", "source\\file", "source/.Git/HEAD"} {
		read(name, "browse", head, 400)
	}
	// 只有明确请求大文件才交付正文，默认预览和历史均不自动加载。
	large := sourcePageView{Head: head, Path: "source/large", large: true}
	if err := large.load(t.Context(), root, "browse"); err != nil || large.Deferred || len(large.Lines) != 1 || len(large.Lines[0]) != sourceLimit+1 {
		t.Fatal("按需读取失败", err)
	}
	read("source/*", "browse", head, 409)
	read(path, "history", "", 409)
	// 保留同一提交和目录内容，只替换 Git 管理目录。旧基线既不能翻页，也不能启动编辑器。
	replaceFixtureDirectory(t, filepath.Join(root, ".git"))
	read(path, "history", head, 409)
	if NewWithStore(st).sourceCurrent(t.Context(), p.ID, workspace, head) {
		t.Fatal("旧目录仍可用于行号定位")
	}
	workspace = ""
	workspace = read("", "browse", "", 200).Workspace
	read(path, "history", head, 200)
	fixtureGit(t, root, "-c", "user.name=fixture", "-c", "user.email=fixture@example.invalid", "commit", "--allow-empty", "-m", "another")
	read(path, "history", head, 409)
}

// TestSourceOriginAlignment 输入 t（测试上下文），无返回值。正文伪造作者、缺行、行号错位与内容漂移均不得生成有效定位。
func TestSourceOriginAlignment(t *testing.T) {
	data := strings.Repeat("a", 40) + " 1 201 1\nauthor user\n\tauthor source\n"
	if items, err := sourceOrigins([]byte(data), 200, []string{"author source"}); err != nil || len(items) != 1 || items[0].Author != "user" {
		t.Fatal(items, err)
	}
	for _, bad := range []string{"", strings.Replace(data, "201", "202", 1), strings.Replace(data, "source", "changed", 1)} {
		if _, err := sourceOrigins([]byte(bad), 200, []string{"author source"}); err == nil {
			t.Fatal("错误的逐行来源被接受")
		}
	}
}
