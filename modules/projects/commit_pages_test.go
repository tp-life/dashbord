// 提交历史分页只使用隔离的临时 Git 仓库。普通回归覆盖边界，十万条提交与跨版本比较仅在专项验收显式启用。
package projects

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// commitDataset 接收 t（*testing.T）和 count（提交数），返回独立模块、项目和日期顺序的完整对象号。
// 通过同一个导入进程生成固定时间、内容和作者，不为每条记录单独启动进程。准备失败终止，不计入交互耗时。
func commitDataset(t *testing.T, count int) (*Module, *Project, []string) {
	t.Helper()
	dir := newFixtureRepo(t)
	cmd := exec.CommandContext(t.Context(), "git", "-C", dir, "fast-import", "--quiet", "--done")
	cmd.Env = gitEnv()
	pipe, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	w := bufio.NewWriter(pipe)
	for i := range count {
		// 固定每次只改一个文件。正文标记用来发现列表不必要地加载了详情，标题在跨页时可直接定位。
		msg := fmt.Sprintf("entry %06d\n\nbody-marker\n", i)
		content := fmt.Sprintf("value %06d\n", i)
		fmt.Fprintf(w, "commit refs/heads/sample\ncommitter fixture <fixture@example.invalid> %d +0000\ndata %d\n%sM 100644 inline value.txt\ndata %d\n%s\n", 1700000000+i, len(msg), msg, len(content), content)
	}
	fmt.Fprintln(w, "done")
	if err := errors.Join(w.Flush(), pipe.Close(), cmd.Wait()); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, dir, "symbolic-ref", "HEAD", "refs/heads/sample")
	ids := strings.Fields(fixtureGit(t, dir, "rev-list", "--date-order", "HEAD"))
	if len(ids) != count {
		t.Fatalf("样本提交数 %d，预期 %d", len(ids), count)
	}
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "分页", Kind: ProjectKindCode, LocalDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	return NewWithStore(st), p, ids
}

// TestCommitPageBoundaries 接收 t（*testing.T），无返回值。项目、筛选或 HEAD 改变时拒绝拼接，旧接口仍提供正文。
func TestCommitPageBoundaries(t *testing.T) {
	m, p, ids := commitDataset(t, 103)
	router := chi.NewRouter()
	m.Mount(router)
	// request 接收 query（查询串）和 want（HTTP 状态），返回响应。测试不向真实宿主发请求。
	request := func(query string, want int) []byte {
		t.Helper()
		w := httptest.NewRecorder()
		router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/"+p.ID+"/git/log?"+query, nil))
		if w.Code != want {
			t.Fatalf("提交页响应 %d，预期 %d：%s", w.Code, want, w.Body.String())
		}
		return w.Body.Bytes()
	}
	var first, last commitPage
	raw := request("page=1", 200)
	if json.Unmarshal(raw, &first) != nil || len(first.Items) != 100 || first.Next == "" || bytes.Contains(raw, []byte("body-marker")) {
		t.Fatal("首页摘要或游标不符合预期")
	}
	query := "page=1&skip=100&cursor=" + first.Next
	if json.Unmarshal(request(query, 200), &last) != nil || len(last.Items) != 3 || last.Next != "" {
		t.Fatal("尾页数量或边界错误")
	}
	for i, row := range append(first.Items, last.Items...) {
		if row.SHA != ids[i] || row.Subject != fmt.Sprintf("entry %06d", 102-i) {
			t.Fatal("提交位置错误", i)
		}
	}
	request(query+"&author=fixture", 409)
	request(query+"&all=1", 409)
	request("page=1&skip=100", 400)
	request("page=1&path=../outside", 400)
	if !bytes.Contains(request("limit=1", 200), []byte("body-marker")) {
		t.Fatal("旧接口丢失正文")
	}
	if _, err := m.readCommitPage(t.Context(), "other", p.LocalDir, commitQuery{}, 100, first.Next); !errors.Is(err, errCommitPageChanged) {
		t.Fatal("旧游标不应跨项目复用", err)
	}
	// 当前分支未动时新增其他引用，只能使全部分支的游标失效。单分支结果仍可续读。
	var all commitPage
	if json.Unmarshal(request("page=1&all=1", 200), &all) != nil || all.Next == "" {
		t.Fatal("缺少全部分支游标")
	}
	fixtureGit(t, p.LocalDir, "branch", "other", ids[80])
	request("page=1&all=1&skip=100&cursor="+all.Next, 409)
	request(query, 200)
	fixtureGit(t, p.LocalDir, "commit", "--allow-empty", "-m", "after page")
	request(query, 409)

}

// sampleHistoryCancellation 接收 t（*testing.T）、m（模块）与 p（临时项目），无返回值。
// 等待 Git 自己报告已进入 rev-list，再取消未命中搜索。未真正启动或已提前结束时不能作为成功取消的样本。
func sampleHistoryCancellation(t *testing.T, m *Module, p *Project) {
	t.Helper()
	trace := filepath.Join(t.TempDir(), "trace.json")
	t.Setenv("GIT_TRACE2_EVENT", trace)
	ctx, cancel := context.WithTimeout(t.Context(), readTimeout)
	defer cancel()
	done := make(chan error, 1)
	// 无参协程只发送结束错误。缓冲通道保证测试提前失败时读取方离开不会阻塞回收。
	go func() {
		_, err := m.readCommitPage(ctx, p.ID, p.LocalDir, commitQuery{Query: "absent-marker"}, 0, "")
		done <- err
	}()
	tick := time.NewTicker(time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case err := <-done:
			t.Fatal("未能在命令执行期间采样取消", err)
		case <-ctx.Done():
			t.Fatal("等待 Git 进入历史遍历超时")
		case <-tick.C:
			raw, err := os.ReadFile(trace)
			if err != nil || !bytes.Contains(raw, []byte(`"name":"rev-list"`)) {
				continue
			}
			started := time.Now()
			cancel()
			if err := waitCheck(t, done); !errors.Is(err, context.Canceled) {
				t.Fatal("取消未返回预期终态", err)
			}
			t.Logf("取消至历史遍历退出=%v", time.Since(started))
			return
		}
	}
}

// TestCommitHistoryLoad 接收 t（*testing.T），无返回值。逐项核对整条历史，抽取一百对远距离提交比较。
// 必须取得全部样本才输出分位数，超时、错序、重复、遗漏、错误命中或无法取消均终止采样。
func TestCommitHistoryLoad(t *testing.T) {
	if os.Getenv("PROJECTS_HISTORY_SAMPLE") != "1" {
		t.Skip("十万条提交只在历史专项验收生成")
	}
	m, p, ids := commitDataset(t, 100000)
	var pages, comparisons []time.Duration
	cursor := ""
	for skip := 0; skip < len(ids); skip += commitPageSize {
		ctx, cancel := context.WithTimeout(t.Context(), readTimeout)
		start := time.Now()
		page, err := m.readCommitPage(ctx, p.ID, p.LocalDir, commitQuery{}, skip, cursor)
		pages = append(pages, time.Since(start))
		cancel()
		if err != nil || len(page.Items) != commitPageSize || (page.Next == "") != (skip+commitPageSize == len(ids)) {
			t.Fatal("提交页异常", skip, err)
		}
		for i, item := range page.Items {
			if ids[skip+i] != item.SHA || item.Body != "" {
				t.Fatal("提交号或正文范围不符", skip+i)
			}
		}
		cursor = page.Next
	}
	for i := range 100 {
		in := compareRequest{Base: repository.CompareEnd{Kind: "commit", Ref: ids[len(ids)-1-i]}, Target: repository.CompareEnd{Kind: "commit", Ref: ids[i]}}
		ctx, cancel := context.WithTimeout(t.Context(), readTimeout)
		start := time.Now()
		view, err := compareInventory(ctx, p.LocalDir, p, in)
		comparisons = append(comparisons, time.Since(start))
		cancel()
		if err != nil || view.Base != in.Base.Ref || view.Target != in.Target.Ref || len(view.Items) != 1 || view.Items[0].Path != "value.txt" || view.Items[0].Status != "M" {
			t.Fatal("比较清单不符", i, err)
		}
	}
	// 子测试退出后撤销 Git 跟踪设置。随后在同一模块重新读第一页，检查取消没有破坏后续请求。
	if !t.Run("cancel", func(t *testing.T) { sampleHistoryCancellation(t, m, p) }) {
		return
	}
	first, err := m.readCommitPage(t.Context(), p.ID, p.LocalDir, commitQuery{}, 0, "")
	if err != nil || len(first.Items) != 100 || first.Items[0].SHA != ids[0] {
		t.Fatal("取消后重新读取失败", err)
	}
	// report 接收名称和非空的完整样本，保留原序并在副本上按最近秩统计，无返回或错误。
	report := func(name string, raw []time.Duration) {
		sorted := slices.Clone(raw)
		slices.Sort(sorted)
		t.Logf("%s 原始=%v P50=%v P95=%v 最大=%v", name, raw, sorted[len(raw)/2-1], sorted[len(raw)*95/100-1], sorted[len(raw)-1])
	}
	report("顺序分页", pages)
	report("比较清单", comparisons)
}
