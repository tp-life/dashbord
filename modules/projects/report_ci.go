// 复盘中的平台核对仅在用户点选后发起。平台响应是本机瞬时证据，不缓存、不写入同步或备份，不下载产物或取日志。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/report"
	"github.com/go-chi/chi/v5"
)

// reportCIQuery 限定在一份已生成的报告中。运行编号必须与该报告、仓库和运行版本一起提交，缺少任一项时不能查询产物。
type reportCIQuery struct {
	Range    reportRequest `json:"range"`
	Version  string        `json:"version"`
	Run      string        `json:"run,omitempty"`
	Revision string        `json:"revision,omitempty"`
}

// reportCIRow 只携带用户核对所需的运行事实，运行编号按字符串传输，避免浏览器丢失整数精度。
type reportCIRow struct {
	ID       string    `json:"id"`
	Revision string    `json:"revision"`
	SHA      string    `json:"sha"`
	Status   string    `json:"status"`
	Attempt  int       `json:"attempt,omitempty"`
	At       time.Time `json:"at"`
}

// reportCIResult 的时间表示本次平台读取结束，不能用作作业完成或产物验证的时间。
type reportCIResult struct {
	Provider  string            `json:"provider"`
	Checked   time.Time         `json:"checked"`
	Runs      []reportCIRow     `json:"runs"`
	Artifacts []report.Artifact `json:"artifacts"`
	Partial   bool              `json:"partial"`
	Hidden    int               `json:"hidden"`
}

var errReportCI = errors.New("无法核对报告期间、仓库或运行版本，请重新生成报告并检查平台权限")

// reportCIVersion 接收 p（报告生成时的项目）和 req（报告期间及版本选择），返回可比较的范围摘要，无异常。
// 摘要只用于识别变更，不作为访问凭据。平台账号和项目所属关系必须每次重新核对。
func reportCIVersion(p *Project, req reportRequest) string {
	return timelineHash([]any{"report-ci/v1", p.ID, p.RepoRemote, p.GithubRepo, p.GitAccountID, p.UpdatedAt.UTC(), req.Kind, req.Zone, req.Day, req.End, req.Plan, req.Base})
}

// reportCIBinding 接收 ctx（限时上下文）、id（项目标识）、q（报告选择）及 access（platformWindow，原访问窗口）。返回最新项目、可用账号和可选目标提交或统一错误。
// 每次只读项目自有记录，不持事务等待远端。重新绑定或跨项目借用计划时在连接平台之前拒绝。
func (m *Module) reportCIBinding(ctx context.Context, id string, q reportCIQuery, access platformWindow) (*Project, ResolvedRemote, string, error) {
	p, err := m.st.GetProject(id)
	if err != nil || q.Version == "" || access.reportVersion(id, "ci", reportCIVersion(p, q.Range)) != q.Version {
		return nil, ResolvedRemote{}, "", errReportCI
	}
	rr := m.resolveProjectRemote(ctx, p)
	if !rr.Authed || rr.RepoPath == "" || (rr.Provider != GitProviderGitHub && rr.Provider != GitProviderGitLab) ||
		rr.Provider == GitProviderGitHub && p.GithubRepo != "" && !strings.EqualFold(p.GithubRepo, rr.RepoPath) ||
		p.RepoRemote != "" && !matchesReviewRemote(rr, p.RepoRemote) {
		return nil, ResolvedRemote{}, "", errReportCI
	}
	target := ""
	if q.Range.Plan != "" {
		plan, e := reportPlan(ctx, m.st.db, id, q.Range.Plan)
		if e != nil || p.RepoRemote == "" || plan.Target != releaseDigest("projects.release.target.v1", id, p.RepoRemote) || !reviewSHA.MatchString(plan.SHA) {
			return nil, ResolvedRemote{}, "", errReportCI
		}
		target = plan.SHA
		if q.Range.Base != "" {
			base, e := reportPlan(ctx, m.st.db, id, q.Range.Base)
			if e != nil || base.Target != plan.Target || base.SHA == target {
				return nil, ResolvedRemote{}, "", errReportCI
			}
		}
	}
	return p, rr, target, nil
}

// reportRuns 接收 ctx（限时上下文）、rr（固定平台）、base（仓库接口）和 target（可选完整提交）。
// 返回首批运行、是否可能还有更多以及读取错误。平台日期过滤语义不同，统一由报告按最后更新时间筛选。
func (m *Module) reportRuns(ctx context.Context, rr ResolvedRemote, base, target string) ([]WorkflowRun, bool, error) {
	if rr.Provider == GitProviderGitLab {
		rows, err := m.gitlabRuns(ctx, rr, "", target, 1)
		return rows, len(rows) >= 20, err
	}
	endpoint := base + "/actions/runs?per_page=20"
	if target != "" {
		endpoint += "&head_sha=" + target
	}
	raw, err := m.ciRequest(ctx, rr, http.MethodGet, endpoint)
	var page struct {
		Total int           `json:"total_count"`
		Items []WorkflowRun `json:"workflow_runs"`
	}
	if err != nil || json.Unmarshal(raw, &page) != nil || page.Items == nil || len(page.Items) > 20 {
		return nil, false, errReportCI
	}
	return page.Items, page.Total > len(page.Items) || page.Total < len(page.Items), nil
}

// reportArtifacts 接收 ctx（限时上下文）、rr（平台绑定）、base（仓库接口）和 id（已核实的运行）。
// 返回第一批元数据、可能不完整标记或读取错误。GitLab 作业归档与 GitHub 运行产物保持各自归属，不凭文件名跨作业去重。
func (m *Module) reportArtifacts(ctx context.Context, rr ResolvedRemote, base string, id int64) ([]ciArtifact, bool, error) {
	if rr.Provider == GitProviderGitLab {
		jobs, err := m.gitlabJobs(ctx, rr, id)
		if err != nil || len(jobs) > 100 {
			return nil, false, errReportCI
		}
		var rows []ciArtifact
		for _, job := range jobs {
			rows = append(rows, job.Artifacts...)
		}
		return rows, len(jobs) == 100, nil
	}
	page, err := m.githubArtifacts(ctx, rr, base, id)
	return page.Artifacts, page.Total != len(page.Artifacts), err
}

// readReportCI 接收 ctx（总时限）、r（*http.Request，项目请求）、q（报告范围及可选运行）与 access（platformWindow，初始窗口），返回可展示的事实或统一错误。
// 首次只读运行。点选单条后前后复读运行和仓库数字身份，避免同名仓库替换或重跑期间将旧清单挂到新运行。
func (m *Module) readReportCI(ctx context.Context, r *http.Request, q reportCIQuery, access platformWindow) (reportCIResult, error) {
	id := chi.URLParam(r, "id")
	var zero reportCIResult
	req := q.Range
	window, err := report.Period(req.Kind, req.Day, req.End, req.Zone)
	if err != nil || req.Kind != "incident" && req.Kind != "release" || req.Iteration != "" || req.VerifyOnly || req.VerifyRisks ||
		req.Plan != "" && req.Kind != "release" || req.Plan == "" && req.Base != "" || (q.Run == "") != (q.Revision == "") {
		return zero, errReportCI
	}
	p, rr, target, err := m.reportCIBinding(ctx, id, q, access)
	if err != nil {
		return zero, errReportCI
	}
	// 用户选中运行后可能需要多次平台读取。每次建立连接前重新检查本机账号、仓库和原窗口，
	// 只允许 GET。归档项目的历史核对仍遵循只读规则，不借用评审写操作的权限。
	// 接收 remote（ResolvedRemote，实际连接）与 method（string，HTTP 方法），返回本次是否允许派发。查询失败时拒绝连接。
	dispatch := platformDispatchCheck(func(remote ResolvedRemote, method string) bool {
		return method == http.MethodGet && remote == rr && m.collabConnectionCurrent(ctx, p, remote) && access.current(m, r)
	})
	guarded := context.WithValue(ctx, platformDispatchKey{}, dispatch)
	base, repo, err := m.issueRepoIdentity(guarded, rr, true)
	if err != nil {
		return zero, errReportCI
	}
	source := timelineHash([]any{q.Version, ciSource(p, rr), repo})
	result := reportCIResult{Provider: rr.Provider, Runs: []reportCIRow{}, Artifacts: []report.Artifact{}}
	if q.Run == "" {
		rows, partial, e := m.reportRuns(guarded, rr, base, target)
		if e != nil || len(rows) > 20 {
			return zero, errReportCI
		}
		result.Partial = partial
		seen := map[int64]bool{}
		for _, row := range rows {
			if row.ID <= 0 || seen[row.ID] || !reviewSHA.MatchString(row.HeadSHA) || row.UpdatedAt.IsZero() {
				result.Partial = true
				continue
			}
			seen[row.ID] = true
			if !window.IncludesRun(row.UpdatedAt, row.HeadSHA, target) {
				continue
			}
			result.Runs = append(result.Runs, reportCIRow{ID: strconv.FormatInt(row.ID, 10), Revision: ciRevision(source, row), SHA: row.HeadSHA, Status: report.CIStatus(row.Status, row.Conclusion), Attempt: row.RunAttempt, At: row.UpdatedAt.UTC()})
		}
	} else {
		runID, e := strconv.ParseInt(q.Run, 10, 64)
		if e != nil || runID <= 0 || strconv.FormatInt(runID, 10) != q.Run {
			return zero, errReportCI
		}
		// check 无参数，返回固定运行是否仍与本份报告的快照一致。任何错误都丢弃未交付的清单，不自动重试。
		check := func() bool {
			run, _, e := m.readCIRun(guarded, rr, base, runID)
			return e == nil && reviewSHA.MatchString(run.HeadSHA) && window.IncludesRun(run.UpdatedAt, run.HeadSHA, target) && ciRevision(source, run) == q.Revision
		}
		if !check() {
			return zero, errReportCI
		}
		artifacts, partial, e := m.reportArtifacts(guarded, rr, base, runID)
		if e != nil || !check() {
			return zero, errReportCI
		}
		result.Partial = partial
		now := time.Now().UTC()
		for _, row := range artifacts {
			item, ok := report.ArtifactFact(row.Name, row.Bytes, row.Digest, row.Expired, row.Expires, now)
			if !ok {
				result.Hidden++
				continue
			}
			result.Artifacts = append(result.Artifacts, item)
		}
	}
	// 平台与本地数据库没有共同事务。交付前重新核验当前项目、账号和凭据，期间变更时不把旧账号结果交给窗口。
	_, latestRepo, e := m.issueRepoIdentity(guarded, rr, true)
	if e != nil || latestRepo != repo {
		return zero, errReportCI
	}
	current, latest, sha, e := m.reportCIBinding(ctx, id, q, access)
	if e != nil || ctx.Err() != nil || sha != target || ciSource(current, latest) != ciSource(p, rr) || latest.Token != rr.Token {
		return zero, errReportCI
	}
	result.Checked = time.Now().UTC()
	return result, nil
}

// handleReportCI 接收 w（HTTP 响应）与 r（项目范围的主动核对请求），无返回值。总时限覆盖身份、平台清单和复核，失败不记录响应原文。
func (m *Module) handleReportCI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	access := m.platformWindow(r)
	var query reportCIQuery
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if !decodeProjectRequest(w, r, &query) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if !access.current(m, r) {
		writeErr(w, 409, errReportCI)
		return
	}
	data, err := m.readReportCI(ctx, r, query, access)
	if err != nil || !access.current(m, r) || ctx.Err() != nil {
		writeErr(w, 409, errReportCI)
		return
	}
	writeJSON(w, 200, data)
}
