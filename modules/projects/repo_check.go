// 仓库刷新用例协调 Git 读取、版本校验和订阅生命周期。各仓库独立完成，慢仓库不阻塞其他结果。
package projects

import (
	"context"
	"errors"
	"time"
)

// checkRepository 接收 ctx（单仓超时与最后退订信号）、t（只读投影），返回成功、失败或失效状态。
// Git 扫描在写入前完成。被取消和超时的检查都保留上次可用缓存，不能把中止命令的错误作为仓库现状。
func (m *Module) checkRepository(ctx context.Context, t checkTarget) checkResult {
	result := checkResult{ID: t.id, State: "failed"}
	if ctx.Err() != nil {
		return result
	}
	p := &Project{ID: t.id, Name: t.name, LocalDir: t.dir, RepoRemote: t.remote, GithubRepo: t.github, DefaultBranch: t.branch}
	// 只有本次只读探测及关联的 Git 历史查询使用同组取消。写操作的命令生命周期由各自用例管理。
	ctx = context.WithValue(ctx, isolatedGitRead{}, true)
	dir := expandHome(t.dir)
	status, pathFailed := probeRepository(ctx, p, dir)
	result.pathFailed = pathFailed
	snap := &status.GitSnapshot
	prev := retainBaseline(&t.previous, snap)
	var meta ProjectMeta
	var commits []Commit
	if snap.IsRepo && ctx.Err() == nil {
		// 详情打开只核对本机工作区，不能改写用户的仓库关联或产生项目同步出站。
		if !t.statusOnly {
			if info, err := gitRepoInfo(ctx, dir); err == nil {
				meta = remoteChanges(p, info)
			}
		}
		if ctx.Err() == nil && prev != "" && snap.HeadSHA != "" && prev != snap.HeadSHA {
			// 旧基线可能因切换分支而不可达。与详情一致，不能改用最近提交猜测新增引用。
			commits, _ = gitLogRange(ctx, dir, prev, snap.HeadSHA, maxLinkScan)
		}
	}
	if ctx.Err() != nil {
		return result
	}
	saved, err := m.st.saveCheck(ctx, t, *snap, meta)
	if saved {
		// 条件更新是提交点。此后完成与该基线配对的引用登记，避免客户端断开后下一轮跳过该段历史。
		m.recordCommitLinks(p, commits)
		result.CheckedAt = &snap.CheckedAt
		result.status = &status
		if err == nil && snap.Error == "" {
			result.State = "ok"
		}
	} else if err == nil {
		result.State = "stale"
	}
	return result
}

// runChecks 接收 ctx（本轮订阅）、targets（候选切片）、class（来源）、priority（优先标识）和可空逐仓回调。
// 返回上下文或回调错误，单仓异常仍继续。调用者在同一协程串行消费，避免多协程同时写 HTTP 响应。
func (m *Module) runChecks(ctx context.Context, targets []checkTarget, class refreshClass, priority []string, report func(checkResult) error) error {
	if len(targets) == 0 || ctx.Err() != nil {
		return ctx.Err()
	}
	results, leave := m.checks.submit(targets, class, priority, m.checkRepository)
	defer leave()
	for range targets {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case result := <-results:
			if report != nil {
				if err := report(result); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// RefreshAll 接收 ctx（旧入口的请求上下文），无返回值。保留全量检查语义，读取失败或取消时停止。
func (m *Module) RefreshAll(ctx context.Context) {
	if targets, err := m.st.checkTargets(ctx, "", 0); err == nil {
		_ = m.runChecks(ctx, targets, manualCheck, nil, nil)
	}
}

// checkLoop 接收 ctx（模块存活期），无返回值。关闭时不启动首轮，运行中改频率会撤销旧订阅。
// 到期后再安排下一轮，避免慢磁盘使轮询持续积压。查询失败等待下一周期，不立即重试。
func (m *Module) checkLoop(ctx context.Context) {
	minutes := DefaultRepoRefreshMinutes
	if m.st.hooks.RepoRefreshMinutes != nil {
		minutes = m.st.hooks.RepoRefreshMinutes()
	}
	delay := 5 * time.Second
	for ctx.Err() == nil {
		if minutes <= 0 {
			select {
			case <-ctx.Done():
				return
			case minutes = <-m.refreshCh:
				delay = 5 * time.Second
			}
			continue
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case minutes = <-m.refreshCh:
			timer.Stop()
			delay = 5 * time.Second
			continue
		case <-timer.C:
		}
		interval := time.Duration(minutes) * time.Minute
		round, cancel := context.WithCancel(ctx)
		done := make(chan struct{})
		// 无参巡检协程无返回值。结束后通知调度器，取消只影响本轮，其他页面仍可等待同一仓库。
		go func() {
			defer close(done)
			targets, err := m.st.checkTargets(round, "", interval)
			if err == nil && len(targets) > 0 && m.runChecks(round, targets, backgroundCheck, nil, nil) == nil {
				m.changed("仓库状态已检查")
			}
		}()
		delay = interval
		select {
		case <-ctx.Done():
		case minutes = <-m.refreshCh:
			delay = 5 * time.Second
		case <-done:
		}
		cancel()
		<-done
	}
}

// workingStatus 接收 ctx（订阅上下文）、id（非空项目标识）和 share（首次打开可共用已开始的扫描）。
// 返回同一绑定下的文件状态。查询失败或取消返回错误，连续失效或中途换目录返回 stale 由页面重新确认。
func (m *Module) workingStatus(ctx context.Context, id string, share bool) (checkResult, error) {
	if id == "" {
		// 空标识在批量入口表示全部项目，详情入口绝不能将它传给候选查询。
		return checkResult{}, ErrNotFound
	}
	requested := time.Now()
	targets, err := m.st.checkTargets(ctx, id, 0)
	if err != nil {
		return checkResult{}, err
	}
	if len(targets) != 1 {
		// 只在没有本地路径时补查完整记录，区分项目不存在和未绑定。成功路径不需要解密项目配置。
		if _, err := m.st.GetProject(id); err != nil {
			return checkResult{}, err
		}
		return checkResult{}, errors.New("项目没有设置本地目录")
	}
	original := targets[0]
	stale := checkResult{ID: id, State: "stale"}
	for range 2 {
		targets[0].statusOnly = true
		var result checkResult
		// 接收唯一单仓终态（checkResult），保存到请求局部变量。无额外错误，不在队列锁内写响应。
		receive := func(v checkResult) error { result = v; return nil }
		if err := m.runChecks(ctx, targets, singleCheck, nil, receive); err != nil {
			return checkResult{}, err
		}
		// 扫描和返回之间可能发生重新绑定、回收或其他检查提交。再次读取轻量投影，不持锁等待 Git。
		current, err := m.st.checkTargets(ctx, id, 0)
		if err != nil {
			return checkResult{}, err
		}
		if len(current) != 1 || current[0].dir != original.dir || current[0].archived != original.archived {
			return stale, nil
		}
		// 写入后的请求即使恰好加入旧扫描，也只能把旧终态当作等待信号。最多再读一次，
		// 避免后台刷新持续改变基线时死循环。超时和存储失败不能伪装成基线竞争并自动重试。
		if result.State != "stale" && result.status == nil {
			return result, nil
		}
		if result.State != "stale" && (share || !result.started.Before(requested)) &&
			result.CheckedAt != nil && current[0].previous.CheckedAt.Equal(*result.CheckedAt) {
			return result, nil
		}
		targets = current
	}
	return stale, nil
}
