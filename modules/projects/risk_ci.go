// 持续集成风险只投影本机观察器的近期样本。明细与汇总使用同一判定，不访问平台、不加载日志，也不启动重试。
package projects

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"time"

	"dashbord/modules/projects/domain/attention"
	"dashbord/modules/projects/domain/repository"
)

// 只读取核对缓存所需的项目归属字段。排除归档及回收项目，与概览和风险明细共用相同的可见范围。
const ciRiskProjects = `SELECT id,github_repo,repo_remote,git_account_id,default_branch
 FROM projects_live_items WHERE archived=0 AND github_repo<>''`

// scanCIRiskProject 接收 row（绑定查询结果），返回经过规范化的项目绑定或读取错误。
// 仓库地址仅在本机核对，历史地址携带的凭据不能参与导出，也不能由客户端指定账号或分支。
func scanCIRiskProject(row rowScanner) (Project, error) {
	var p Project
	if err := row.Scan(&p.ID, &p.GithubRepo, &p.RepoRemote, &p.GitAccountID, &p.DefaultBranch); err != nil {
		return Project{}, err
	}
	p.GithubRepo = repository.GitHubSlug(p.GithubRepo)
	p.RepoRemote = repository.PortableRemote(p.RepoRemote)
	return p, nil
}

// failureSample 接收 ctx（当前请求）、p（项目绑定）、now（读取时刻）与 accounts（单次查询的账号存在性缓存），返回失败组和来源是否无法完整核实。
// 观察器只替换运行切片。锁内读取不可变切片和采样状态，锁外过滤、按运行去重并生成摘要，避免阻塞后台刷新。
func (m *Module) failureSample(ctx context.Context, p Project, now time.Time, accounts map[string]bool) ([]attention.FailureStreak, bool) {
	m.ci.mu.Lock()
	state := m.ci.by[p.ID]
	if p.GithubRepo == "" || !state.matches(&p) || p.DefaultBranch == "" {
		m.ci.mu.Unlock()
		return nil, true
	}
	sample := state.runs
	account := state.resolved
	if account == "" {
		account = p.GitAccountID
	}
	stale := state.err != "" || state.fetched.After(now.Add(time.Minute)) || now.Sub(state.fetched) > 2*ciIdlePoll
	m.ci.mu.Unlock()
	// 同步删除账号不一定更改项目上的弱引用。通过宿主的存在性端口核对，不读取访问令牌。
	// 查不到、端口缺席和查询失败都无法证明可见性，禁止把它们解释为运行恢复。
	if account != "" && account != BuiltinGitHubAccountID {
		exists, known := accounts[account]
		if !known {
			ok, err := m.st.accountExists(ctx, account)
			exists = err == nil && ok
			if accounts != nil {
				accounts[account] = exists
			}
		}
		if !exists {
			return nil, true
		}
	}
	runs := make([]attention.Run, 0, len(sample))
	for _, r := range sample {
		runs = append(runs, attention.Run{ID: r.ID, Workflow: r.WorkflowID, Number: r.RunNumber, Attempt: r.RunAttempt, Branch: r.HeadBranch,
			Status: r.Status, Conclusion: r.Conclusion, UpdatedAt: r.UpdatedAt.UTC()})
	}
	groups := attention.FailureStreaks(p.ID, p.DefaultBranch, runs, stale)
	uncertain := stale
	for i := range groups {
		group := &groups[i]
		// 摘要绑定全部运行的标识、尝试、结论与时间。即使首项和数量相同，中间运行重跑也必须重新提示。
		// 排除轮询时刻、临时错误、标题和日志，避免周期性刷新使同一组的延后提醒反复失效。
		group.Summary.Revision = timelineHash([]any{"risk-ci/v1", p.ID, p.GithubRepo, p.RepoRemote, p.GitAccountID, account, p.DefaultBranch, group.Runs})
		if group.Summary.Revision == "" {
			group.Summary.Unverified = true
		}
		uncertain = uncertain || group.Summary.Unverified
	}
	// 账号查询和组装期间可能已撤权或收到新样本。指针变化说明本次结果已经失效，不能继续发送旧运行。
	m.ci.mu.Lock()
	valid := m.ci.by[p.ID] == state && !state.fetched.IsZero()
	m.ci.mu.Unlock()
	if !valid {
		return nil, true
	}
	return groups, uncertain
}

// ciRiskBindings 接收 ctx（请求上下文），返回按项目排序的仓库绑定或读取错误。每次只读一条查询，无需显式事务。
// 只取可见且已接入平台的项目，禁止持有数据库游标调用账号端口，兼容单连接工作台。
func (s *Store) ciRiskBindings(ctx context.Context) ([]Project, error) {
	rows, err := s.db.QueryContext(ctx, ciRiskProjects+" ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var bindings []Project
	for rows.Next() {
		p, err := scanCIRiskProject(rows)
		if err != nil {
			return nil, err
		}
		bindings = append(bindings, p)
	}
	return bindings, rows.Err()
}

// sameRiskBinding 接收 a、b（两次查询的项目投影），返回账号、仓库及默认分支是否仍相同，无外部错误。
func sameRiskBinding(a, b Project) bool {
	return a.ID == b.ID && a.GithubRepo == b.GithubRepo && a.GitAccountID == b.GitAccountID && a.RepoRemote == b.RepoRemote && a.DefaultBranch == b.DefaultBranch
}

// cachedFailures 接收 ctx（请求上下文）和 now（观测时间），返回各工作流的失败汇总、待核实项目及读取错误。
// 账号能力与缓存不参与数据库事务，统一复查绑定，避免每个工作流额外查询一次。改绑时也不能用旧空结果解除新提醒。
func (m *Module) cachedFailures(ctx context.Context, now time.Time) ([]attention.Evidence, []string, error) {
	bindings, err := m.st.ciRiskBindings(ctx)
	if err != nil {
		return nil, nil, err
	}
	var out []attention.Evidence
	missing := []string{}
	accounts := map[string]bool{}
	for _, p := range bindings {
		groups, uncertain := m.failureSample(ctx, p, now, accounts)
		if uncertain {
			missing = append(missing, p.ID)
		}
		for _, group := range groups {
			out = append(out, group.Summary)
		}
	}
	if len(bindings) > 0 {
		latest, err := m.st.ciRiskBindings(ctx)
		if err != nil {
			return nil, nil, err
		}
		if !slices.EqualFunc(bindings, latest, sameRiskBinding) {
			return nil, nil, errRiskChanged
		}
	}
	return out, missing, ctx.Err()
}

// readFailureDetails 接收 ctx（可取消的请求）与 selection（项目、工作流、版本及可选锚点），返回一页运行证据和探测下一页的一条记录。
// 每次翻页按当前可见绑定重新生成整组证据。缓存与数据库不共享事务，交付前复读绑定，防止改绑期间串用旧账号的运行。
// 无权限、范围变化、来源过期、已恢复与失效游标都只提示更新，不能依靠响应推断其他项目的工作流。
func (m *Module) readFailureDetails(ctx context.Context, selection riskSelection) ([]attention.Evidence, error) {
	// read 无参数，按本次项目读取一个独立的最新快照，返回最小绑定与查询错误，不持锁等待观察器。
	read := func() (Project, error) {
		p, err := scanCIRiskProject(m.st.db.QueryRowContext(ctx, ciRiskProjects+" AND id=?", selection.Project))
		if errors.Is(err, sql.ErrNoRows) {
			return Project{}, errRiskChanged
		}
		return p, err
	}
	p, err := read()
	if err != nil {
		return nil, err
	}
	groups, _ := m.failureSample(ctx, p, time.Now(), nil)
	for _, group := range groups {
		summary := group.Summary
		if summary.Workflow != selection.Workflow || summary.Revision != selection.Revision || summary.Unverified {
			continue
		}
		page, ok := group.EvidencePage(selection.After, riskPageSize+1)
		if !ok || len(page) == 0 {
			return nil, errRiskChanged
		}
		latest, err := read()
		if err != nil {
			return nil, err
		}
		// 再次核对缓存，轮询得到相同证据时仍可翻页。期间撤权、失败或重跑均丢弃已组装的明细。
		current, _ := m.failureSample(ctx, latest, time.Now(), nil)
		for _, candidate := range current {
			if !candidate.Summary.Unverified && candidate.Summary.Workflow == selection.Workflow && candidate.Summary.Revision == summary.Revision {
				return page, nil
			}
		}
	}
	return nil, errRiskChanged
}
