// 仓库队列回归使用通道控制执行顺序，避免用休眠时间推测并发先后。数据库只使用本模块临时夹具。
package projects

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// waitCheck 接收 t（测试上下文）及 ch（待观察通道），返回首个值，超时判定队列未释放或事件丢失。
func waitCheck[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(3 * time.Second):
		t.Fatal("等待仓库检查事件超时")
	}
	var zero T
	return zero
}

// TestRepositoryQueueSharing 接收 t（*testing.T），无返回值。并发超限、重复执行、撤销其他订阅或泄漏待处理项时失败。
func TestRepositoryQueueSharing(t *testing.T) {
	var q checkQueue
	started := make(chan string, 10)
	stopped := make(chan string, 10)
	release := make(chan struct{})
	// run 接收可取消上下文与目标，返回模拟终态。阻塞到明确放行或最后一个订阅离开，不访问 Git。
	run := func(ctx context.Context, target checkTarget) checkResult {
		started <- target.id
		select {
		case <-ctx.Done():
			stopped <- target.id
		case <-release:
		}
		return checkResult{ID: target.id, State: "ok", status: &Status{Files: []FileChange{{Path: "private"}}}}
	}
	var targets []checkTarget
	for _, id := range []string{"a", "b", "c", "d", "e"} {
		targets = append(targets, checkTarget{checkKey: checkKey{id: id}})
	}
	_, stopAuto := q.submit(targets, backgroundCheck, nil, run)
	defer stopAuto()
	first, second := waitCheck(t, started), waitCheck(t, started)
	if first == second || !strings.Contains("ab", first) || !strings.Contains("ab", second) {
		t.Fatal(first, second)
	}
	_, stopManual := q.submit(targets, manualCheck, []string{"e", "d"}, run)
	defer stopManual()
	if id := waitCheck(t, started); id != "e" {
		t.Fatal("可见项目没有先执行", id)
	}
	reply, stopSingle := q.submit(targets[3:4], singleCheck, nil, run)
	defer stopSingle()
	if id := waitCheck(t, started); id != "d" {
		t.Fatal("单仓没有使用预留额度", id)
	}
	// 三个订阅共享 d。撤销两个批次后只有 d 可以继续，尚未开始的 c 不再占位。
	stopManual()
	stopAuto()
	cancelled := map[string]bool{}
	for range 3 {
		cancelled[waitCheck(t, stopped)] = true
	}
	if !cancelled["a"] || !cancelled["b"] || !cancelled["e"] {
		t.Fatal(cancelled)
	}
	close(release)
	if result := waitCheck(t, reply); result.ID != "d" || result.status == nil {
		t.Fatal(result)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.waiting) != 0 || len(q.jobs) != 0 || len(started) != 0 {
		t.Fatal("取消后仍有排队或重复任务")
	}
}

// TestRepositoryCheckBaseline 接收 t（*testing.T），无返回值。断言本机缓存不产生同步事件，旧结果不覆盖改绑和并发新快照。
func TestRepositoryCheckBaseline(t *testing.T) {
	wb, st := openTestProjectsStore(t)
	p, err := st.CreateProject(Project{Name: "检查", LocalDir: t.TempDir(), Kind: ProjectKindCode})
	if err != nil {
		t.Fatal(err)
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// read 无参数，返回唯一候选。临时库仅有一个项目，查询错误或错误过滤直接终止测试。
	read := func() checkTarget {
		rows, err := st.checkTargets(t.Context(), "", 0)
		if err != nil || len(rows) != 1 {
			t.Fatal(err, len(rows))
		}
		return rows[0]
	}
	target := read()
	snapshot := GitSnapshot{CheckedAt: time.Now().UTC(), HeadSHA: "new"}
	if ok, err := st.saveCheck(t.Context(), target, snapshot, ProjectMeta{}); err != nil || !ok {
		t.Fatal(ok, err)
	}
	if n, err := wb.PendingOutboxCount(SyncModProjects); err != nil || n != 0 {
		t.Fatal(n, err)
	}
	remote := "https://example.com/old/repo.git"
	if ok, err := st.saveCheck(t.Context(), target, GitSnapshot{}, ProjectMeta{RepoRemote: &remote}); err != nil || ok {
		t.Fatal(ok, err)
	}
	target = read()
	if target.previous.HeadSHA != "new" || target.remote != "" {
		t.Fatal("新缓存被覆盖")
	}
	next := t.TempDir()
	if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{LocalDir: &next}); err != nil {
		t.Fatal(err)
	}
	if ok, err := st.saveCheck(t.Context(), target, snapshot, ProjectMeta{RepoRemote: &remote}); err != nil || ok {
		t.Fatal(ok, err)
	}
	if got := read(); got.remote != "" || got.dir != next {
		t.Fatal("旧目录的身份写入了新项目")
	}
}

// TestCheckEventPrivacy 接收 t（*testing.T），无返回值。文件列表、命令错误和目录不得出现在批量事件。
func TestCheckEventPrivacy(t *testing.T) {
	result := checkResult{ID: "p", State: "failed", status: &Status{GitSnapshot: GitSnapshot{Error: "private"}, Files: []FileChange{{Path: "private"}}}}
	raw, err := json.Marshal(result)
	if err != nil || string(raw) != `{"id":"p","state":"failed"}` {
		t.Fatal("进度字段超出允许范围", err)
	}
}
