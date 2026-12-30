// 双仓库共用提交历史，单仓库模拟离线同号。只使用临时 Git 和项目自己的数据库，禁止访问实际托管平台。
package projects

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"

	"dashbord/modules/projects/domain/board"
)

// deliveryFixtureTask 接收 t（*testing.T）、st（*Store，临时仓储）、name、dir（string，项目名和仓库）
// 及 commits（...string，已确认的提交）。返回项目和首个任务。绑定失败、编号错误或引用未保存时终止测试。
func deliveryFixtureTask(t *testing.T, st *Store, name, dir string, commits ...string) (*Project, *Task) {
	t.Helper()
	project, err := st.CreateProject(Project{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	branch := "main"
	project, err = st.UpdateProjectMeta(project.ID, ProjectMeta{LocalDir: &dir, DefaultBranch: &branch})
	if err != nil {
		t.Fatal(err)
	}
	refs := []string{"branch:main", "review:https://git.example/team/repo/pull/1", "ci:https://git.example/team/repo/actions/runs/2"}
	for _, sha := range commits {
		refs = append(refs, "commit:"+sha)
	}
	row, err := st.CreateTask(Task{ProjectID: project.ID, Title: name, DevelopmentEdit: refs, Work: &board.Work{Acceptance: "已核对交付结果"}})
	if err != nil || row.Number != 1 || row.Status != TaskTodo || len(row.details().Development) != len(refs) {
		t.Fatal("研发关联应独立保存，不得改变状态", row, err)
	}
	return project, row
}

// requestDelivery 接收 t（*testing.T）、st（*Store）、row（*Task，路由与版本）、sha（string）、
// proof（*deliveryPreview，可空）、accepted（bool）与 want（int，预期状态码）。返回响应正文，状态不符或泄露目录时失败。
func requestDelivery(t *testing.T, st *Store, row *Task, sha string, proof *deliveryPreview, accepted bool, want int) []byte {
	t.Helper()
	w := taskRequest(t, st, http.MethodPost, row.ProjectID+"/tasks/"+row.ID+"/delivery", map[string]any{
		"version": row.UpdatedAt, "sha": sha, "confirm": proof, "accepted": accepted,
	})
	if w.Code != want || w.Header().Get("Cache-Control") != "private, no-store" || strings.Contains(w.Body.String(), "local_dir") {
		t.Fatalf("交付核验返回 %d，预期 %d，正文 %s", w.Code, want, w.Body.String())
	}
	return w.Body.Bytes()
}

// TestDeliveryAcrossClones 接收 t（*testing.T），无返回值。两个项目即使任务号、提交和目标头完全相同，
// 也不能交换确认或混写出站。仅验证用户手填的评审与构建链接，不以模拟页面代表真实平台回执。
func TestDeliveryAcrossClones(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	dir := newFixtureRepo(t)
	// 临时仓库工具通过 t.Setenv 记录了原环境，结束后由测试框架恢复。
	// 切换到两个隔离工作树时只依赖 git -C，否则第二个仓库仍会指向第一个仓库的对象库。
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "fixes task:1")
	fix := fixtureGit(t, dir, "rev-parse", "HEAD")
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "closes task:1")
	closeSHA := fixtureGit(t, dir, "rev-parse", "HEAD")
	clone := t.TempDir()
	fixtureGit(t, dir, "clone", "--local", "--no-hardlinks", dir, clone)
	_, a := deliveryFixtureTask(t, st, "原仓库", dir, fix, closeSHA)
	_, b := deliveryFixtureTask(t, st, "克隆仓库", clone, fix, closeSHA)
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}

	// 均先预览同一提交，再只替换一个字段。不能依靠任务版本或 SHA 差异让错误预览恰好被拒绝。
	var left, right deliveryPreview
	for row, proof := range map[*Task]*deliveryPreview{a: &left, b: &right} {
		raw := requestDelivery(t, st, row, closeSHA, nil, false, 200)
		if err := json.Unmarshal(raw, proof); err != nil || proof.Number != 1 || proof.TaskID != row.ID ||
			proof.ProjectID != row.ProjectID || proof.Head != closeSHA || proof.Workspace == "" ||
			strings.Contains(string(raw), dir) || strings.Contains(string(raw), clone) {
			t.Fatal("预览身份错误或带出本机路径", err)
		}
	}
	if left.Workspace == right.Workspace {
		t.Fatal("同源克隆的仓库摘要没有区分")
	}
	mixed := *a
	mixed.ProjectID = b.ProjectID
	requestDelivery(t, st, &mixed, closeSHA, nil, false, 409)
	requestDelivery(t, st, a, closeSHA, &right, true, 409)
	stale := left
	stale.Workspace = right.Workspace
	requestDelivery(t, st, a, closeSHA, &stale, true, 409)
	stale = left
	stale.Number++
	requestDelivery(t, st, a, closeSHA, &stale, true, 409)
	requestDelivery(t, st, a, closeSHA, &left, false, 400)
	if count, err := wb.PendingOutboxCount(SyncModProjects); err != nil || count != 0 {
		t.Fatal("预览或拒绝确认后出现同步写入", count, err)
	}

	var done, verify Task
	if err := json.Unmarshal(requestDelivery(t, st, a, closeSHA, &left, true, 200), &done); err != nil ||
		done.ID != a.ID || done.Status != TaskDone || done.ClosedByCommit != closeSHA || done.details().Deliveries[closeSHA] != left.Choice {
		t.Fatal("关闭依据或任务错误", done, err)
	}
	if rows, err := wb.ListSyncOutbox(SyncModProjects); err != nil || len(rows) != 1 || rows[0].EntityID != a.ID {
		t.Fatal("关闭应只登记原仓库任务", rows, err)
	}
	var proposal deliveryPreview
	if err := json.Unmarshal(requestDelivery(t, st, b, fix, nil, false, 200), &proposal); err != nil || proposal.Column.Semantic != "verify" {
		t.Fatal("修复应进入待验证", proposal, err)
	}
	if err := json.Unmarshal(requestDelivery(t, st, b, fix, &proposal, false, 200), &verify); err != nil ||
		verify.ID != b.ID || verify.Status != TaskDoing || verify.ColumnID != proposal.Column.ID || verify.ClosedByCommit != "" ||
		verify.details().Deliveries[fix] != proposal.Choice || !verify.details().Development.SameSelection(b.details().Development) {
		t.Fatal("待验证回执不完整或误关同号任务", verify, err)
	}
}

// TestDeliveryNumberCollision 接收 t（*testing.T），无返回值。模拟预览后、写事务前远端同号任务到达。
// 原任务编号及版本均不变，必须依靠同一事务内的历史归属检查拒绝写入，不能清除人工关联。
func TestDeliveryNumberCollision(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	dir := newFixtureRepo(t)
	fixtureGit(t, dir, "commit", "--allow-empty", "-m", "closes task:1")
	sha := fixtureGit(t, dir, "rev-parse", "HEAD")
	project, row := deliveryFixtureTask(t, st, "本机保留原号", dir, sha)
	layout, err := readBoard(st.db, project.ID)
	if err != nil {
		t.Fatal(err)
	}
	proof, err := inspectDelivery(t.Context(), project, row, layout, sha)
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	incoming := Task{ID: "ffffffff-ffff-4fff-bfff-ffffffffffff", ProjectID: project.ID, Number: row.Number, Title: "离线创建", Status: TaskTodo}
	if moved, err := st.SyncUpsertTask(incoming); err != nil || !moved {
		t.Fatal("远端任务应改号并保留曾用号", err)
	}
	row.Status = TaskDone
	if _, err := st.updateTaskWithDelivery(row.ID, *row, &row.UpdatedAt, &proof); !errors.Is(err, errTaskConflict) {
		t.Fatal("同号归属改变后写事务仍采纳过期依据", err)
	}
	current, err := st.GetTask(row.ID)
	if err != nil || current.Number != 1 || !current.UpdatedAt.Equal(row.UpdatedAt) || current.Status != TaskTodo || !current.details().CanReviewCommit(sha) {
		t.Fatal("拒绝交付时误改了原任务", current, err)
	}
	requestDelivery(t, st, current, sha, nil, false, 409)
	if count, err := wb.PendingOutboxCount(SyncModProjects); err != nil || count != 0 {
		t.Fatal("合入或拒绝交付触发了同步回写", count, err)
	}
}
