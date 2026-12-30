// 概览回归只使用临时项目和本模块的路由，确保不依赖部署、日程或其他服务。
package projects

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
)

// TestProjectDevelopment 接收测试上下文，验证空数据、跨日排序、数量上限、归档及进度。
// 无返回值，查询失败、正文泄漏或导航标识不符均使测试失败。
func TestProjectDevelopment(t *testing.T) {
	_, st := openTestProjectsStore(t)
	r := chi.NewRouter()
	NewWithStore(st).mountPlan(r)
	// read 无参数，读取真实 HTTP 响应并解码。请求或脱敏断言失败时终止测试。
	read := func() developmentSummary {
		t.Helper()
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/development", nil))
		var out developmentSummary
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || strings.Contains(w.Body.String(), "private-body") || out.Tasks == nil || out.Milestones == nil {
			t.Fatalf("摘要响应异常 %d %s", w.Code, w.Body.String())
		}
		return out
	}
	if out := read(); len(out.Tasks)+len(out.Milestones) != 0 {
		t.Fatal("空项目出现计划")
	}
	p, err := st.CreateProject(Project{Name: "demo"})
	if err != nil {
		t.Fatal(err)
	}
	today := time.Date(2026, 12, 29, 0, 0, 0, 0, time.FixedZone("UTC+8", 8*3600))
	tomorrow := today.AddDate(0, 0, 1)
	for i := 0; i < 8; i++ {
		due := today.AddDate(0, 0, i)
		ms, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "目标", Description: "private-body", DueAt: &due})
		if err != nil {
			t.Fatal(err)
		}
		for _, status := range []string{TaskDone, TaskTodo} {
			if _, err := st.CreateTask(Task{ProjectID: p.ID, MilestoneID: ms.ID, Status: status, Title: "到期", Description: "private-body", DueAt: &due, AllDay: true}); err != nil {
				t.Fatal(err)
			}
		}
	}
	doing, err := st.CreateTask(Task{ProjectID: p.ID, Title: "继续", Status: TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	out, err := st.development(t.Context(), tomorrow)
	if err != nil || len(out.Tasks) != 6 || len(out.Milestones) != 5 || out.Tasks[0].DueAt == nil || !out.Tasks[0].DueAt.Equal(today) || out.Tasks[1].ID != doing.ID || out.Tasks[2].DueAt == nil || !out.Tasks[2].DueAt.Equal(tomorrow) {
		t.Fatalf("跨日优先级或摘要数量错误 %+v %v", out, err)
	}
	for _, ms := range read().Milestones {
		if ms.Total != 2 || ms.Done != 1 || ms.ProjectID != p.ID || ms.ProjectName != p.Name || ms.DueAt == nil {
			t.Fatalf("进度或导航错误 %+v", ms)
		}
	}
	archived := true
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	if out := read(); len(out.Tasks)+len(out.Milestones) != 0 {
		t.Fatal("归档后仍显示计划")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := st.development(ctx, tomorrow); err == nil {
		t.Fatal("取消读取被误报成功")
	}
}

// BenchmarkProjectDevelopment 接收基准上下文，测量计划摘要的数据库查询、投影和 JSON 编码。
// 无返回值，夹具、读取、数量断言或序列化错误立即终止，避免把空结果误判为性能改进。
func BenchmarkProjectDevelopment(b *testing.B) {
	for _, size := range []int{1000, 10000, 100000} {
		// 每个规模独立建库。参数 b 控制采样和分配统计，建库不计时，异常由子基准报告。
		b.Run(fmt.Sprintf("tasks_%d", size), func(b *testing.B) {
			_, st := openTestProjectsStore(b)
			p, err := st.CreateProject(Project{Name: "研发概览"})
			if err != nil {
				b.Fatal(err)
			}
			// 单线程夹具无同步出站。按五个里程碑均分数据，每条插入语句原子执行，不需要额外事务。
			for i := 0; i < 5; i++ {
				ms, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: fmt.Sprintf("目标%d", i)})
				if err != nil {
					b.Fatal(err)
				}
				_, err = st.db.Exec(`WITH RECURSIVE seq(n) AS (VALUES(1) UNION ALL SELECT n+1 FROM seq WHERE n<?)
					INSERT INTO projects_tasks(id,project_id,milestone_id,number,title,description,status,created_at,updated_at)
					SELECT 'task-'||(n+?),?,?,n+?,'任务'||n,printf('%0256d',n),
					CASE WHEN n%4=0 THEN 'done' ELSE 'todo' END, '2026-01-01 00:00:00','2026-01-01 00:00:00' FROM seq`,
					size/5, i*size/5, p.ID, ms.ID, i*size/5)
				if err != nil {
					b.Fatal(err)
				}
			}
			tomorrow := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
			var payload int
			b.ReportAllocs()
			for b.Loop() {
				value, err := st.development(b.Context(), tomorrow)
				if err != nil || len(value.Tasks) != 6 || len(value.Milestones) != 5 || value.Milestones[0].Total != size/5 {
					b.Fatalf("摘要不完整 %v", err)
				}
				raw, err := json.Marshal(value)
				if err != nil {
					b.Fatal(err)
				}
				payload = len(raw)
			}
			b.ReportMetric(float64(payload), "payload-B")
		})
	}
}

// TestProjectDevelopmentMigration 接收测试上下文，验证 v3 升级与分组排序等价性，无返回值。
// 在同一临时库内构造混合状态和日期的计划，升级丢失任务、改变导航优先级或产生出站时失败。
func TestProjectDevelopmentMigration(t *testing.T) {
	migrations := (&Module{}).Migrations()
	wb, st := openProjectsAt(t, migrations[:3])
	boundary := time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 3; i++ {
		p, err := st.CreateProject(Project{Name: fmt.Sprintf("旧项目%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		// 首个项目的到期任务占满候选位后再归档，若先截取再过滤，升级后的结果就会缺项。
		for j := 0; j < 18; j++ {
			due := boundary.Add(time.Duration(j-1) * time.Hour)
			if i == 0 {
				due = due.AddDate(0, 0, -3)
			}
			task := Task{ProjectID: p.ID, Title: "候选", DueAt: &due, Status: []string{TaskTodo, TaskDoing, TaskDone}[j%3], Priority: j % 4}
			if j > 9 {
				task.DueAt = nil
			}
			// 直接按 v3 结构写入测试行。新读模型依赖后续迁移，不能用于构造升级前的数据。
			if _, err := st.db.Exec(`INSERT INTO projects_tasks(id,project_id,number,title,due_at,status,priority,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?)`, fmt.Sprintf("legacy-%d-%d", i, j), p.ID, j+1, task.Title, timeArg(task.DueAt), task.Status, task.Priority, boundary, boundary.Add(time.Duration(j)*time.Second)); err != nil {
				t.Fatal(err)
			}
		}
		if i == 0 {
			// v3 没有可见项目视图，使用旧版字段直接构造归档数据，测试独占数据库。
			if _, err := st.db.Exec("UPDATE projects_items SET archived=1 WHERE id=?", p.ID); err != nil {
				t.Fatal(err)
			}
		}
	}
	// 独占测试库，无并发写入。先按原始全量排序固定期望，在升级前关闭游标，避免占用迁移所需的连接。
	rows, err := st.db.Query(`SELECT t.id FROM projects_tasks t JOIN projects_items p ON p.id=t.project_id
		WHERE p.archived=0 AND t.status!='done'
		ORDER BY CASE WHEN t.due_at<? THEN 0 WHEN t.status='doing' THEN 1 ELSE 2 END,
			t.due_at IS NULL,t.due_at,t.priority DESC,t.updated_at DESC,t.id LIMIT 6`, boundary)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var want []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		want = append(want, id)
	}
	if err := rows.Err(); err != nil || len(want) != 6 {
		t.Fatal(err, want)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	if err := wb.MigrateModule("projects", migrations); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := st.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type='index' AND name IN ('idx_projects_tasks_milestone_status','idx_projects_tasks_focus')`).Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if err := st.db.QueryRow("SELECT count(*) FROM projects_tasks").Scan(&count); err != nil || count != 54 {
		t.Fatal(count, err)
	}
	out, err := st.development(t.Context(), boundary)
	if err != nil || len(out.Tasks) != len(want) {
		t.Fatal(out, err)
	}
	for i, item := range out.Tasks {
		if item.ID != want[i] {
			t.Fatalf("第 %d 条错位 %s %s", i, item.ID, want[i])
		}
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
}

// TestEmptyProjectAndResume 接收 t（测试上下文），覆盖无仓库创建、同一表单重试与计划定位，无返回值。
// 使用临时项目库和真实模块路由，发现重复写入、错误项目标题、正文泄露或越权执行参数时终止。
func TestEmptyProjectAndResume(t *testing.T) {
	_, st := openTestProjectsStore(t)
	r := chi.NewRouter()
	NewWithStore(st).mountPlan(r)
	// post 接收路径和请求体（string）、预期状态码（int）及解码目标（可空指针），无返回值。
	// 未挂载任何本机服务，摘要须保留未知状态。响应不应暴露编辑器以外的计划正文。
	post := func(path, body string, code int, result any) {
		t.Helper()
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/projects-hub/"+path, strings.NewReader(body)))
		if rec.Code != code || strings.Contains(rec.Body.String(), "private-body") {
			t.Fatalf("%s 返回 %d %s", path, rec.Code, rec.Body.String())
		}
		if result != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), result); err != nil {
				t.Fatal(err)
			}
		}
	}
	const input = `{"name":"  空项目  ","operation_id":"47bd30d6-8376-4bc5-a292-e8651e9afff2","kind":"deploy","local_dir":"/private","build_command":"ignored"}`
	var first, retry, other Project
	post("empty", input, http.StatusCreated, &first)
	post("empty", input, http.StatusOK, &retry)
	post("empty", strings.Replace(input, "空项目", "改名", 1), http.StatusConflict, nil)
	post("empty", strings.Replace(input, "47bd30d6", "67bd30d6", 1), http.StatusCreated, &other)
	if first.ID == "" || first.ID != retry.ID || first.ID == other.ID || first.Name != "空项目" ||
		first.Kind != ProjectKindCode || first.LocalDir != "" || first.BuildCommand != "" || first.Slug == other.Slug {
		t.Fatalf("空项目创建或重试错误 %+v %+v %+v", first, retry, other)
	}
	task, err := st.CreateTask(Task{ProjectID: first.ID, Title: "下一步", Description: "private-body", Status: TaskDoing})
	if err != nil {
		t.Fatal(err)
	}
	ms, err := st.CreateMilestone(Milestone{ProjectID: first.ID, Title: "交付", Description: "private-body", Done: true})
	if err != nil {
		t.Fatal(err)
	}
	// locate 用项目、引用（string）及预期状态码（int）请求单项目摘要，返回响应。格式错误由 post 终止测试。
	locate := func(id, ref string, status int) resumeSummary {
		t.Helper()
		var out resumeSummary
		post("development/resume", fmt.Sprintf(`{"project_id":%q,"ref":%q}`, id, ref), status, &out)
		return out
	}
	ref := "task:" + task.ID
	if out := locate(first.ID, ref, 200); out.Ref != ref || out.Title != task.Title || out.Number != task.Number || out.Services != nil || out.Done {
		t.Fatalf("任务摘要错误 %+v", out)
	}
	if out := locate(first.ID, "milestone:"+ms.ID, 200); !out.Done || out.Title != ms.Title || out.Number != 0 {
		t.Fatalf("里程碑摘要错误 %+v", out)
	}
	if out := locate(other.ID, ref, 200); out.ProjectID != other.ID || out.Ref != "" || out.Title != "" {
		t.Fatalf("读取到其他项目的计划 %+v", out)
	}
	locate(first.ID, "script:run", 400)
	archived := true
	if _, err := st.UpdateProjectMeta(first.ID, ProjectMeta{Archived: &archived}); err != nil {
		t.Fatal(err)
	}
	locate(first.ID, ref, 404)
	post("empty", input, http.StatusConflict, nil)
}

// TestListActivity 接收 t（*testing.T，独立项目库），无返回值。跨项目截断、误选状态或输出正文时失败。
// 样本仅串行写入临时库，核对列表调用不需要为每个项目读取任务详情。
func TestListActivity(t *testing.T) {
	_, st := openTestProjectsStore(t)
	router := chi.NewRouter()
	NewWithStore(st).Mount(router)
	for i := 0; i < 8; i++ {
		p, err := st.CreateProject(Project{Name: fmt.Sprintf("list-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		for _, status := range []string{TaskDoing, TaskDone, TaskTodo} {
			if _, err = st.CreateTask(Task{ProjectID: p.ID, Status: status, Title: status, Description: "private-body"}); err != nil {
				t.Fatal(err)
			}
		}
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/projects-hub/list-activity", nil))
	var rows []listActivity
	if w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(w.Body.Bytes(), &rows) != nil ||
		len(rows) != 8 || strings.Contains(w.Body.String(), "private-body") {
		t.Fatal("任务摘要范围或投影错误")
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if seen[row.ProjectID] || row.Title != TaskDoing || row.UpdatedAt.IsZero() {
			t.Fatal("重复项目或错误的任务状态")
		}
		seen[row.ProjectID] = true
	}
}
