// 本机运行活动用例只向隔离模块写入模拟进程索引，不执行脚本、不读取真实日志，也不需要外部仓库或账号。
package projects

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestScriptActivityScope 接收 t（*testing.T），无返回值。权限入口混用、跨项目命中、旧绑定与隐藏字段泄露均失败。
func TestScriptActivityScope(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	p, err := st.CreateProject(Project{Name: "运行核对", LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	other, err := st.CreateProject(Project{Name: "其他项目", LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 30, 15, 59, 0, 0, time.UTC)
	finish := start.Add(time.Minute)
	// add 将 id（运行标识）、name（显示名称）与 owner（所属项目）放入两个内存索引，返回可修改的隔离记录。
	// 用例不启动进程或异步协程，只在两次请求之间修改状态，无并发写。
	add := func(id, name string, owner *Project) *ScriptRun {
		r := &ScriptRun{binding: owner.LocalDir, RunInfo: RunInfo{ID: id, ProjectID: owner.ID, Name: name, Status: "running", StartedAt: start,
			Command: "unlisted-command", Worktree: "unlisted-tree", Dir: "unlisted-dir"}, buf: []byte("unlisted-output")}
		m.runs.byID[id] = r
		m.runs.list[owner.ID] = append(m.runs.list[owner.ID], r)
		return r
	}
	check := add("check", "Smoke", p)
	check.LocalCI = "push"
	add("nested", "工作流步骤", p).Workflow = true
	add("changed", "旧绑定", p).binding = other.LocalDir
	add("foreign", "其他项目", other)
	add("sensitive", "TOKEN=hidden-title", p)
	req := activityRequest{Scope: "project", Source: "script", Merged: true}
	if got := aiPost(t, m, p.ID+"/activity/query", req); got.Code != 403 {
		t.Fatal("普通检索绕开脚本入口", got.Code)
	}
	route := p.ID + "/activity/scripts"
	// 没有命中的查询也应明确回显原窗口，且不能在回执中保留用户输入的检索词。
	const token = "68fd5328-64ce-426c-b902-969cea6d2382"
	query := map[string]string{"scope": "project", "source": "script", "request_id": token, "query": "private-filter"}
	empty := aiPost(t, m, route, query)
	var receipt struct {
		activityPage
		Project   string `json:"project_id"`
		RequestID string `json:"request_id"`
		Source    string `json:"source"`
		Scope     string `json:"scope"`
	}
	if empty.Code != 200 || json.Unmarshal(empty.Body.Bytes(), &receipt) != nil || receipt.RequestID != token || receipt.Project != p.ID ||
		receipt.Source != "script" || receipt.Scope != "project" || receipt.Items == nil || len(receipt.Items) != 0 || strings.Contains(empty.Body.String(), query["query"]) {
		t.Fatal("空页回执归属有误", empty.Body)
	}
	query["request_id"] = "invalid"
	if got := aiPost(t, m, route, query); got.Code != 400 {
		t.Fatal("接受了无效请求号", got.Code)
	}
	// read 接收当前请求，返回授权分页。错误状态或载荷含原始运行字段时终止。
	read := func(q activityRequest) activityPage {
		t.Helper()
		got := aiPost(t, m, route, q)
		var page activityPage
		if got.Code != 200 || json.Unmarshal(got.Body.Bytes(), &page) != nil || page.Items == nil {
			t.Fatal("运行检索失败", got.Body)
		}
		for _, bad := range []string{"unlisted-", "hidden-title", p.LocalDir, "旧绑定", "工作流步骤"} {
			if strings.Contains(got.Body.String(), bad) {
				t.Fatal("泄露非检索字段", bad)
			}
		}
		return page
	}
	if page := read(req); len(page.Items) != 2 || len(page.After) != 2 || page.Items[0].ID != "check" || !strings.Contains(page.Items[0].Title, "推送前检查") || !strings.Contains(page.Items[1].Title, "名称已隐藏") {
		t.Fatal("本机范围不符", page)
	}
	req.Scope = "all"
	if page := read(req); len(page.Items) != 3 {
		t.Fatal("全部项目范围错误", page)
	}
	req.Scope = "group"
	if got := aiPost(t, m, route, req); got.Code != 409 {
		t.Fatal("无效项目组扩展了授权范围")
	}
	req.Scope = "project"
	for _, hidden := range []string{"hidden-title", "unlisted", "工作流步骤", "其他项目", "旧绑定"} {
		req.Query = hidden
		if len(read(req).Items) != 0 {
			t.Fatal("可以按隐藏字段探测运行", hidden)
		}
	}
	req.Query = "smoke"
	req.From, req.To = &start, &finish
	if page := read(req); len(page.Items) != 1 || !page.Items[0].At.Equal(start) {
		t.Fatal("启动时间左边界错误", page)
	}
	check.Status, check.FinishedAt, check.TimedOut = "error", &finish, true
	if len(read(req).Items) != 0 {
		t.Fatal("结束时间落在右边界仍命中")
	}
	req.From, req.To = &finish, nil
	if page := read(req); len(page.Items) != 1 || !strings.Contains(page.Items[0].Title, "超时失败") {
		t.Fatal("未按终态替换原记录", page)
	}
	delete(m.runs.byID, check.ID)
	if len(read(req).Items) != 0 {
		t.Fatal("返回已淘汰的运行")
	}
}

// TestScriptActivityPages 接收 t（*testing.T），无返回值。纳秒精度相同的运行翻页重复、错序或跨用位置时失败。
func TestScriptActivityPages(t *testing.T) {
	_, st := openTestProjectsStore(t)
	m := NewWithStore(st)
	p, err := st.CreateProject(Project{Name: "同时运行", LocalDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC()
	// 模拟不同命令同时运行，倒序索引不能影响排序。所有登记只在发起请求前进行。
	for i := activityPageSize + 2; i > 0; i-- {
		id := fmt.Sprintf("run-%02d", i)
		row := &ScriptRun{binding: p.LocalDir, RunInfo: RunInfo{ID: id, ProjectID: p.ID, Name: id, Status: "running", StartedAt: at}}
		m.runs.byID[id] = row
		m.runs.list[p.ID] = append(m.runs.list[p.ID], row)
	}
	req := activityRequest{Scope: "project", Source: "script", Merged: true}
	hits, err := m.scriptActivity(t.Context(), p.ID, req)
	if err != nil {
		t.Fatal(err)
	}
	page, err := req.page(p.ID, hits)
	if err != nil || len(page.After) != activityPageSize || page.Next == "" || page.Items[0].ID != "run-01" {
		t.Fatal("首屏位置错误", err, page)
	}
	req.Cursor = page.After[18]
	next, err := m.scriptActivity(t.Context(), p.ID, req)
	if err != nil || len(next) != 3 || next[0].ID != "run-20" || next[2].ID != "run-22" {
		t.Fatal("合并时间线丢失未展示行", err, next)
	}
	req.Scope = "all"
	if _, err = m.scriptActivity(t.Context(), p.ID, req); err == nil {
		t.Fatal("跨范围沿用游标")
	}
}
