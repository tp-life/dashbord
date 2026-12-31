// 合并请求建单适配。分支列表仅供选取，任何写入都必须重新读取两个精确分支，不能信任列表顺序或缓存提交。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"dashbord/modules/projects/domain/repository"
	"github.com/go-chi/chi/v5"
)

// supportsReviewDraft 接收 provider（平台名），返回能否明确提交草稿，无错误。
// Gitea 的进行中前缀由实例自行配置，不能猜测某个标题一定会阻止正式发布。
func supportsReviewDraft(provider string) bool {
	return provider == GitProviderGitHub || provider == GitProviderGitLab
}

// reviewBranchInfo 兼容 GitHub 的 sha 和 GitLab、Gitea 的 id。仅向界面暴露名称，不转发平台自带地址。
type reviewBranchInfo struct {
	Name   string
	Commit struct{ SHA, ID string }
}

// branchesURL 根据当前计划返回固定分支列表端点，无参数及错误。仓库地址来自已验证的账号配置。
func (p reviewPlan) branchesURL() string {
	if p.remote.Provider == GitProviderGitLab {
		return p.repoURL + "/repository/branches"
	}
	return p.repoURL + "/branches"
}

// reviewBranchSHA 按 ctx（时限）、plan（平台与仓库）、name（短分支名）返回完整提交或核对错误。
// 将带斜杠的名称视为单个分支参数，并检查平台实际返回的名字，防止改名重定向与同名前缀匹配。
func (m *Module) reviewBranchSHA(ctx context.Context, plan reviewPlan, name string) (string, error) {
	if !repository.ReviewBranch(name) {
		return "", errors.New("无效的远端分支名")
	}
	var b reviewBranchInfo
	if err := m.reviewRead(ctx, plan.remote, plan.branchesURL()+"/"+url.PathEscape(name), &b); err != nil {
		return "", err
	}
	sha := b.Commit.ID
	if plan.remote.Provider == GitProviderGitHub {
		sha = b.Commit.SHA
	}
	if b.Name != name || !reviewSHA.MatchString(sha) {
		return "", errors.New("分支已变更或没有完整提交，请重新选择")
	}
	return sha, nil
}

// handleReviewBranches 以 w（响应流）和 r（含项目、页码、来源的请求）返回一页分支，无返回值。
// 来源变更、权限不足或页码无效均明确提示。只读查询无需事务，单页限时以免阻塞手动输入。
func (m *Module) handleReviewBranches(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	window := m.platformWindow(r)
	if !window.current(m, r) {
		writeErr(w, 409, errors.New("请重新核对分支访问身份"))
		return
	}
	page, err := strconv.Atoi(r.URL.Query().Get("page"))
	if err != nil || page < 1 || page > 10000 {
		writeErr(w, 400, errors.New("无效的分支页码"))
		return
	}
	p, err := m.st.GetProject(chi.URLParam(r, "id"))
	if err != nil {
		storeErr(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	ctx = window.guard(ctx, m, r, p, time.Time{}, nil)
	plan, err := m.reviewAccount(ctx, p, r.URL.Query().Get("source_key"))
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	size := "per_page"
	if plan.remote.Provider == GitProviderGitea {
		size = "limit"
	}
	var raw []reviewBranchInfo
	if err = m.reviewRead(ctx, plan.remote, plan.branchesURL()+"?page="+strconv.Itoa(page)+"&"+size+"=30", &raw); err != nil {
		writeErr(w, 502, err)
		return
	}
	if !m.reviewBindingCurrent(ctx, p, plan.remote) || !window.current(m, r) {
		writeErr(w, 409, errors.New("项目或平台账号已变化，请重新读取分支"))
		return
	}
	names := make([]string, 0, len(raw))
	for _, branch := range raw {
		if repository.ReviewBranch(branch.Name) {
			names = append(names, branch.Name)
		}
	}
	writeJSON(w, 200, map[string]any{"branches": names, "more": len(raw) >= 30})
}

// proposalVersion 以 ctx（时限）、plan（账号）、p（建单字段）、body（正文）生成预览或返回校验错误。
// GitLab 的草稿前缀必须直接展示给用户，防止正式请求被标题悄悄改成草稿。已推送内容相同的分支无需建单。
func (m *Module) proposalVersion(ctx context.Context, plan reviewPlan, p repository.ReviewProposal, body string) (repository.ReviewVersion, error) {
	v := repository.ReviewVersion{From: p.From, To: p.To, Title: p.Title, Draft: p.Draft}
	if err := p.Validate(body, supportsReviewDraft(plan.remote.Provider)); err != nil {
		return v, err
	}
	if plan.remote.Provider == GitProviderGitLab {
		lower := strings.ToLower(p.Title)
		prefixed := strings.HasPrefix(lower, "draft:") || strings.HasPrefix(lower, "[draft]") || strings.HasPrefix(lower, "(draft)")
		if prefixed && !p.Draft {
			return v, errors.New("该标题会触发 GitLab 草稿，请勾选远端草稿或调整标题")
		}
		if p.Draft && !prefixed {
			v.Title = "Draft: " + p.Title
		}
		if utf8.RuneCountInString(v.Title) > 255 {
			return v, errors.New("含草稿前缀的标题超过 255 个字符")
		}
	}
	var err error
	v.Base, err = m.reviewBranchSHA(ctx, plan, p.To)
	if err != nil {
		return v, err
	}
	v.Head, err = m.reviewBranchSHA(ctx, plan, p.From)
	if err != nil {
		return v, err
	}
	if v.Head == v.Base {
		return v, errors.New("源与目标指向相同提交，没有可提交的变更")
	}
	return v, nil
}

// proposalPayload 接收 body（用户确认的原文），返回各平台建单字段，无错误。
// 不设置自动合并、删除来源或跨仓库参数。请求中的标题和分支来自刚核验的计划。
func (p reviewPlan) proposalPayload(body string) map[string]any {
	v := p.preview
	if p.remote.Provider == GitProviderGitLab {
		return map[string]any{"source_branch": v.From, "target_branch": v.To, "title": v.Title, "description": body}
	}
	fields := map[string]any{"title": v.Title, "head": v.From, "base": v.To, "body": body}
	if p.remote.Provider == GitProviderGitHub {
		fields["draft"] = v.Draft
	}
	return fields
}

// createdReview 接收 ctx（剩余时限）、plan（已批准目标）、in（原始选择）、raw（创建回执）。
// 仅返回回读后匹配的新编号。平台只接受分支名，写入期间分支仍可推进，任何不确定情况都返回零，禁止自动补发。
func (m *Module) createdReview(ctx context.Context, plan reviewPlan, in repository.ReviewIntent, raw []byte) int {
	var created, d reviewDetail
	if json.Unmarshal(raw, &created) != nil || created.ID <= 0 {
		return 0
	}
	lab := plan.remote.Provider == GitProviderGitLab
	n := created.Number
	if lab {
		n = created.IID
	}
	if n <= 0 || m.reviewRead(ctx, plan.remote, plan.detailURL+"/"+strconv.Itoa(n), &d) != nil || d.ID != created.ID {
		return 0
	}
	number, source, target, body := d.Number, d.Head.Repo.ID, d.Base.Repo.ID, d.Body
	if lab {
		number, source, target, body = d.IID, d.SourceProject, d.TargetProject, d.Description
	}
	if n != number || source != plan.repoID || target != plan.repoID || body != in.Body {
		return 0
	}
	v, err := m.reviewVersion(ctx, plan, d)
	want := plan.preview
	if err != nil || !v.Open || v.AuthorID != plan.actor || v.Title != want.Title || v.Draft != want.Draft || v.From != want.From ||
		v.To != want.To || v.Head != want.Head || v.Base != want.Base {
		return 0
	}
	return n
}
