// 计划活动的分页样本只使用临时项目库。日常回归用百行数据，百万行造数与耗时采集留给阶段联验。
package projects

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// planHistoryFixture 保存两个时刻、两个项目形成的四段有序事件。标识按排序后的位置分配，便于发现跨段跳项。
type planHistoryFixture struct {
	store      *Store
	owners     [2]string
	tasks      [2]string
	group      string
	start, end time.Time
	size       int
}

// planHistory 接收 t（测试环境）和 size（每个项目每个时刻的事件数），返回独立样本。建库、造数失败即停止。
// 独占临时库，先通过业务入口创建关联对象，再在一个事务中替换本机流水，避免将逐行提交时间算入读取。
func planHistory(t *testing.T, size int) planHistoryFixture {
	t.Helper()
	_, s := openTestProjectsStore(t)
	f := planHistoryFixture{store: s, size: size, start: time.Unix(1800000000, 123456789).UTC()}
	f.end = f.start.Add(time.Nanosecond)
	for i := range f.owners {
		p, err := s.CreateProject(Project{Name: fmt.Sprintf("history-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		f.owners[i] = p.ID
	}
	slices.Sort(f.owners[:])
	for i, id := range f.owners {
		task, err := s.CreateTask(Task{ProjectID: id, Title: fmt.Sprintf("source-%d", i)})
		if err != nil {
			t.Fatal(err)
		}
		f.tasks[i] = task.ID
	}
	group, err := s.changeGroup(t.Context(), groupCommand{Action: "create", Name: "仅包含首个项目"})
	if err != nil {
		t.Fatal(err)
	}
	f.group = group
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err = tx.Exec("UPDATE projects_items SET group_id=? WHERE id=?", group, f.owners[0]); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec("DELETE FROM projects_plan_activity"); err != nil {
		t.Fatal(err)
	}
	// 时间由数据库驱动按生产格式绑定，不能使用 SQLite 的秒级日期函数丢掉相邻的纳秒。
	for i, at := range []time.Time{f.end, f.start} {
		for j, id := range f.owners {
			_, err = tx.Exec(`WITH RECURSIVE seq(n) AS (VALUES(0) UNION ALL SELECT n+1 FROM seq WHERE n+1<?)
 INSERT INTO projects_plan_activity(id,project_id,task_id,summary,at)
 SELECT printf('event-%07d',?+n),?,?, '调整状态',? FROM seq`, size, (2*i+j)*size, id, f.tasks[j], at)
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return f
}

// item 接收 n（从零开始的全局顺序），返回预期的原始导航位置，无错误。只用于有效样本下标。
func (f planHistoryFixture) item(n int) activityItem {
	owner := n / f.size % 2
	at := f.end
	if n >= 2*f.size {
		at = f.start
	}
	return activityItem{ID: fmt.Sprintf("event-%07d", n), Project: f.owners[owner], Task: f.tasks[owner], At: &at}
}

// TestPlanActivitySegments 接收 t（测试环境），无返回值。实际翻到最后一页并核对每个位置，漏项、重复或范围扩大即失败。
func TestPlanActivitySegments(t *testing.T) {
	f := planHistory(t, 25)
	for _, c := range []struct {
		scope, query string
		from, to     *time.Time
		blocks       []int
	}{
		{"all", "", nil, nil, []int{0, 1, 2, 3}},
		{"project", "", nil, nil, []int{0, 2}},
		{"group", "", nil, nil, []int{0, 2}},
		{"all", "SOURCE-1", nil, nil, []int{1, 3}},
		{"all", "", &f.start, &f.end, []int{2, 3}},
		{"all", "", &f.end, nil, []int{0, 1}},
	} {
		req := activityRequest{Source: "plan", Scope: c.scope, Query: c.query, From: c.from, To: c.to}
		total := len(c.blocks) * f.size
		for offset := 0; offset < total; offset += activityPageSize {
			rows, err := f.store.localActivity(t.Context(), f.owners[0], req)
			if err != nil {
				t.Fatal(c.scope, err)
			}
			page, err := req.page(f.owners[0], rows)
			if err != nil || len(page.Items) != min(total-offset, activityPageSize) || (page.Next != "") != (offset+activityPageSize < total) {
				t.Fatal(c.scope, offset, len(rows), err)
			}
			for i, hit := range page.Items {
				n := offset + i
				want := f.item(c.blocks[n/f.size]*f.size + n%f.size)
				if hit.At == nil || compareTimedActivity(hit, want) != 0 || hit.Task != want.Task || hit.Milestone != "" {
					t.Fatal(c.scope, n, hit, want)
				}
			}
			req.Cursor = page.Next
		}
	}
}

// checkPlanIndex 接收 t（测试环境）、req（检索条件）及 pos（深页锚点）。无返回值，查询计划未用预期索引或需要临时排序即失败。
// 只读解释不执行原查询，单独关闭行集后再采样，以免占用唯一连接或污染计时。
func (f planHistoryFixture) checkPlanIndex(t *testing.T, req activityRequest, pos activityPosition) {
	t.Helper()
	owner, index := f.owners[0], "projects_plan_activity_owner"
	if req.Scope != "project" {
		owner, index = f.group, "projects_plan_activity_time"
	}
	for _, same := range []bool{true, false} {
		query, args, err := planPageSQL(req, owner, pos, same, activityPageSize+1)
		if err != nil {
			t.Fatal(err)
		}
		rows, err := f.store.db.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query, args...)
		if err != nil {
			t.Fatal(err)
		}
		var details []string
		for rows.Next() {
			var id, parent, unused int
			var detail string
			if err := rows.Scan(&id, &parent, &unused, &detail); err != nil {
				rows.Close()
				t.Fatal(err)
			}
			details = append(details, detail)
		}
		rows.Close()
		plan := strings.Join(details, " | ")
		t.Logf("scope=%s same=%t plan=%s", req.Scope, same, plan)
		if err := rows.Err(); err != nil || !strings.Contains(plan, index) || strings.Contains(plan, "TEMP B-TREE FOR ORDER BY") || strings.Contains(plan, "TEMP B-TREE FOR RIGHT PART OF ORDER BY") {
			t.Fatal(plan, err)
		}
	}
}

// TestPlanActivityLoad 接收 t（测试环境），按开关采集三种范围的深页数据，无返回值。失败单列，不能从分布中静默剔除。
func TestPlanActivityLoad(t *testing.T) {
	if os.Getenv("PROJECTS_ACTIVITY_SAMPLE") != "1" {
		t.Skip("阶段联验才生成百万条本机事件")
	}
	f := planHistory(t, 250000)
	for _, scope := range []string{"project", "all", "group"} {
		req := activityRequest{Source: "plan", Scope: scope, From: &f.start, Merged: true}
		// 锚点距首个项目末尾十条，须跨到另一项目或更早的时刻。用正式游标编码器跳过造数阶段的顺序翻页。
		anchor := f.item(f.size - 11)
		encoded, err := req.page(f.owners[0], []activityItem{anchor})
		if err != nil {
			t.Fatal(err)
		}
		req.Cursor = encoded.After[0]
		pos, err := req.position(f.owners[0])
		if err != nil {
			t.Fatal(err)
		}
		f.checkPlanIndex(t, req, pos)
		var samples []time.Duration
		failed := 0
		for i := -1; i < 100; i++ {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			start := time.Now()
			rows, err := f.store.localActivity(ctx, f.owners[0], req)
			page, pageErr := req.page(f.owners[0], rows)
			elapsed := time.Since(start)
			cancel()
			if i < 0 {
				t.Logf("scope=%s first=%s", scope, elapsed)
			} else {
				samples = append(samples, elapsed)
			}
			if err != nil || pageErr != nil || len(rows) != activityPageSize+1 || page.Next == "" {
				t.Errorf("scope=%s sample=%d rows=%d err=%v page=%v", scope, i, len(rows), err, pageErr)
				failed++
				continue
			}
			for j, hit := range rows {
				n := f.size - 10 + j
				if scope != "all" && j >= 10 {
					n += f.size
				}
				if hit.At == nil || compareTimedActivity(hit, f.item(n)) != 0 {
					t.Fatal(scope, i, j, hit)
				}
			}
		}
		t.Logf("scope=%s raw=%v", scope, samples)
		slices.Sort(samples)
		t.Logf("scope=%s p50=%s p95=%s max=%s failures_including_first=%d", scope, samples[49], samples[94], samples[99], failed)
	}
}
