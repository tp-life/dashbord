// 平台评审适配器只访问账号配置派生的固定路径。页面链接仅供用户手动跳转，不能成为凭据目的地。
package projects

import (
	"context"
	"dashbord/modules/projects/domain/repository"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"
)

// reviewUser 兼容平台登录名差异。授权绑定数字身份，昵称仅用于展示。
type reviewUser struct {
	ID              int64
	Login, Username string
}

// reviewDetail 保留远端对象、分支、检查结论与更新时间，遇到缺失版本不能退回列表快照。
type reviewDetail struct {
	Refs              reviewDiffRefs                `json:"diff_refs"`
	Pipeline          *struct{ SHA, Status string } `json:"head_pipeline"`
	ID                int64
	Number, IID       int
	Title, State, SHA string
	Body, Description string
	Draft, Merged     bool
	MergedAt          *time.Time `json:"merged_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	User, Author      reviewUser
	Head, Base        struct {
		Ref, SHA string
		Repo     struct{ ID int64 }
	}
	Mergeable     *bool
	MergeState    string `json:"mergeable_state"`
	Source        string `json:"source_branch"`
	Target        string `json:"target_branch"`
	SourceProject int64  `json:"source_project_id"`
	TargetProject int64  `json:"target_project_id"`
	Status        string `json:"detailed_merge_status"`
	Conflicts     bool   `json:"has_conflicts"`
}

// reviewPreview 仅返回批准所需信息。服务端核验用的地址、凭据及摘要均不下发。
type reviewPreview struct {
	Line   *repository.ReviewLine `json:"line,omitempty"`
	Policy *reviewPolicy          `json:"policy,omitempty"`
	repository.ReviewVersion
	Account  string `json:"account"`
	Login    string `json:"login"`
	Instance string `json:"instance"`
	Repo     string `json:"repo"`
	Provider string `json:"provider"`
	Ticket   string `json:"ticket,omitempty"`
}

// reviewPlan 是当前请求内的临时执行参数，不能写入缓存、同步、备份或日志。
type reviewPlan struct {
	refs                       reviewDiffRefs
	preview                    reviewPreview
	remote                     ResolvedRemote
	repoURL, detailURL, digest string
	actor, repoID              int64
}

// reviewRead 用 ctx（限时上下文）、rr（固定账号）、endpoint（平台地址）解码到 out（响应指针）。
// 返回脱敏错误或 nil。拒绝跳转与凭据回退，防止两次读取使用不同身份。
func (m *Module) reviewRead(ctx context.Context, rr ResolvedRemote, endpoint string, out any) error {
	data, status, err := m.platformRequest(ctx, rr, http.MethodGet, endpoint, nil, true)
	if status == 429 {
		return errors.New("平台限流，请稍后重新预览")
	}
	if err != nil || status != 200 || json.Unmarshal(data, out) != nil {
		return errors.New("无法核对平台身份或版本，请检查权限和平台链接")
	}
	return nil
}

// reviewVersion 接收 ctx（请求上下文）、plan（已核对的仓库）、d（平台详情），返回统一评审版本或读取错误。
// GitLab 差异的起点可能落后于目标分支，Gitea 基准也可能是共同祖先，因此额外读取当前分支提交。
func (m *Module) reviewVersion(ctx context.Context, plan reviewPlan, d reviewDetail) (repository.ReviewVersion, error) {
	rr := plan.remote
	v := repository.ReviewVersion{Title: d.Title, Head: d.Head.SHA, Base: d.Base.SHA, From: d.Head.Ref, To: d.Base.Ref, AuthorID: d.User.ID,
		Open: d.State == "open" && !d.Merged && d.MergedAt == nil, Draft: d.Draft, CanMerge: d.Mergeable != nil && *d.Mergeable}
	switch rr.Provider {
	case GitProviderGitHub:
		v.CanMerge = v.CanMerge && (d.MergeState == "clean" || d.MergeState == "has_hooks")
	case GitProviderGitLab:
		v.Head, v.From, v.To, v.AuthorID = d.SHA, d.Source, d.Target, d.Author.ID
		v.Open = d.State == "opened" && d.MergedAt == nil
		v.CanMerge = d.Status == "mergeable" && !d.Conflicts
	}
	if rr.Provider != GitProviderGitHub {
		sha, err := m.reviewBranchSHA(ctx, plan, v.To)
		if err != nil {
			return v, err
		}
		v.Base = sha
	}
	if !reviewSHA.MatchString(v.Base) || !reviewSHA.MatchString(v.Head) {
		return v, errors.New("平台未提供完整提交，无法确认评审")
	}
	return v, nil
}

// reviewAccount 接收 ctx（时限）、p（项目）、source（来源摘要），返回核实过的账号和仓库计划或错误。
// 先比对页面来源，再向固定实例核对数字身份。建单和操作已有请求必须执行相同检查。
func (m *Module) reviewAccount(ctx context.Context, p *Project, source string) (reviewPlan, error) {
	var plan reviewPlan
	rr := m.resolveProjectRemote(ctx, p)
	if p.Archived || !rr.Authed || rr.Token == "" || rr.RepoPath == "" || rr.AccountID == "" {
		return plan, errors.New("项目已归档或没有可用的平台账号")
	}
	if source != repository.ReviewSource(p.ID, rr.Provider, rr.BaseURL, rr.RepoPath, p.RepoRemote) {
		return plan, errors.New("仓库来源或提交已过期，请刷新列表")
	}
	repo, id, err := m.issueRepoIdentity(ctx, rr, true)
	if err != nil {
		return plan, err
	}
	api, path := m.githubAPIBase(rr), "/pulls/"
	switch rr.Provider {
	case GitProviderGitLab:
		api, path = rr.BaseURL+"/api/v4", "/merge_requests/"
	case GitProviderGitea:
		api = rr.BaseURL + "/api/v1"
	}
	var actor reviewUser
	if err = m.reviewRead(ctx, rr, api+"/user", &actor); err != nil {
		return plan, err
	}
	login := actor.Login
	if rr.Provider == GitProviderGitLab {
		login = actor.Username
	}
	if actor.ID <= 0 || strings.TrimSpace(login) == "" {
		return plan, errors.New("无法核对当前平台用户")
	}
	plan = reviewPlan{remote: rr, actor: actor.ID, repoID: id, repoURL: repo, detailURL: repo + strings.TrimSuffix(path, "/")}
	plan.preview = reviewPreview{Account: rr.AccountName, Login: login, Repo: rr.RepoPath, Instance: rr.BaseURL, Provider: rr.Provider}
	return plan, nil
}

// inspectReview 以 ctx（时限）、p（项目）、n（编号，零表示建单）、in（选择）生成执行计划或拒绝原因。
// 建单核对分支实时提交，已有请求核对对象身份和源提交。两类操作都绑定原文、平台账号与凭据版本。
func (m *Module) inspectReview(ctx context.Context, p *Project, n int, in repository.ReviewIntent) (reviewPlan, error) {
	plan, err := m.reviewAccount(ctx, p, in.Source)
	if err != nil {
		return plan, err
	}
	rr, id := plan.remote, plan.repoID
	var d reviewDetail
	if n == 0 {
		if in.Proposal == nil || in.Action != "create" {
			return plan, errors.New("缺少建单内容")
		}
		plan.preview.ReviewVersion, err = m.proposalVersion(ctx, plan, *in.Proposal, in.Body)
		if err != nil {
			return plan, err
		}
	} else {
		if err = m.reviewSubject(ctx, p.ID, &plan, n, in, &d); err != nil {
			return plan, err
		}
		v := plan.preview.ReviewVersion
		if err = in.Validate(v, plan.actor); err != nil {
			return plan, err
		}
		if in.Action == "inline" {
			page, readErr := m.reviewDiff(ctx, plan, d, in.Anchor.Page)
			if readErr != nil {
				return plan, readErr
			}
			var rows []repository.ReviewLine
			for _, file := range page.Files {
				if file.Path == in.Anchor.Path {
					rows = append(rows, file.Lines...)
				}
			}
			row, lineErr := repository.FindReviewLine(rows, *in.Anchor)
			if lineErr != nil {
				return plan, lineErr
			}
			plan.preview.Line = &row
			plan.refs = d.Refs
		}
		if in.Action == "merge" || in.Action == "approve" {
			plan.preview.Policy = m.reviewRules(ctx, plan, d)
		}
		if rr.Provider == GitProviderGitea && (in.Action == "inline" || in.Action == "approve") {
			if err = m.ensureNoPendingReview(ctx, plan); err != nil {
				return plan, err
			}
		}
		// 检查、保护规则和待发评论可能跨多页。分别在预览、确认的最后核对版本，
		// 防止查询期间目标分支推进或请求被改投。普通行内评论已在差异读取末尾复核。
		if plan.preview.Policy != nil || rr.Provider == GitProviderGitea && in.Action == "inline" {
			if err = m.verifyReviewSnapshot(ctx, plan, d); err != nil {
				return plan, err
			}
		}
	}
	plan.digest, err = partialDigest(p.ID, p.UpdatedAt, p.GitAccountID, rr.AccountID, rr.Token, rr.TokenSource, rr.ViaProxy, plan.actor, plan.repoURL, id, n, d, plan.preview, in)
	return plan, err
}

// verifyReviewSnapshot 接收 ctx（context.Context，原请求剩余时限）、plan（reviewPlan，已核验账号与版本）
// 和 before（reviewDetail，附加读取前的详情）。成功返回 nil，中途改版、关闭或读取失败返回错误。
// 比较解码后的字段值，不能按指针地址比较合并状态和流水线。GitLab、Gitea 还要独立核对目标分支最新提交。
func (m *Module) verifyReviewSnapshot(ctx context.Context, plan reviewPlan, before reviewDetail) error {
	var after reviewDetail
	if err := m.reviewRead(ctx, plan.remote, plan.detailURL, &after); err != nil {
		return err
	}
	changed := errors.New("读取期间评审版本已变化，请刷新并重新核对")
	if !reflect.DeepEqual(before, after) {
		return changed
	}
	current, err := m.reviewVersion(ctx, plan, after)
	if err != nil || !current.Open || current != plan.preview.ReviewVersion {
		return changed
	}
	return nil
}

// reviewBindingCurrent 接收 ctx（context.Context，剩余时限）、p（*Project，初始快照）和 rr（ResolvedRemote，平台账号）。
// 返回项目和账号是否仍可用于交付本次结果。网络请求不持数据库事务，结束后重新读取，撤权、归档或查询失败均不可继续。
func (m *Module) reviewBindingCurrent(ctx context.Context, p *Project, rr ResolvedRemote) bool {
	if ctx.Err() != nil {
		return false
	}
	current, err := m.st.GetProject(p.ID)
	return err == nil && !current.Archived && current.UpdatedAt.Equal(p.UpdatedAt) &&
		m.resolveProjectRemote(ctx, current) == rr && ctx.Err() == nil
}

// request 接收 n（请求编号）和 in（已核验选择），返回方法、固定端点和最小负载。未知动作返回空值，禁止默认写入。
// 普通评论和关闭没有提交条件参数，执行前须重读版本。批准和合并还要交给平台核对精确提交。
func (p reviewPlan) request(n int, in repository.ReviewIntent) (string, string, map[string]string) {
	lab := p.remote.Provider == GitProviderGitLab
	u := p.detailURL
	switch in.Action {
	case "comment":
		if lab {
			u += "/notes"
		} else {
			u = p.repoURL + "/issues/" + strconv.Itoa(n) + "/comments"
		}
		return http.MethodPost, u, map[string]string{"body": in.Body}
	case "close":
		if lab {
			return http.MethodPut, u, map[string]string{"state_event": "close"}
		}
		return http.MethodPatch, u, map[string]string{"state": "closed"}
	case "approve":
		if lab {
			return http.MethodPost, u + "/approve", map[string]string{"sha": in.Head}
		}
		event := "APPROVE"
		if p.remote.Provider == GitProviderGitea {
			event = "APPROVED"
		}
		return http.MethodPost, u + "/reviews", map[string]string{"commit_id": in.Head, "event": event}
	case "merge":
		if lab {
			return http.MethodPut, u + "/merge", map[string]string{"sha": in.Head}
		}
		if p.remote.Provider == GitProviderGitea {
			return http.MethodPost, u + "/merge", map[string]string{"Do": "merge", "head_commit_id": in.Head}
		}
		return http.MethodPut, u + "/merge", map[string]string{"merge_method": "merge", "sha": in.Head}
	}
	return "", "", nil
}

// reviewSubject 接收 ctx（时限）、project（项目标识）、plan（账号与仓库）、n（请求编号）、in（来源）及 d（详情接收器）。
// 返回读取或来源错误。只读定位与外发共享同一对象、分支和源提交检查，不以页面编号替代身份。
func (m *Module) reviewSubject(ctx context.Context, project string, plan *reviewPlan, n int, in repository.ReviewIntent, d *reviewDetail) error {
	rr, id := plan.remote, plan.repoID
	if !reviewSHA.MatchString(in.Head) {
		return errors.New("提交版本无效")
	}
	plan.detailURL += "/" + strconv.Itoa(n)
	if err := m.reviewRead(ctx, rr, plan.detailURL, d); err != nil {
		return err
	}
	number, target := d.Number, d.Base.Repo.ID
	if rr.Provider == GitProviderGitLab {
		number, target = d.IID, d.TargetProject
	}
	if number != n || target != 0 && target != id || d.ID <= 0 || strconv.FormatInt(d.ID, 10) != in.Object || repository.DevelopmentID("review", project, rr.Provider, rr.BaseURL, id, d.ID) == "" {
		return errors.New("评审来源或编号已变化，请重新选择")
	}
	v, err := m.reviewVersion(ctx, *plan, *d)
	if err != nil {
		return err
	}

	if !v.Open || v.Head != in.Head {
		return errors.New("评审版本已过期，请刷新列表并重新核对")
	}
	plan.preview.ReviewVersion = v
	return nil
}
