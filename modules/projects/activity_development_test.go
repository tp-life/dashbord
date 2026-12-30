// 研发检索只读项目自有的任务与关联。夹具不需要本地仓库、平台账号或其他业务模块。
package projects

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// TestActivityDevelopment 接收 t（临时数据库测试上下文），无返回值。引用泄漏、跨来源重复或同刻翻页跳项均失败。
func TestActivityDevelopment(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "研发检索"})
	if err != nil {
		t.Fatal(err)
	}
	const object = "12490012-4500-8123-8011-0123456789ab"
	refs := []string{
		"branch:feature/private-name",
		"commit:" + strings.Repeat("a", 40),
		"ci:" + object + ":https://ci.example/org/repo/runs/128",
		"review:" + object + ":https://git.example/org/repo/pull/42",
	}
	for i := 0; i < activityPageSize; i++ {
		refs = append(refs, fmt.Sprintf("branch:topic/batch-%02d", i))
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "人工确认", DevelopmentEdit: refs})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	req := activityRequest{Scope: "project", Source: "development", Merged: true}
	// 同一任务下的多个引用共用修改时间。每一行都必须能作为归并页的截断点，不允许按任务去重。
	seen := map[string]bool{}
	for n := 0; n < 2; n++ {
		hits, err := st.localActivity(ctx, p.ID, req)
		if err != nil {
			t.Fatal(err)
		}
		page, err := req.page(p.ID, hits)
		if err != nil || len(page.After) != len(page.Items) {
			t.Fatal("缺少行游标", err)
		}
		for _, hit := range page.Items {
			if hit.Task != task.ID || hit.Project != p.ID || !strings.HasPrefix(hit.ID, task.ID+":") || seen[hit.ID] || strings.Contains(hit.ID, ":review:") {
				t.Fatal("来源重复或错配", hit)
			}
			seen[hit.ID] = true
		}
		raw, err := json.Marshal(page)
		if err != nil || strings.Contains(string(raw), "https://") || strings.Contains(string(raw), "private-name") {
			t.Fatal("返回了原始目标", err)
		}
		if n == 0 && page.Next == "" {
			t.Fatal("缺少第二页")
		}
		req.Cursor = page.Next
	}
	if len(seen) != len(refs)-1 {
		t.Fatal("关联数量错误", len(seen))
	}
	// 不会向平台发请求。两类来源可以共享平台对象形状，仍按不同的类别和完整身份区分。
	for _, tc := range []struct{ source, query, kind string }{
		{"review", "pull/42", "review"}, {"development", "runs/128", "ci"}, {"development", "feature/private", "branch"}, {"development", "aaaaaaaaaaa", "commit"},
	} {
		hits, err := st.localActivity(ctx, p.ID, activityRequest{Scope: "project", Source: tc.source, Query: tc.query})
		if err != nil || len(hits) != 1 || !strings.HasPrefix(hits[0].ID, task.ID+":"+tc.kind+":") {
			t.Fatal(tc, hits, err)
		}
	}
	// 单语句模拟收到更高版本的解除记录，无并发写入。即使按任务标题搜索，也不能把墓碑当成可导航结果。
	if _, err = st.db.Exec(`UPDATE projects_tasks SET work_json=json_set(work_json,'$.development."ci:`+object+`"',json('{"version":2}')) WHERE id=?`, task.ID); err != nil {
		t.Fatal(err)
	}
	hits, err := st.localActivity(ctx, p.ID, activityRequest{Scope: "project", Source: "development", Query: "人工确认"})
	if err != nil || len(hits) != activityPageSize+1 {
		t.Fatal("解除后未能读取其他引用", err)
	}
	for _, hit := range hits {
		if strings.Contains(hit.ID, ":ci:") {
			t.Fatal("已解除的运行仍可查询")
		}
	}
	hits, err = st.localActivity(ctx, p.ID, activityRequest{Scope: "project", Source: "development", Query: "runs/128"})
	if err != nil || len(hits) != 0 {
		t.Fatal("已解除的运行仍能按目标查出", err)
	}
}

// TestActivityExactIssueNumber 接收 t（临时测试环境），无返回值。纯议题编号不得误命中更长的数字或同名标题。
func TestActivityExactIssueNumber(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "编号"})
	if err != nil {
		t.Fatal(err)
	}
	for _, number := range []int{12, 123} {
		task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "修复 #12"})
		if err != nil {
			t.Fatal(err)
		}
		// 仅预置检索所用的本地投影。隔离库无并发编辑，不发起真实平台绑定。
		if _, err = st.db.Exec(`UPDATE projects_tasks SET work_json=json_object('issue',json_object('number',?)) WHERE id=?`, number, task.ID); err != nil {
			t.Fatal(err)
		}
	}
	hits, err := st.localActivity(t.Context(), p.ID, activityRequest{Scope: "project", Source: "issue", Query: "#12"})
	if err != nil || len(hits) != 1 || !strings.HasPrefix(hits[0].Title, "#12 · ") {
		t.Fatal("议题编号误命中", hits, err)
	}
}
