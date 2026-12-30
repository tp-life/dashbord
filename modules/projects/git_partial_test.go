// 项目 Git 写入回归仅访问测试创建的仓库，不对开发者的索引、账号或工作目录执行操作。
package projects

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestPartialStageApproval 接收 t（临时仓库），无返回值。预览误写、部分暂存改变其他文件、外部编辑后仍能执行时失败。
func TestPartialStageApproval(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "partial", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewWithStore(st).Mount(router)
	const name = "change[1].txt"
	// put 接收相对文件名与文本，写入隔离夹具，不返回值，文件失败终止。
	put := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, path), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put(name, "one\ntwo\nthree\n")
	put("change1.txt", "before\n")
	fixtureGit(t, dir, "add", "-A")
	fixtureGit(t, dir, "commit", "-m", "base")
	put("change1.txt", "already staged\n")
	fixtureGit(t, dir, "add", "change1.txt")
	const work = "one\nfirst\ntwo\nsecond\nthree\n"
	put(name, work)
	// post 接收 in（浏览器选择）、code（响应码），返回本次快照或选择摘要，非预期回执终止。
	post := func(in partialCommand, code int) string {
		t.Helper()
		in.Path = name
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+p.ID+"/git/partial", bytes.NewReader(raw)))
		var reply struct {
			Version, Token string
			Applied        bool
		}
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		if in.Confirm != "" && code == 200 && !reply.Applied {
			t.Fatal("缺少执行回执")
		}
		return reply.Version + reply.Token
	}
	cmd := partialCommand{Version: post(partialCommand{}, 200), Lines: []int{2}}
	cmd.Confirm = post(cmd, 200)
	if fixtureGit(t, dir, "show", ":"+name) != "one\ntwo\nthree" {
		t.Fatal("预览写入索引")
	}
	put(name, work+"late\n")
	post(cmd, 409)
	put(name, work)
	cmd.Version = post(partialCommand{}, 200)
	cmd.Confirm = ""
	cmd.Confirm = post(cmd, 200)
	lock := filepath.Join(dir, ".git", "index.lock")
	if err = os.WriteFile(lock, []byte("external"), 0600); err != nil {
		t.Fatal(err)
	}
	post(cmd, 409)
	if raw, err := os.ReadFile(lock); err != nil || string(raw) != "external" {
		t.Fatal("其他程序的锁被修改")
	}
	if err = os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	post(cmd, 200)
	if fixtureGit(t, dir, "show", ":"+name) != "one\ntwo\nsecond\nthree" {
		t.Fatal("未能只选择第二行新增")
	}
	post(cmd, 409)
	undo := partialCommand{Version: post(partialCommand{Staged: true}, 200), Staged: true, Lines: []int{1}}
	undo.Confirm = post(undo, 200)
	post(undo, 200)
	if fixtureGit(t, dir, "show", ":"+name) != "one\ntwo\nthree" || fixtureGit(t, dir, "show", ":change1.txt") != "already staged" {
		t.Fatal("撤销暂存破坏原索引")
	}
	if raw, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(raw) != work {
		t.Fatal("工作区被改变")
	}
}

// TestDiscardRecovery 接收 t（隔离测试环境），无返回值。伪造未跟踪标记、过期确认或本机原件不可定位时失败。
func TestDiscardRecovery(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "discard", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	router := chi.NewRouter()
	NewWithStore(st).Mount(router)
	file := filepath.Join(dir, "draft")
	if err = os.WriteFile(file, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := discardCommand{Path: "draft", Untracked: true}
	view, err := inspectDiscard(t.Context(), p, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Token = view.Token
	// apply 接收 code（期望状态），返回原件记录或空值。回执和写入结果不一致时终止。
	apply := func(code int) *recoveryFile {
		t.Helper()
		data, err := json.Marshal(cmd)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+p.ID+"/git/discard", bytes.NewReader(data)))
		var reply struct{ Recovery *recoveryFile }
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &reply) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		return reply.Recovery
	}
	fixtureGit(t, dir, "add", "draft")
	if _, err := inspectDiscard(t.Context(), p, cmd); err == nil {
		t.Fatal("已跟踪文件被当作未跟踪")
	}
	apply(409)
	if err = os.WriteFile(file, []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd.Untracked = false
	view, err = inspectDiscard(t.Context(), p, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Token = view.Token
	if err = os.WriteFile(file, []byte("newer"), 0600); err != nil {
		t.Fatal(err)
	}
	apply(409)
	view, err = inspectDiscard(t.Context(), p, cmd)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Token = view.Token
	saved := apply(200)
	if saved == nil {
		t.Fatal("没有原件")
	}
	if raw, err := os.ReadFile(saved.Original); err != nil || string(raw) != "newer" {
		t.Fatal("原件丢失")
	}
	if raw, err := os.ReadFile(file); err != nil || string(raw) != "first" {
		t.Fatal("未按索引还原")
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest("GET", "/projects-hub/"+p.ID+"/git/recoveries", nil))
	if w.Code != 200 || !bytes.Contains(w.Body.Bytes(), []byte("draft")) || bytes.Contains(w.Body.Bytes(), []byte("newer")) {
		t.Fatal(w.Code, w.Body.String())
	}
}
