// 发布续办测试仅使用一次性 Git 仓库和模拟平台，禁止向真实远端写入。
package projects

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/iotest"

	"dashbord/modules/projects/domain/release"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/syncer"
)

// TestReleaseResume 用 t（*testing.T）模拟第一次推送断网，再以同一请求续办。
// 无返回值。检查附注对象身份及远端最终提交，发现覆盖、漏推或虚报成功时终止。
func TestReleaseResume(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "demo", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	origin := filepath.Join(t.TempDir(), "origin.git")
	fixtureGit(t, dir, "remote", "add", "origin", origin)
	path := p.ID + "/release"
	var plan ReleasePlan
	if w := taskRequest(t, st, http.MethodGet, path, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatal(w.Body.String())
	}
	in := map[string]any{"version": "v1.2.3", "push": true, "notes": "发布说明", "head_sha": plan.HeadSHA, "sha": plan.HeadSHA, "target": plan.Target, "source_key": plan.Source}
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 410 {
		t.Fatal("旧客户端仍可执行发布")
	}
	path += "/v2"
	if w := taskRequest(t, st, http.MethodPost, path, in); w.Code != 200 || !strings.Contains(w.Body.String(), "无法查询远端标签") || !strings.Contains(w.Body.String(), `"ok":false`) {
		t.Fatal(w.Body.String())
	}
	tag := fixtureGit(t, dir, "rev-parse", "refs/tags/v1.2.3")
	fixtureGit(t, dir, "clone", "--bare", "--no-tags", dir, origin)
	w := taskRequest(t, st, http.MethodPost, path, in)
	var got releaseResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || !got.OK || got.ProjectID != p.ID || got.Target != plan.Target || got.SHA != plan.HeadSHA {
		t.Fatal(w.Code, w.Body.String())
	}
	if fixtureGit(t, dir, "rev-parse", "refs/tags/v1.2.3") != tag {
		t.Fatal("重建了本地标签")
	}
	if sha, err := remoteReleaseTag(t.Context(), dir, "origin", "refs/tags/v1.2.3", nil); err != nil || sha != plan.HeadSHA {
		t.Fatal(sha, err)
	}
	if w := taskRequest(t, st, "GET", p.ID+"/release", nil); json.Unmarshal(w.Body.Bytes(), &plan) != nil || len(plan.History) != 1 || plan.History[0].Notes != "发布说明" {
		t.Fatal(w.Body.String())
	}
	// 同一提交可以从本机步骤扩展到推送。反向操作会转移远端回执，必须在登记新计划之前拒绝。
	in["push"] = false
	w = taskRequest(t, st, http.MethodPost, path, in)
	var denied releaseResult
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &denied) != nil || denied.OK || denied.Error == "" {
		t.Fatal("远端回执降级为本机计划", w.Body.String())
	}
	rec, err := st.releaseReceipt(releaseDigest("projects.release.receipt.v1", plan.Target, got.Tag))
	if err != nil || !rec.Remote || rec.PlanID != got.PlanID || rec.PlanID != plan.History[0].ID() {
		t.Fatal("原推送计划的回执已变化", rec, err)
	}
}

// TestReleasePreviewScope 接收 t（*testing.T），无返回值。账号凭据、代理或目录身份变化必须撤销预览且不能改变便携计划标识。
func TestReleasePreviewScope(t *testing.T) {
	dir := newFixtureRepo(t)
	p, info := &Project{ID: "preview"}, &RepoInfo{}
	rr := ResolvedRemote{AccountID: "a", Token: "first"}
	before := releaseTarget(t.Context(), dir, p, info, rr)
	if before.source == "" || before != releaseTarget(t.Context(), dir, p, info, rr) {
		t.Fatal("相同来源的预览不稳定")
	}
	// 接收 current（本机连接）并核对新旧预览。无返回值，来源未失效或便携标识改变即失败。
	check := func(current ResolvedRemote) {
		t.Helper()
		after := releaseTarget(t.Context(), dir, p, info, current)
		if after.source == "" || before.source == after.source || before.target != after.target {
			t.Fatal("本机预览与便携目标未隔离")
		}
	}
	changed := rr
	changed.Token = "second"
	check(changed)
	changed = rr
	changed.ViaProxy = true
	check(changed)
	meta, old := filepath.Join(dir, ".git"), filepath.Join(dir, ".git-old")
	if err := os.Rename(meta, old); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(meta, os.DirFS(old)); err != nil {
		t.Fatal(err)
	}
	check(rr)
}

// TestReleaseWindow 接收 t（*testing.T），无返回值。保持仓库、版本和提交不变，只改变工作台身份及启用周期。
// 旧预览不得登记计划或写标签。重新预览必须保留相同的便携目标，避免误生成另一条计划。
func TestReleaseWindow(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "确认范围", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	owner := "first"
	// 接收原请求（*http.Request），返回模拟工作台身份，无错误。每次请求同步结束后再切换。
	m.DraftOwner = func(*http.Request) string { return owner }
	router := chi.NewRouter()
	m.Mount(router)
	// 无参读取当前窗口的发布预览，返回 ReleasePlan，缺少来源或无法解析时中止。
	preview := func() ReleasePlan {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("GET", "/projects-hub/"+p.ID+"/release", nil))
		var plan ReleasePlan
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || plan.Source == "" {
			t.Fatal("无法预览版本")
		}
		return plan
	}
	original := preview()
	in := releaseRequest{Source: original.Source, Head: original.HeadSHA, Plan: release.Plan{Version: "v1.0.5", SHA: original.HeadSHA, Target: original.Target}}
	owner = "second"
	if repoBatchRequest(t, m, p.ID, "release/plans", in, nil) != 409 {
		t.Fatal("其他用户保存了原窗口的计划")
	}
	owner = "first"
	m.setExecutionEnabled(false)
	m.setExecutionEnabled(true)
	var result releaseResult
	if repoBatchRequest(t, m, p.ID, "release/v2", in, &result) != 200 || result.OK || result.Error == "" || len(result.Steps) != 0 {
		t.Fatal("停用前的发布预览仍能执行")
	}
	fresh := preview()
	if fresh.Source == original.Source || fresh.Target != original.Target || len(fresh.History) != 0 || fixtureGit(t, dir, "tag", "--list", in.Version) != "" {
		t.Fatal("本机预览未撤销或修改了仓库和计划")
	}
	in.Source = fresh.Source
	if repoBatchRequest(t, m, p.ID, "release/plans", in, nil) != 200 {
		t.Fatal("新窗口无法保存同一版本计划")
	}
}

// TestReleaseConflict 用 t（*testing.T）验证同名异提交、陈旧预览和本机推送地址切换。
// 无返回值。任意路径误移动标签、发布了另一提交或暴露私有地址时失败。
func TestReleaseConflict(t *testing.T) {
	dir := newFixtureRepo(t)
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "冲突", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	old := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "tag", "-a", "v2.0.0", "-m", "旧标签")
	fixtureGit(t, dir, "tag", "-a", "v2.1.0", "-m", "远端旧标签")
	origin := filepath.Join(t.TempDir(), "origin.git")
	fixtureGit(t, dir, "clone", "--bare", dir, origin)
	fixtureGit(t, dir, "tag", "-d", "v2.1.0")
	fixtureGit(t, dir, "remote", "add", "origin", origin)
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "新提交")
	path := p.ID + "/release"
	var plan ReleasePlan
	w := taskRequest(t, st, http.MethodGet, path, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || strings.Contains(w.Body.String(), origin) {
		t.Fatal(w.Body.String())
	}
	in := releaseRequest{Source: plan.Source, Head: plan.HeadSHA, Plan: release.Plan{Version: "v2.0.0", SHA: plan.HeadSHA, Target: plan.Target, Push: true}}
	// 按 detail（string）核对拒绝原因，无返回值，成功或错误范围不符都会使测试失败。
	reject := func(detail string) {
		t.Helper()
		w := taskRequest(t, st, http.MethodPost, path+"/v2", in)
		var got releaseResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.OK || !strings.Contains(got.Error, detail) {
			t.Fatal(w.Body.String())
		}
	}
	reject("本地标签")
	if fixtureGit(t, dir, "rev-parse", "v2.0.0^{commit}") != old {
		t.Fatal("误移本地标签")
	}
	in.Version = "v2.1.0"
	reject("远端标签")
	if sha, err := remoteReleaseTag(t.Context(), dir, "origin", "refs/tags/v2.1.0", nil); err != nil || sha != old {
		t.Fatal("误移远端标签", sha, err)
	}
	in.Version = "v2.2.0"
	// 同一提交切换到另一分支，旧预览不得授权保存或创建标签。重新预览后便携目标仍应相同。
	fixtureGit(t, dir, "switch", "-c", "same-head")
	reject("分支")
	if w := taskRequest(t, st, http.MethodPost, path+"/plans", in); w.Code != 409 || !strings.Contains(w.Body.String(), "分支") {
		t.Fatal(w.Body.String())
	}
	// 无参数及返回值。按当前分支重新授权，预览串用项目、目标变化或来源未更新时终止。
	refresh := func() {
		t.Helper()
		var fresh ReleasePlan
		if w := taskRequest(t, st, http.MethodGet, path, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &fresh) != nil ||
			fresh.ProjectID != p.ID || fresh.Target != in.Target || fresh.Source == in.Source || fresh.Branch != "same-head" {
			t.Fatal(w.Body.String())
		}
		in.Source, in.Head = fresh.Source, fresh.HeadSHA
	}
	refresh()
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "预览后变更")
	reject("HEAD")
	refresh()
	fixtureGit(t, dir, "remote", "set-url", "--push", "origin", filepath.Join(t.TempDir(), "private"))
	reject("目标")
	if fixtureGit(t, dir, "tag", "--list", "v2.2.0") != "" {
		t.Fatal("陈旧目标不应建标签")
	}
}

// TestReleaseLostResponse 通过 t（*testing.T）模拟平台已写入但响应和首次查询丢失，覆盖应用重建后的续办。
// 无返回值。真实只读 Git 服务提供附注标签，平台替身验证发布只调用一次，无法确认时禁止重发。
func TestReleaseLostResponse(t *testing.T) {
	dir := newFixtureRepo(t)
	fixtureGit(t, dir, "tag", "-a", "v3.0.0-beta.1", "-m", "已有标签")
	fixtureGit(t, dir, "update-server-info")
	server := httptest.NewServer(http.StripPrefix("/team/demo.git", http.FileServer(http.Dir(filepath.Join(dir, ".git")))))
	defer server.Close()
	st, p := collabFixture(t, dir, server.URL)
	if _, err := st.UpdateGitAccount(p.GitAccountID, GitAccountInput{Name: "模拟平台", Provider: GitProviderGitea, BaseURL: server.URL, Token: "fake-token"}); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "remote", "add", "origin", p.RepoRemote)
	path := p.ID + "/release"
	var plan ReleasePlan
	w := taskRequest(t, st, http.MethodGet, path, nil)
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil || !plan.CanRelease {
		t.Fatal(w.Body.String())
	}
	in := releaseRequest{Source: plan.Source, Head: plan.HeadSHA, Plan: release.Plan{Version: "v3.0.0-beta.1", SHA: plan.HeadSHA, Target: plan.Target, Push: true, Create: true, Draft: true, Prerelease: true, Notes: "原始说明"}}
	var posts int
	var visible, offline, moveLocalTag bool
	incompleteLookup := true
	// 输入 r（*http.Request），返回模拟响应和传输错误。草稿只能从列表看到，按标签查询始终返回 404。
	transport := rtFunc(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			posts++
			var payload map[string]any
			if json.NewDecoder(r.Body).Decode(&payload) != nil || payload["target_commitish"] != plan.HeadSHA || payload["draft"] != true {
				t.Fatal(payload)
			}
			offline = true
			return nil, errors.New("模拟响应丢失 fake-token")
		}
		if offline {
			return nil, errors.New("模拟查询断网")
		}
		if strings.Contains(r.URL.Path, "/releases/tags/") {
			reply := jsonResp(404, nil)
			if incompleteLookup {
				// 即使已收到 404 响应头，也不能用断流结果排除已有版本，更不能继续创建。
				reply.Body = io.NopCloser(io.MultiReader(reply.Body, iotest.ErrReader(io.ErrUnexpectedEOF)))
			}
			return reply, nil
		}
		if visible {
			// 在远端查询已获响应、本机写回之前替换附注标签，模拟外部工具并发改写。
			// 只修改临时库的本地引用，远端静态引用清单仍然指向原对象。
			if moveLocalTag {
				fixtureGit(t, dir, "tag", "-f", "-a", in.Version, "-m", "另一份说明")
			}
			return jsonResp(200, []any{map[string]any{"tag_name": in.Version, "name": in.Version, "body": "原始说明", "draft": true, "prerelease": true, "html_url": server.URL + "/team/demo/releases/v?secret=fake-token"}}), nil
		}
		return jsonResp(200, []any{}), nil
	})
	key := releaseDigest("projects.release.receipt.v1", in.Target, in.Version)
	denyBeforeSend := true
	// 无参数，每次请求重建模块，返回 releaseResult。执行环境出错、回显凭据或响应解码失败即终止。
	submit := func() releaseResult {
		t.Helper()
		m := NewWithStore(st)
		m.testTransport = transport
		if denyBeforeSend {
			// 接收能力名（string），返回授权状态。只读本机已提交的回执，不持事务，精确模拟落盘后连接前撤权。
			m.hostAllows = func(capability string) bool {
				receipt, err := st.releaseReceipt(key)
				if err != nil {
					t.Fatal(err)
				}
				return capability != "projects.scripts" || receipt.Platform != "pending"
			}
		}
		r := chi.NewRouter()
		m.Mount(r)
		raw, err := json.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+path+"/v2", bytes.NewReader(raw)))
		var result releaseResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &result) != nil || strings.Contains(w.Body.String(), "fake-token") {
			t.Fatal(w.Body.String())
		}
		return result
	}
	if got := submit(); got.OK || len(got.Steps) != 2 || posts != 0 || !strings.Contains(got.Error, "无法确认平台版本") {
		t.Fatal("断流的标签查询被当作版本不存在", got, posts)
	}
	incompleteLookup = false
	if got := submit(); got.OK || len(got.Steps) != 2 || posts != 0 || got.Error != errPlatformDispatchDenied.Error() {
		t.Fatal("连接前撤权仍派发或错误归类为响应丢失", got, posts)
	}
	if receipt, err := st.releaseReceipt(key); err != nil || !receipt.Remote || receipt.Platform != "" {
		t.Fatal("未派发的占位未清理或丢失已核实的标签", receipt, err)
	}
	denyBeforeSend = false
	if got := submit(); got.OK || len(got.Steps) != 2 || posts != 1 || !strings.Contains(got.Error, "待核实") {
		t.Fatal(got, posts)
	}
	offline = false
	if got := submit(); got.OK || posts != 1 || !strings.Contains(got.Error, "待核实") {
		t.Fatal(got, posts)
	}
	saved := in.Plan
	saved.ProjectID = p.ID
	// reconcile 接收原计划标识、预期响应码和期望的平台状态，没有返回值。每次重建模块，
	// 验证只读核对不能回放发布请求，错误不得泄漏凭据，未能证实时回执保持原状。
	reconcile := func(id string, status int, platform string) {
		t.Helper()
		m := NewWithStore(st)
		m.testTransport = transport
		router := chi.NewRouter()
		m.Mount(router)
		raw, err := json.Marshal(map[string]string{"id": id})
		if err != nil {
			t.Fatal(err)
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest("POST", "/projects-hub/"+path+"/reconcile", bytes.NewReader(raw)))
		rec, err := st.releaseReceipt(key)
		if err != nil || w.Code != status || rec.Platform != platform || posts != 1 || strings.Contains(w.Body.String(), "fake-token") {
			t.Fatal("核对回执异常", rec, w.Code, w.Body.String(), posts, err)
		}
	}
	reconcile(strings.Repeat("0", 64), 409, "pending")
	reconcile(saved.ID(), 409, "pending")
	visible, moveLocalTag = true, true
	original := fixtureGit(t, dir, "rev-parse", "refs/tags/"+saved.Version)
	if got := submit(); got.OK || !strings.Contains(got.Error, "本地标签") || posts != 1 {
		t.Fatal("标签漂移时错误完成", got, posts)
	}
	rec, err := st.releaseReceipt(key)
	if err != nil || rec.Platform != "pending" {
		t.Fatal("终检失败前已错误写入成功回执", rec, err)
	}
	moveLocalTag = false
	fixtureGit(t, dir, "tag", "-d", saved.Version)
	reconcile(saved.ID(), 409, "pending")
	if fixtureGit(t, dir, "tag", "--list", saved.Version) != "" {
		t.Fatal("只读核对擅自重建标签")
	}
	fixtureGit(t, dir, "update-ref", "refs/tags/"+saved.Version, original)
	reconcile(saved.ID(), 200, "done")
	reconcile(saved.ID(), 409, "done")
	for range 2 {
		if got := submit(); !got.OK || len(got.Steps) != 3 || posts != 1 || got.URL != server.URL+"/team/demo/releases/v" {
			t.Fatal(got, posts)
		}
	}
	in.Notes = "另一份计划"
	if got := submit(); got.OK || posts != 1 {
		t.Fatal(got, posts)
	}
}

// TestReleasePlatformEvidence 通过 t（*testing.T）检查三种平台已有版本的提交及说明，不发起真实外部调用。
// 无返回值。未拒绝异提交、同名不同说明或错误发布状态时失败。
func TestReleasePlatformEvidence(t *testing.T) {
	p := release.Plan{Version: "v1.0.0", SHA: strings.Repeat("a", 40), Notes: "说明", Push: true, Create: true}
	for _, provider := range []string{GitProviderGitHub, GitProviderGitea, GitProviderGitLab} {
		rr := ResolvedRemote{Provider: provider, WebURL: "https://example.invalid/team/demo"}
		v := platformVersion{Tag: p.Version, Name: p.Version, Body: p.Notes, Description: p.Notes, Draft: new(bool), Prerelease: new(bool)}
		v.Commit.ID = p.SHA
		v.URL = rr.WebURL + "-other/releases/v1.0.0"
		v.Links.Self = v.URL
		if link, err := v.verify(rr, p); err != nil || link != "" {
			t.Fatal(provider, "误用其他仓库的版本链接", err)
		}
		v.Commit.ID = strings.Repeat("b", 40)
		*v.Draft = true
		if _, err := v.verify(rr, p); err == nil {
			t.Fatal(provider, "误认异提交或草稿")
		}
		v.Commit.ID = p.SHA
		*v.Draft = false
		v.Body, v.Description = "其它", "其它"
		if _, err := v.verify(rr, p); err == nil {
			t.Fatal(provider, "误认另一版本说明")
		}
	}
}

// TestReleasePlanMigration 用 t（*testing.T）验证旧库升级、同步登记失败后续办和执行回执条件写入。
// 无返回值。旧项目丢失、异常后漏登记、同一请求重复出站、竞争请求皆占用成功或损坏快照被接受时失败。
func TestReleasePlanMigration(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:2])
	old, err := st.CreateProject(Project{Name: "旧项目"})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", migrations); err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	p := release.Plan{ProjectID: old.ID, Version: "v1.0.0", Target: strings.Repeat("a", 64), SHA: strings.Repeat("b", 40)}
	// 对同一个独立测试库模拟内核连接不可用，避免修改内核出站表，也不触发实际的后台同步。
	disconnected := &Store{db: st.db}
	if _, err := disconnected.saveReleasePlan(p); err == nil {
		t.Fatal("错误报告计划登记成功")
	}
	if created, err := st.saveReleasePlan(p); !created || err != nil {
		t.Fatal("未补登记计划", err)
	}
	if created, err := st.saveReleasePlan(p); created || err != nil {
		t.Fatal("重复登记计划", err)
	}
	entries, err := wb.ListSyncOutbox(SyncModProjects)
	if err != nil || len(entries) != 1 || entries[0].EntityID != p.ID() {
		t.Fatal("计划身份与出站不符", err)
	}
	initial := releaseReceipt{PlanID: p.ID(), Local: true, Remote: true}
	if err := st.recordReleaseReceipt("k", releaseReceipt{}, initial); err != nil {
		t.Fatal(err)
	}
	pending := initial
	pending.Platform = "pending"
	if err := st.recordReleaseReceipt("k", initial, pending); err != nil {
		t.Fatal(err)
	}
	if err := st.recordReleaseReceipt("k", initial, pending); err == nil {
		t.Fatal("过期回执能再次外发")
	}
	records, err := NewProjectsAdapter(st).ExportAll(t.Context(), syncer.ExportOpts{})
	if err != nil {
		t.Fatal(err)
	}
	_, other := openTestProjectsStore(t)
	for i, rec := range records {
		if rec.EntityType == "release_plan" {
			records[i].EntityID = "不同的计划"
		}
	}
	if _, err := NewProjectsAdapter(other).RestoreSnapshot(t.Context(), records, syncer.ApplyOpts{}); err == nil {
		t.Fatal("损坏的计划未被拒绝")
	}
	if _, err := other.GetProject(old.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("恢复失败仍提交了父项目", err)
	}
}

// TestReleasePushAckLost 使用 t（*testing.T）在真实 Git 已写入临时裸仓库后注入客户端失败。
// 无返回值。远端已完成时应通过查询确认，进程重新执行相同计划不得触发第二次推送。
func TestReleasePushAckLost(t *testing.T) {
	dir := newFixtureRepo(t)
	origin := filepath.Join(t.TempDir(), "origin.git")
	fixtureGit(t, dir, "clone", "--bare", dir, origin)
	fixtureGit(t, dir, "remote", "add", "origin", origin)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	record := filepath.Join(bin, "pushes")
	// 替身先委托真实命令，只有写入完成后才丢弃回执。环境变量按测试隔离，结束时自动复原。
	const wrapper = `#!/bin/sh
case " $* " in
 *" push "*)
   "$REAL_GIT" "$@" >/dev/null 2>&1 || exit 1
   echo lost >> "$PUSH_RECORD"
   exit 1
   ;;
 *) exec "$REAL_GIT" "$@" ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(wrapper), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REAL_GIT", realGit)
	t.Setenv("PUSH_RECORD", record)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "回执丢失", LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	path := p.ID + "/release"
	var plan ReleasePlan
	if w := taskRequest(t, st, http.MethodGet, path, nil); w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &plan) != nil {
		t.Fatal(w.Body.String())
	}
	in := releaseRequest{Source: plan.Source, Head: plan.HeadSHA, Plan: release.Plan{Version: "v2.0.1", SHA: plan.HeadSHA, Target: plan.Target, Push: true}}
	for range 2 {
		w := taskRequest(t, st, http.MethodPost, path+"/v2", in)
		var res releaseResult
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.OK || len(res.Steps) != 2 {
			t.Fatal(w.Body.String())
		}
	}
	if data, err := os.ReadFile(record); err != nil || string(data) != "lost\n" {
		t.Fatal("推送次数不符", string(data), err)
	}
}
