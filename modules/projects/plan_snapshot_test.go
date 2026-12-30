// 计划读取的交错用例只在独立迁移库中运行，不接触真实工作台、仓库或设备。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"dashbord/modules/projects/domain/iteration"
	"github.com/google/uuid"
)

// TestPlanSnapshotAcrossIterationClose 接收 t（*testing.T，临时数据库），无返回值。
// 一次读取中途由另一个连接真实提交结转和提交引用。若混用前后两个版本、漏读归属或误验收里程碑则失败。
func TestPlanSnapshotAcrossIterationClose(t *testing.T) {
	_, st := openTestProjectsStore(t)
	ctx := t.Context()
	p, err := st.CreateProject(Project{Name: "交错读取"})
	if err != nil {
		t.Fatal(err)
	}
	goal, err := st.CreateMilestone(Milestone{ProjectID: p.ID, Title: "待验收"})
	if err != nil {
		t.Fatal(err)
	}
	source, _, err := st.saveIteration(ctx, p.ID, iterationCommand{Operation: uuid.NewString(),
		Content: iteration.Content{Title: "本期", Window: iteration.Window{Cadence: "week", Start: "2027-01-01"}}})
	if err != nil {
		t.Fatal(err)
	}
	task, err := st.CreateTask(Task{ProjectID: p.ID, Title: "结转", IterationChoice: &source.ID, MilestoneID: goal.ID})
	if err != nil {
		t.Fatal(err)
	}
	cmd := closeCommand{Expected: source.UpdatedAt}
	preview, _, err := st.closeIteration(ctx, p.ID, source.ID, cmd)
	if err != nil || preview.Generated == nil {
		t.Fatal("缺少可生成的下一期", err)
	}
	cmd.Confirm = preview.Token
	cmd.Result = iteration.Result{NextID: preview.Generated.ID, Decisions: map[string]string{task.ID: "next"}}

	// 读取连接采用延迟事务，预先启用 WAL 让另一连接在读取中途提交。用语句边界触发，不依赖定时等待。
	var file, journal string
	if err = st.db.QueryRow("SELECT file FROM pragma_database_list WHERE name='main'").Scan(&file); err != nil || file == "" {
		t.Fatal("无法定位临时库", err)
	}
	if err = st.db.QueryRow("PRAGMA journal_mode=WAL").Scan(&journal); err != nil || !strings.EqualFold(journal, "wal") {
		t.Fatal("临时库未启用 WAL", err)
	}
	probe := &syncProbe{source: st.db.Driver(), dsn: file}
	reader := &Store{db: sql.OpenDB(probe)}
	defer reader.db.Close()
	reader.db.SetMaxOpenConns(1)
	switched := false
	// 接收 query（参数化 SQL 字符串），无返回值。任务已读完、提交引用尚未读时执行另一次写入，失败即终止。
	probe.beforeQuery = func(query string) {
		if switched || !strings.Contains(query, "projects_task_commits") {
			return
		}
		switched = true
		if _, changed, err := st.closeIteration(ctx, p.ID, source.ID, cmd); err != nil || !changed {
			t.Fatal("第二连接未完成结转", err)
		}
		if _, err := st.LinkTaskCommit(task.ID, TaskCommit{SHA: strings.Repeat("a", 40), At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	first, err := reader.planSnapshot(ctx, p.ID)
	if err != nil || !switched || len(first.Iterations) != 1 || first.Iterations[0].Ending != nil || len(first.Tasks) != 1 ||
		first.Tasks[0].details().IterationID != source.ID || len(first.Tasks[0].Commits) != 0 {
		t.Fatal("第一次读取混入结转后的记录", err)
	}
	second, err := reader.planSnapshot(ctx, p.ID)
	if err != nil || len(second.Iterations) != 2 || second.Iterations[0].Ending == nil || len(second.Tasks) != 1 ||
		second.Tasks[0].details().IterationID != cmd.Result.NextID || len(second.Tasks[0].Commits) != 1 ||
		second.Tasks[0].MilestoneID != goal.ID || len(second.Milestones) != 1 || second.Milestones[0].Done {
		t.Fatal("后续快照丢失新归属、提交或改变验收状态", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := reader.planSnapshot(cancelled, p.ID); !errors.Is(err, context.Canceled) {
		t.Fatal("取消后仍返回计划", err)
	}
	if w := taskRequest(t, st, http.MethodGet, p.ID+"/plan", nil); w.Code != http.StatusOK || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatal("计划接口返回异常或允许缓存", w.Code)
	}
}

// TestLargePlanCommitLookup 接收 t（*testing.T），无返回值。用超过常用绑定参数上限的标识集读取本机提交。
// 仅落库两个标识，验证末尾仍可命中且不会误挂其他任务的提交。测试读取和结果核对共用一次事务。
func TestLargePlanCommitLookup(t *testing.T) {
	_, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "提交范围"})
	if err != nil {
		t.Fatal(err)
	}
	tasks := make([]Task, 33000)
	for i := range tasks {
		tasks[i].ID = fmt.Sprintf("空位-%d", i)
	}
	for _, title := range []string{"末项", "范围外"} {
		row, err := st.CreateTask(Task{ProjectID: p.ID, Title: title})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = st.LinkTaskCommit(row.ID, TaskCommit{SHA: strings.Repeat("b", 40), Subject: title, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
		if title == "末项" {
			tasks[len(tasks)-1] = *row
		}
	}
	tx, err := st.db.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err = attachTaskCommits(tx, tasks); err != nil {
		t.Fatal(err)
	}
	for i := range tasks {
		refs := tasks[i].Commits
		if i == len(tasks)-1 {
			if len(refs) != 1 || refs[0].Subject != "末项" {
				t.Fatal("末项提交错误")
			}
		} else if len(refs) != 0 {
			t.Fatal("关联了范围外的提交", i)
		}
	}
}
