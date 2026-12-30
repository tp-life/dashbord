// 本文件在临时仓库和模拟平台验证协作请求，不读取真实 Git 账号或访问公网。
package projects

import (
	"bytes"
	"dashbord/modules/projects/domain/repository"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// collabFixture 用 t（*testing.T）、dir（string，本地仓库）、base（string，模拟实例）建立隔离项目。
// 返回项目仓储和项目指针。模拟数据按序写入，建库或绑定失败时终止测试。
func collabFixture(t *testing.T, dir, base string) (*Store, *Project) {
	t.Helper()
	_, st := openTestProjectsStore(t)
	acct, err := st.CreateGitAccount(GitAccountInput{Name: "模拟平台", Provider: GitProviderGitea, BaseURL: base})
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.CreateProject(Project{Name: "demo", LocalDir: dir, GitAccountID: acct.ID})
	if err != nil {
		t.Fatal(err)
	}
	remote := base + "/team/demo.git"
	p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{RepoRemote: &remote})
	if err != nil {
		t.Fatal(err)
	}
	return st, p
}

// TestCollabCheckoutProtection 通过 t（*testing.T）检查同名本地分支与暂存区，无返回值。
// 临时 HTTP 静态仓库提供真实 Git 引用，任何强制覆盖、暂存区变化或错误切换均使测试失败。
func TestCollabCheckoutProtection(t *testing.T) {
	dir := newFixtureRepo(t)
	fixtureGit(t, dir, "update-ref", "refs/pull/12/head", "HEAD")
	fixtureGit(t, dir, "switch", "-c", "pr-12")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "只在本地")
	local := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "switch", "main")
	fixtureGit(t, dir, "update-server-info")
	files := http.StripPrefix("/team/demo.git", http.FileServer(http.Dir(filepath.Join(dir, ".git"))))
	var edit atomic.Bool
	sentinel := filepath.Join(dir, "during-fetch")
	// 接收 w（HTTP 响应）和 r（Git 的抓取请求），无返回值。只在指定的一次请求插入外部修改，避免依赖计时。
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if edit.Swap(false) {
			if err := os.WriteFile(sentinel, []byte("keep"), 0600); err != nil {
				t.Error(err)
			}
		}
		files.ServeHTTP(w, r)
	}))
	defer srv.Close()
	st, p := collabFixture(t, dir, srv.URL)
	fixtureGit(t, dir, "remote", "add", "origin", p.RepoRemote)
	if err := os.WriteFile(filepath.Join(dir, "draft"), []byte("草稿"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "add", "draft")
	index := fixtureGit(t, dir, "write-tree")
	path := p.ID + "/collab/prs/12/checkout"
	w := taskRequest(t, st, http.MethodPost, path, map[string]any{"auto_stash": true})
	if w.Code != 410 {
		t.Error("危险请求成功")
	}
	sha := fixtureGit(t, dir, "rev-parse", "HEAD")
	in := checkoutInput{Branch: "pr-12", SHA: sha, Source: repository.ReviewSource(p.ID, GitProviderGitea, srv.URL, "team/demo", p.RepoRemote)}
	path += "/v2"
	if w := taskRequest(t, st, http.MethodPost, path, map[string]string{"branch": "old", "source_key": in.Source, "head_sha": sha}); w.Code != 400 {
		t.Fatal("旧客户端请求不能执行", w.Code)
	}
	// preview 接收 choice（checkoutInput，当前选择），返回已核对的确认请求。预览缺少来源或批准版本时终止。
	preview := func(choice checkoutInput) checkoutInput {
		t.Helper()
		choice.Token = ""
		w := taskRequest(t, st, http.MethodPost, path, choice)
		var v checkoutPreview
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &v) != nil || v.Token == "" || v.Project != p.ID || v.Number != 12 ||
			v.From != "main" || v.Head != fixtureGit(t, dir, "rev-parse", "HEAD") || v.Source != choice.Source || v.Branch != choice.Branch || v.SHA != choice.SHA {
			t.Fatal(w.Code, w.Body.String())
		}
		return v.checkoutInput
	}
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 409 || !strings.Contains(w.Body.String(), local[:12]) {
		t.Fatal(w.Code, w.Body.String())
	}
	in.Branch = "review/12"
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 409 || !strings.Contains(w.Body.String(), "未提交") {
		t.Fatal(w.Code, w.Body.String())
	}
	if got := fixtureGit(t, dir, "rev-parse", "refs/heads/pr-12"); got != local {
		t.Error("覆盖同名分支")
	}
	if fixtureGit(t, dir, "write-tree") != index || fixtureGit(t, dir, "stash", "list") != "" {
		t.Error("暂存区被移走")
	}
	fixtureGit(t, dir, "commit", "-m", "手动保存")
	in.SHA = local
	if w := taskRequest(t, st, http.MethodPost, path, preview(in)); w.Code != 409 || !strings.Contains(w.Body.String(), "提交已变化") {
		t.Fatal(w.Code, w.Body.String())
	}
	if fixtureGit(t, dir, "branch", "--show-current") != "main" || fixtureGit(t, dir, "branch", "--list", "review/12") != "" {
		t.Fatal("错误切换或创建分支")
	}
	in.SHA = sha
	source := in.Source
	in.Source = "other"
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	in.Source = source
	stale := preview(in)
	fixtureGit(t, dir, "switch", "-c", "same-head")
	if w := taskRequest(t, st, http.MethodPost, path, stale); w.Code != 409 || fixtureGit(t, dir, "branch", "--show-current") != "same-head" {
		t.Fatal("相同提交下切换分支沿用了旧批准", w.Code)
	}
	fixtureGit(t, dir, "switch", "main")
	tampered := preview(in)
	tampered.Branch = "another"
	if w := taskRequest(t, st, http.MethodPost, path, tampered); w.Code != 409 {
		t.Fatal("改名后沿用了旧批准", w.Code)
	}
	stale = preview(in)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "已更新", Provider: GitProviderGitea, BaseURL: srv.URL}); err != nil {
		t.Fatal(err)
	}
	if w := taskRequest(t, st, http.MethodPost, path, stale); w.Code != 409 {
		t.Fatal("账号变化后沿用了旧批准", w.Code)
	}
	edit.Store(true)
	approved := preview(in)
	if !edit.Load() {
		t.Fatal("只读预览访问了远端")
	}
	if w := taskRequest(t, st, http.MethodPost, path, approved); w.Code != 409 || edit.Load() || fixtureGit(t, dir, "branch", "--show-current") != "main" {
		t.Fatal("抓取期间新增文件未阻止切换", w.Code, w.Body.String())
	}
	if data, err := os.ReadFile(sentinel); err != nil || string(data) != "keep" || fixtureGit(t, dir, "stash", "list") != "" {
		t.Fatal("外部修改丢失或被自动储藏", err)
	}
	if err := os.Remove(sentinel); err != nil {
		t.Fatal(err)
	}
	if w := taskRequest(t, st, http.MethodPost, path, preview(in)); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if fixtureGit(t, dir, "branch", "--show-current") != "review/12" || fixtureGit(t, dir, "rev-parse", "HEAD") != sha ||
		fixtureGit(t, dir, "rev-parse", "pr-12") != local || fixtureGit(t, dir, "for-each-ref", "refs/dashbord/reviews/") != "" {
		t.Fatal("引用未隔离")
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "FETCH_HEAD")); !os.IsNotExist(err) {
		t.Fatal("不应改写 FETCH_HEAD")
	}
}

// TestCollabIssueIdentity 使用 t（*testing.T）验证列表、导入、重试及恢复，无返回值。
// URL 前缀、旧来源行、用户编辑、仓库重建或身份丢失造成串联、覆盖或额外出站时失败。
func TestCollabIssueIdentity(t *testing.T) {
	const base = "https://forge.invalid"
	st, p := collabFixture(t, "", base)
	m := NewWithStore(st)
	var repoID int64 = 100
	rebind := false
	// 按 num（int）生成模拟议题，返回平台字段映射，无异常。故意超过浏览器安全整数上限。
	issue := func(num int) map[string]any {
		return map[string]any{"number": num, "id": int64(1<<54) + int64(num), "title": "远端标题", "body": "正文", "html_url": base + "/team/demo/issues/" + strconv.Itoa(num)}
	}
	// 输入 r（*http.Request），仅接受所需的只读请求。返回内存响应和空错误，未知路径立即失败。
	m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method != "GET" {
			t.Fatal(r.Method)
		}
		switch r.URL.Path {
		case "/api/v1/repos/team/demo":
			return jsonResp(200, map[string]any{"id": repoID}), nil
		case "/api/v1/repos/team/demo/issues":
			return jsonResp(200, []any{issue(123), issue(12)}), nil
		case "/api/v1/repos/team/demo/issues/123":
			return jsonResp(200, issue(123)), nil
		case "/api/v1/repos/team/demo/issues/12":
			// 在网络等待期间更换项目来源，确保服务端不会把旧议题落到新绑定中。
			if rebind {
				changed := base + "/team/other.git"
				if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{RepoRemote: &changed}); err != nil {
					t.Fatal(err)
				}
			}
			return jsonResp(200, issue(12)), nil
		default:
			t.Fatal(r.URL.Path)
			return nil, nil
		}
	})
	router := chi.NewRouter()
	m.Mount(router)
	path := "/projects-hub/" + p.ID + "/collab/issues"
	// 无参数，返回两条列表记录。响应异常或缺少可导入身份时终止。
	list := func() []RemoteIssue {
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		var got struct{ Issues []RemoteIssue }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || len(got.Issues) != 2 || got.Issues[0].ImportID == "" {
			t.Fatal(w.Code, w.Body.String())
		}
		return got.Issues
	}
	// 按 item（RemoteIssue）导入并核对 code（int），返回任务与是否已存在。异常回执使测试失败。
	submit := func(item RemoteIssue, code int) (Task, bool) {
		data, err := json.Marshal(map[string]string{"import_id": item.ImportID, "title": "伪造标题"})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", path+"/"+strconv.Itoa(item.Number)+"/import-task/v2", bytes.NewReader(data)))
		var got struct {
			Task    Task
			Existed bool
		}
		if w.Code != code || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatal(w.Code, w.Body.String())
		}
		// 重新绑定后必须提示回到议题列表确认来源，不能引导用户重试旧请求。
		if rebind && !strings.Contains(w.Body.String(), "刷新议题列表") {
			t.Fatal("未提示重新核对来源", w.Body.String())
		}
		return got.Task, got.Existed
	}
	legacy, err := st.CreateTask(Task{ProjectID: p.ID, Title: "历史", Description: "来源 Issue #123：" + base + "/team/demo/issues/123\n\n正文"})
	if err != nil {
		t.Fatal(err)
	}
	items := list()
	if items[0].Candidate != legacy.Number || items[0].Imported || items[1].Candidate != 0 {
		t.Fatal(items)
	}
	first, exists := submit(items[0], 200)
	if exists || first.ID == legacy.ID || first.Title != "远端标题" {
		t.Fatal(first)
	}
	items = list()
	if !items[0].Imported || items[1].Imported || items[1].Candidate != 0 {
		t.Fatal(items)
	}
	second, exists := submit(items[1], 200)
	if exists || second.ID == first.ID || second.ID != items[1].ImportID {
		t.Fatal(second)
	}
	second.Title, second.Description = "本地修改", "无链接"
	if _, err := st.UpdateTask(second.ID, second); err != nil {
		t.Fatal(err)
	}
	if err := st.wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	again, exists := submit(items[1], 200)
	if !exists || again.Title != second.Title || again.Description != "无链接" || !list()[1].Imported {
		t.Fatal(again)
	}
	repoID++
	submit(items[1], 409)
	if n, err := st.wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	changed := list()[1]
	rebind = true
	submit(changed, 409)
	if _, err := st.GetTask(changed.ImportID); err != ErrNotFound {
		t.Fatal("重绑期间导入了旧来源", err)
	}
	// 只通过适配器传输原有任务与项目实体。另一设备无需原地重放平台请求或恢复本机账号。
	records, err := NewProjectsAdapter(st).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	wb, other := openTestProjectsStore(t)
	if _, err := NewProjectsAdapter(other).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err != nil {
		t.Fatal(err)
	}
	if got, err := other.GetTask(items[1].ImportID); err != nil || got.Title != second.Title {
		t.Fatal(got, err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestCollabProviderSeparation 用 t（*testing.T）在同一项目中切换三个模拟平台，使用相同仓库 ID、议题 ID 和编号。
// 无返回值。检出预览缺少提交、平台身份串联、附带认证的来源写入任务或重复创建时失败。
func TestCollabProviderSeparation(t *testing.T) {
	const base = "https://forge.invalid"
	st, p := collabFixture(t, "", base)
	const sha = "0123456789012345678901234567890123456789"
	seen := map[string]bool{}
	for _, provider := range []string{GitProviderGitHub, GitProviderGitLab, GitProviderGitea} {
		acct, err := st.CreateGitAccount(GitAccountInput{Name: provider, Provider: provider, BaseURL: base})
		if err != nil {
			t.Fatal(err)
		}
		p, err = st.UpdateProjectMeta(p.ID, ProjectMeta{GitAccountID: &acct.ID})
		if err != nil {
			t.Fatal(err)
		}
		m := NewWithStore(st)
		// r（*http.Request）来自平台适配器。返回各家独立字段样本及空错误，错误的 API 路径终止测试。
		m.testTransport = rtFunc(func(r *http.Request) (*http.Response, error) {
			prefix := map[string]string{"github": "/api/v3/repos/team/demo", "gitlab": "/api/v4/projects/team/demo", "gitea": "/api/v1/repos/team/demo"}[provider]
			if !strings.HasPrefix(r.URL.Path, prefix) || r.Method != "GET" {
				t.Fatal(r.URL.Path)
			}
			link := base + "/team/demo/issues/12?token=fixture-secret#details"
			item := map[string]any{"id": 98765, "number": 12, "title": "同号", "html_url": link}
			if provider == GitProviderGitLab {
				item = map[string]any{"id": 98765, "iid": 12, "title": "同号", "web_url": link}
			}
			switch strings.TrimPrefix(r.URL.Path, prefix) {
			case "":
				return jsonResp(200, map[string]int{"id": 222}), nil
			case "/issues":
				return jsonResp(200, []any{item}), nil
			case "/issues/12":
				return jsonResp(200, item), nil
			case "/pulls":
				return jsonResp(200, []any{map[string]any{"number": 12, "head": map[string]string{"sha": sha}}}), nil
			case "/merge_requests":
				return jsonResp(200, []any{map[string]any{"iid": 12, "sha": sha}}), nil
			default:
				t.Fatal(r.URL.Path)
				return nil, nil
			}
		})
		router := chi.NewRouter()
		m.Mount(router)
		path := "/projects-hub/" + p.ID + "/collab/"
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path+"prs", nil))
		var preview struct{ PRs []RemotePR }
		if json.Unmarshal(w.Body.Bytes(), &preview) != nil || len(preview.PRs) != 1 || preview.PRs[0].HeadSHA != sha || preview.PRs[0].SourceKey == "" {
			t.Fatal(provider, w.Body.String())
		}
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", path+"issues", nil))
		var items struct{ Issues []RemoteIssue }
		if json.Unmarshal(w.Body.Bytes(), &items) != nil || len(items.Issues) != 1 || items.Issues[0].Imported || strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatal(provider, w.Body.String())
		}
		key := items.Issues[0].ImportID
		if key == "" || seen[key] {
			t.Fatal(provider, key)
		}
		seen[key] = true
		w = httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", path+"issues/12/import-task/v2", strings.NewReader(`{"import_id":"`+key+`"}`)))
		if w.Code != 200 || strings.Contains(w.Body.String(), "fixture-secret") {
			t.Fatal(provider, w.Code)
		}
	}
	tasks, err := st.ListTasks(TaskFilter{ProjectID: p.ID})
	if err != nil || len(tasks) != 3 {
		t.Fatal(len(tasks), err)
	}
}
