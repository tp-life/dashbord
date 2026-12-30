// 在独立项目库和临时仓库中验证详情读取。只读请求不能更新便携身份、吞掉写后修改或把文件泄露到批量进度。
package projects

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

// TestWorkingStatusCache 接收 t（*testing.T），无返回值。验证首次读取和写后重读的文件、项目版本与同步边界。
func TestWorkingStatusCache(t *testing.T) {
	dir := newFixtureRepo(t)
	fixtureGit(t, dir, "remote", "add", "origin", "https://example.invalid/team/sample.git")
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "目录", LocalDir: dir, Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// read 接收 query（string，复用选项），返回反序列化状态。路由、缓存或 Git 失败时终止测试。
	read := func(query string) Status {
		t.Helper()
		resp := taskRequest(t, st, http.MethodGet, p.ID+"/git/status"+query, nil)
		var status Status
		if resp.Code != http.StatusOK || json.Unmarshal(resp.Body.Bytes(), &status) != nil || !status.IsRepo {
			t.Fatalf("状态读取失败，响应码 %d", resp.Code)
		}
		return status
	}
	if first := read("?share=1"); len(first.Files) != 0 {
		t.Fatal("新仓库不应已有改动")
	}
	if err := os.WriteFile(filepath.Join(dir, "pending"), []byte("change"), 0600); err != nil {
		t.Fatal(err)
	}
	last := read("")
	if len(last.Files) != 1 || last.Files[0].Path != "pending" || last.Untracked != 1 {
		t.Fatal("未重新核对未跟踪文件")
	}
	got, err := st.GetProject(p.ID)
	if err != nil || got.Git == nil || !got.Git.CheckedAt.Equal(last.CheckedAt) ||
		got.RepoRemote != p.RepoRemote || !got.UpdatedAt.Equal(p.UpdatedAt) {
		t.Fatal("详情缓存或远端身份不符合预期", err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal("只读检查产生出站", n, err)
	}
}
