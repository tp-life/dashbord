// CI 轮询使用独立项目库与内存响应，验证旧库升级、观察范围和取消传播，不访问真实平台。
package projects

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// TestCIWatchMigration 接收 t（*testing.T），无返回值。升级后漏掉有效绑定、解密无关字段、扫描全表或产生同步出站时失败。
func TestCIWatchMigration(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:38])
	// 该临时旧库没有并发访问。各行独立插入，故意保留旧地址、损坏的部署字段及已回收父项，仅供读取测试。
	for _, item := range []struct {
		id, repo, batch string
		archived        bool
	}{
		{"active", "https://github.com/team/app.git?legacy=1", "", false},
		{"empty", "", "", false},
		{"archived", "team/old", "", true},
		{"recycled", "team/gone", `{"recycled_at":"2026-01-01T00:00:00Z"}`, false},
		{"invalid", "../bad/repo", "", false},
	} {
		_, err := st.db.Exec(`INSERT INTO projects_items
 (id,name,slug,github_repo,repo_remote,git_account_id,lifecycle_json,archived,default_docker_config_json,created_at,updated_at)
 VALUES(?1,?1,?1,?2,'https://fake:secret@github.com/team/app.git?token=fake','bound',?3,?4,'{',CURRENT_TIMESTAMP,CURRENT_TIMESTAMP)`,
			item.id, item.repo, item.batch, item.archived)
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := wb.MigrateModule(SyncModProjects, migrations); err != nil {
		t.Fatal(err)
	}
	got, err := st.ciTargets(t.Context())
	want := ciTarget{id: "active", name: "active", repo: "team/app", remote: "https://github.com/team/app.git", account: "bound"}
	if err != nil || len(got) != 1 || got[0] != want {
		t.Fatal("轮询目标范围或旧地址清洗不符", err)
	}
	checkSyncOutboxEmpty(t, st)
	// 单次查询计划不执行网络操作。旧数据中未绑定项目占多数时，不能靠全表扫描后排序来满足顺序。
	rows, err := st.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+ciTargetsSQL)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	indexed := false
	for rows.Next() {
		var id, parent, aux int
		var detail string
		if err := rows.Scan(&id, &parent, &aux, &detail); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(detail, "TEMP B-TREE") {
			t.Fatal("轮询额外排序", detail)
		}
		indexed = indexed || strings.Contains(detail, "projects_ci_watch")
	}
	if err := rows.Err(); err != nil || !indexed {
		t.Fatal("未使用 CI 绑定索引", err)
	}
}

// TestCIWatchCancellation 接收 t（*testing.T），无返回值。取消后发布晚到响应、跳过下一轮或空闲重复请求时失败。
func TestCIWatchCancellation(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "观察取消"})
	if err != nil {
		t.Fatal(err)
	}
	repo := "team/demo"
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{GithubRepo: &repo}); err != nil {
		t.Fatal(err)
	}
	m := NewWithStore(st)
	m.gh.auth.fixed = "test"
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	calls := 0
	// 传输回调接收 req（*http.Request），返回一次成功应答和空错误。在首次应答前取消，确定性模拟停用与成功响应相遇。
	m.gh.http = &http.Client{Transport: rtFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			cancel()
			if req.Context().Err() == nil {
				t.Fatal("模块取消未传到平台请求")
			}
		}
		return jsonResp(200, map[string]any{"workflow_runs": []WorkflowRun{}}), nil
	})}
	m.pollAllCI(ctx)
	if calls != 1 || len(m.ci.pending) != 0 || m.ci.by[p.ID] != nil {
		t.Fatal("已取消的观察写入缓存或遗留登记")
	}
	m.pollAllCI(t.Context())
	m.pollAllCI(t.Context())
	if calls != 2 || m.ci.by[p.ID] == nil || m.ci.by[p.ID].err != "" {
		t.Fatal("取消后未能恢复或忽略空闲轮询间隔")
	}
}
