// 按需采集两百个本机仓库的并发刷新表现。库、工作树和进程标记都在测试临时目录，不接触用户仓库和同步通道。
package projects

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// refreshDataset 接收 t（*testing.T），返回已登记仓库的独立模块。建库、写入夹具或隔离 Git 失败时终止。
// 建库期间不并发访问临时库。完成后才启用慢命令，避免将夹具成本计入交互样本。
func refreshDataset(t *testing.T) *Module {
	t.Helper()
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wb, st := openTestProjectsStore(t)
	root := t.TempDir()
	seed := newFixtureRepo(t)
	tracked := filepath.Join(seed, "tracked")
	if err := os.WriteFile(tracked, []byte("first"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, seed, "add", "tracked")
	fixtureGit(t, seed, "commit", "-m", "seed")
	// newFixtureRepo 已为这两个环境变量登记测试清理。副本必须按 -C 独立寻址，不能全都读种子仓库。
	for _, key := range []string{"GIT_DIR", "GIT_WORK_TREE"} {
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	for i := range 200 {
		name := fmt.Sprintf("repo-%03d", i)
		dir := filepath.Join(root, name)
		if err := os.CopyFS(dir, os.DirFS(seed)); err != nil {
			t.Fatal(err)
		}
		// 前四个仓库按进程标记控制慢读。其余交替为干净和已跟踪文件修改，另设密集未跟踪与失效路径。
		if i%2 == 0 {
			if err := os.WriteFile(filepath.Join(dir, "tracked"), []byte("changed"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		if i == 198 {
			for j := range 10000 {
				if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("file-%05d", j)), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
		}
		if i == 199 {
			dir = filepath.Join(dir, "missing")
		}
		p, err := st.CreateProject(Project{Name: name, LocalDir: dir, Kind: ProjectKindCode})
		if err != nil {
			t.Fatal(err)
		}
		// 创建接口只登记基础资料。提前写入真实分支，避免计时的第一轮额外触发远端资料补全与同步登记。
		branch := "main"
		if _, err := st.UpdateProjectMeta(p.ID, ProjectMeta{DefaultBranch: &branch}); err != nil {
			t.Fatal(err)
		}
	}
	if err := wb.ClearOutbox(SyncModProjects); err != nil {
		t.Fatal(err)
	}
	// 仅为四个慢工作树创建有子进程的命令。写出组长标识后等待，其他工作树直接运行原 Git。
	// 限制睡眠时长，避免被测取消逻辑失效时让测试机永久保留辅助进程。
	const delayGit = `#!/bin/sh
case "$2" in
  "$PROJECTS_SAMPLE_ROOT"/repo-00[0-3])
    sleep 25 &
    echo "$$" > "$2/.git/sample-pgid"
    wait
    exit 1
    ;;
esac
exec "$PROJECTS_SAMPLE_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(root, "git"), []byte(delayGit), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PROJECTS_SAMPLE_GIT", git)
	t.Setenv("PROJECTS_SAMPLE_ROOT", root)
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	return NewWithStore(st)
}

// sampleGroup 接收 t（*testing.T）和 dir（临时仓库路径），返回确已启动的独立进程组编号。
// 轮询有截止时刻，只用文件作为启动信号，不能靠固定休眠假定子进程已开始执行。
func sampleGroup(t *testing.T, dir string) int {
	t.Helper()
	path := filepath.Join(dir, ".git", "sample-pgid")
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); {
		data, err := os.ReadFile(path)
		if err == nil && len(data) > 0 {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil || pid <= 1 || syscall.Kill(-pid, 0) != nil {
				t.Fatal("慢命令未建立独立进程组")
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			return pid
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("等待慢工作树启动超时")
	return 0
}

// waitGroupsGone 接收 t（*testing.T）和 groups（本轮临时进程组），无返回值。
// 给系统回收孤儿进程留出短暂时间，使用信号零只读探测，权限不足也不能当成进程已退出。
func waitGroupsGone(t *testing.T, groups []int) {
	t.Helper()
	end := time.Now().Add(time.Second)
	for _, group := range groups {
		for !errors.Is(syscall.Kill(-group, 0), syscall.ESRCH) {
			if time.Now().After(end) {
				t.Fatal("取消后仍有进程组或无法确认回收")
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
}

// refreshSample 保存每次独立交互的端内耗时，保留观测顺序，方便核对长尾和首次成本。
type refreshSample struct {
	open, refresh, cancel []time.Duration
}

// sampleRefreshRound 接收 t（*testing.T）、m（临时模块）和 offset（项目起始偏移），将本轮样本追加到接收者。
// 订阅失效、意外超时、重复调度、缓存串用或进程泄漏会终止采样，不剔除失败后继续给出达标数字。
func (s *refreshSample) sampleRefreshRound(t *testing.T, m *Module, offset int) {
	t.Helper()
	targets, err := m.st.checkTargets(t.Context(), "", 0)
	if err != nil || len(targets) != 200 {
		t.Fatal("目标数量不符", err)
	}
	// 接收两个投影，返回名称顺序，无错误。稳定名称排除项目随机标识对样本顺序的影响。
	slices.SortFunc(targets, func(a, b checkTarget) int { return strings.Compare(a.name, b.name) })
	q := &m.checks
	// 明确指定三个慢仓库先行，前一轮的检查时间和脏状态不能改变下一轮的受控并发条件。
	priority := []string{targets[0].id, targets[1].id, targets[2].id}
	batch, leave := q.submit(targets, manualCheck, priority, m.checkRepository)
	defer leave()
	var groups []int
	for _, target := range targets[:3] {
		groups = append(groups, sampleGroup(t, target.dir))
	}
	// 第二个标签页订阅同一批，第四个慢仓库从详情读取。详情不能借用会改写远端身份的任务。
	_, leaveOther := q.submit(targets, manualCheck, priority, m.checkRepository)
	defer leaveOther()
	slow := targets[3]
	slow.statusOnly = true
	_, cancel := q.submit([]checkTarget{slow}, singleCheck, nil, m.checkRepository)
	defer cancel()
	foreground := sampleGroup(t, slow.dir)
	q.mu.Lock()
	peak, waiting, shared := q.running, len(q.waiting), 0
	for _, job := range q.jobs {
		shared += len(job.watchers) - 1
	}
	q.mu.Unlock()
	if peak != refreshPar || waiting != 197 || shared != 200 {
		t.Fatal("并发、排队或共享数量异常", peak, waiting, shared)
	}
	leaveOther()
	start := time.Now()
	cancel()
	waitGroupsGone(t, []int{foreground})
	s.cancel = append(s.cancel, time.Since(start))
	// 三个慢任务继续占满全量配额时，逐个打开详情并提升其他仓库的待执行检查。
	// 两组使用不同项目，避免有意修改同一基线的两个请求干扰本次计时。
	for i := range 10 {
		start = time.Now()
		index := 4 + offset + i
		detail, err := m.workingStatus(t.Context(), targets[index].id, true)
		if err != nil || detail.State != "ok" || detail.status == nil || !detail.status.IsRepo ||
			detail.status.Dirty() != (index%2 == 0) {
			t.Fatal("前台读取失败", err, detail.State)
		}
		s.open = append(s.open, time.Since(start))
		start = time.Now()
		target := targets[104+(offset+i)%94]
		result, stop := q.submit([]checkTarget{target}, singleCheck, nil, m.checkRepository)
		defer stop()
		reply := waitCheck(t, result)
		stop()
		if reply.ID != target.id || reply.State != "ok" || reply.status == nil {
			t.Fatal("前台刷新失败", reply.State)
		}
		s.refresh = append(s.refresh, time.Since(start))
		if event := waitCheck(t, batch); event.ID != target.id || event.status != nil {
			t.Fatal("批量任务异常完成或暴露文件列表")
		}
	}
	// 这两项单独核对结果，不能把不可达路径的快速失败混进成功响应分位数。
	for _, target := range targets[198:] {
		reply, err := m.workingStatus(t.Context(), target.id, true)
		if err != nil || reply.status == nil || (target.name == "repo-198" && reply.status.Untracked != 10000) ||
			(target.name == "repo-199" && !reply.pathFailed) {
			t.Fatal("密集文件或不可达路径采样不符", err)
		}
	}
	if len(batch) != 0 {
		t.Fatal("慢任务提前结束")
	}
	leave()
	waitGroupsGone(t, groups)
	q.mu.Lock()
	residual := len(q.jobs) + len(q.waiting) + q.running
	q.mu.Unlock()
	if residual != 0 || len(batch) != 0 {
		t.Fatal("退订后仍有任务、槽位或迟到结果")
	}
	t.Logf("批次=%d 峰值并发=%d 等待=%d 共享订阅=%d 剩余任务与进程组=0", offset/10+1, peak, waiting, shared)
}

// TestRepositoryRefreshLoad 接收 t（*testing.T），无返回值。仅独立性能验收显式启用，避免普通测试反复复制工作树。
// 前台读取与刷新分别取一百次，取消只提供十轮原始耗时。任一轮失败都不输出完整分布。
func TestRepositoryRefreshLoad(t *testing.T) {
	if os.Getenv("PROJECTS_REFRESH_SAMPLE") != "1" {
		t.Skip("仅在仓库刷新专项验收时创建两百个本地工作树")
	}
	m := refreshDataset(t)
	var sample refreshSample
	for round := range 10 {
		sample.sampleRefreshRound(t, m, round*10)
	}
	// report 接收名称和一百条耗时，记录原序及最近秩分位数，无返回值。对副本排序，保留原序。
	report := func(name string, raw []time.Duration) {
		sorted := slices.Clone(raw)
		slices.Sort(sorted)
		t.Logf("%s 原始=%v P50=%v P95=%v 最大=%v", name, raw, sorted[49], sorted[94], sorted[99])
	}
	report("状态读取", sample.open)
	report("单仓刷新", sample.refresh)
	t.Logf("取消至进程组消失=%v", sample.cancel)
}
