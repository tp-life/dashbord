// 项目发布预览负责生成版本建议与变更说明。写入只接受指定提交及目标的新协议。
package projects

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/release"

	"github.com/go-chi/chi/v5"
)

var semverRe = regexp.MustCompile(`^(v?)(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

type semver struct {
	prefix              string
	major, minor, patch int
	pre                 string
}

// parseSemver 解析 s（string）用于版本建议，返回 semver 和是否识别。未识别时不抛错，实际发布另行严格校验。
func parseSemver(s string) (semver, bool) {
	m := semverRe.FindStringSubmatch(s)
	if m == nil {
		return semver{}, false
	}
	a, _ := strconv.Atoi(m[2])
	b, _ := strconv.Atoi(m[3])
	c, _ := strconv.Atoi(m[4])
	return semver{prefix: m[1], major: a, minor: b, patch: c, pre: m[5]}, true
}

// String 无参数，返回版本建议字符串，无错误。
func (v semver) String() string {
	return fmt.Sprintf("%s%d.%d.%d%s", v.prefix, v.major, v.minor, v.patch, v.pre)
}

// bump 按 level（string，升级级别）返回下一个 semver，无异常。预发布版本优先转正式版。
func (v semver) bump(level string) semver {
	if v.pre != "" {
		v.pre = ""
		return v
	}
	switch level {
	case "major":
		if v.major == 0 { // 初始开发版本的不兼容改动提升次版本。
			return semver{prefix: v.prefix, major: 0, minor: v.minor + 1}
		}
		return semver{prefix: v.prefix, major: v.major + 1}
	case "minor":
		return semver{prefix: v.prefix, major: v.major, minor: v.minor + 1}
	}
	return semver{prefix: v.prefix, major: v.major, minor: v.minor, patch: v.patch + 1}
}

// ChangeGroup 是更新说明中同类变更的分组。
type ChangeGroup struct {
	Key     string   `json:"key"`
	Title   string   `json:"title"`
	Commits []Commit `json:"commits"`
}

var conventional = regexp.MustCompile(`^(\w+)(\([^)]*\))?(!)?[:：]\s*(.+)$`)

// classify 根据 c（Commit）的中英文提交约定返回分组键与说明字符串，未匹配时归入其它，不报错。
func classify(c Commit) (key, text string) {
	subj := strings.TrimSpace(c.Subject)
	breaking := strings.Contains(c.Body, "BREAKING CHANGE")
	if m := conventional.FindStringSubmatch(subj); m != nil {
		text = m[4]
		if m[2] != "" {
			text = strings.Trim(m[2], "()") + "：" + text
		}
		if breaking || m[3] == "!" {
			return "breaking", text
		}
		switch strings.ToLower(m[1]) {
		case "feat", "feature":
			return "feat", text
		case "fix", "perf", "hotfix":
			return "fix", text
		case "chore", "ci", "build", "docs", "style", "test", "refactor":
			return "other", text
		}
		return "other", subj
	}
	if breaking {
		return "breaking", subj
	}
	for _, p := range []string{"新增", "添加", "支持", "新功能"} {
		if strings.HasPrefix(subj, p) {
			return "feat", subj
		}
	}
	for _, p := range []string{"修复", "修正", "fix "} {
		if strings.HasPrefix(strings.ToLower(subj), p) {
			return "fix", subj
		}
	}
	return "other", subj
}

// groupCommits 根据 commits（[]Commit）返回非空变更分组和建议升级级别，无异常。
func groupCommits(commits []Commit) ([]ChangeGroup, string) {
	groups := []ChangeGroup{{Key: "breaking", Title: "不兼容变更"}, {Key: "feat", Title: "新功能"}, {Key: "fix", Title: "修复"}, {Key: "other", Title: "其它"}}
	idx := map[string]int{"breaking": 0, "feat": 1, "fix": 2, "other": 3}
	for _, c := range commits {
		if len(c.Parents) > 1 {
			continue // 合并提交会重复计算分支内容。
		}
		key, text := classify(c)
		c.Subject = text
		groups[idx[key]].Commits = append(groups[idx[key]].Commits, c)
	}
	level := "patch"
	switch {
	case len(groups[0].Commits) > 0:
		level = "major"
	case len(groups[1].Commits) > 0:
		level = "minor"
	}
	out := groups[:0]
	for _, g := range groups {
		if len(g.Commits) > 0 {
			out = append(out, g)
		}
	}
	return out, level
}

// changelog 将 groups（[]ChangeGroup）格式化为更新说明字符串，无错误。
func changelog(groups []ChangeGroup) string {
	var b strings.Builder
	for _, g := range groups {
		fmt.Fprintf(&b, "### %s\n\n", g.Title)
		for _, c := range g.Commits {
			fmt.Fprintf(&b, "- %s (%s)\n", c.Subject, shortSHA(c.SHA))
		}
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// TagInfo 用于展示近期标签，最终执行时需再次解析到实际提交。
type TagInfo struct {
	Name    string    `json:"name"`
	SHA     string    `json:"sha"`
	At      time.Time `json:"at"`
	Subject string    `json:"subject"`
}

// gitTags 在 ctx（context.Context）下读取 dir（string）中最近 limit（int）个标签，返回 []TagInfo 或命令错误。
func gitTags(ctx context.Context, dir string, limit int) ([]TagInfo, error) {
	out, err := runGit(ctx, dir, "for-each-ref", "--sort=-creatordate", "--count="+strconv.Itoa(limit),
		"--format=%(refname:strip=2)%00%(if)%(*objectname)%(then)%(*objectname)%(else)%(objectname)%(end)%00%(creatordate:unix)%00%(contents:subject)", "refs/tags")
	if err != nil {
		return nil, err
	}
	list := []TagInfo{}
	for _, ln := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		f := strings.Split(ln, "\x00")
		if len(f) < 4 {
			continue
		}
		sec, _ := strconv.ParseInt(f[2], 10, 64)
		// Git 自行选择附注对象的目标，不能按固定 40 位截断 SHA-256 仓库的标识。
		list = append(list, TagInfo{Name: f[0], SHA: f[1], At: time.Unix(sec, 0).UTC(), Subject: f[3]})
	}
	return list, nil
}

// ReleasePlan 是一次只读预览，含可供用户重新确认的历史计划，不代表已经授权执行。
type ReleasePlan struct {
	BaseSHA       string            `json:"base_sha,omitempty"`
	RangeWarning  string            `json:"range_warning,omitempty"`
	HeadSHA       string            `json:"head_sha"`
	Source        string            `json:"source_key"`
	Target        string            `json:"target"`
	Destination   string            `json:"destination"`
	PushError     string            `json:"push_error,omitempty"`
	History       []release.Plan    `json:"history"`
	LastTag       string            `json:"last_tag"`
	Commits       int               `json:"commits"`
	Groups        []ChangeGroup     `json:"groups"`
	Level         string            `json:"level"`
	Suggestions   map[string]string `json:"suggestions"`
	Suggested     string            `json:"suggested"`
	Changelog     string            `json:"changelog"`
	Tags          []TagInfo         `json:"tags"`
	Branch        string            `json:"branch"`
	Default       string            `json:"default_branch"`
	Dirty         bool              `json:"dirty"`
	Unpushed      int               `json:"unpushed"`
	Remote        string            `json:"remote"`
	TagWorkflows  []string          `json:"tag_workflows"`
	GitHub        bool              `json:"github"`
	Provider      string            `json:"provider"`
	ProviderLabel string            `json:"provider_label"`
	CanRelease    bool              `json:"can_release"`
}

// releasePlan 在 ctx（context.Context）下为 dir、ghRepo、defBranch（均为 string）生成 *ReleasePlan。
// 仓库不可读或无提交时返回错误，范围读取不完整时只保留手动输入和续办。说明与上次标签固定到同一个预览提交。
func (m *Module) releasePlan(ctx context.Context, dir string, ghRepo, defBranch string) (*ReleasePlan, error) {
	st, err := gitStatus(ctx, dir)
	if err != nil {
		return nil, err
	}
	if st.HeadSHA == "" {
		return nil, errors.New("仓库还没有提交")
	}
	plan := &ReleasePlan{HeadSHA: st.HeadSHA, Branch: st.Branch, Default: defBranch, Dirty: st.Dirty(), Unpushed: st.Ahead, Suggestions: map[string]string{}, TagWorkflows: []string{}}
	if st.Upstream == "" {
		plan.Unpushed = -1 // 上游未知时不能宣称没有待推送提交。
	}
	plan.Tags, err = gitTags(ctx, dir, 20)
	if err != nil {
		return nil, err
	}

	// 固定到标签解引用后的提交。即使标签不在近期二十条之内，范围编辑器仍能复现初始建议。
	if out, e := runGit(ctx, dir, "--no-replace-objects", "describe", "--tags", "--abbrev=0", st.HeadSHA); e == nil {
		plan.LastTag = strings.TrimSpace(string(out))
		sha, e := runGit(ctx, dir, "--no-replace-objects", "rev-parse", "--verify", "refs/tags/"+plan.LastTag+"^{commit}")
		if e != nil {
			return nil, e
		}
		plan.BaseSHA = strings.TrimSpace(string(sha))
	}
	// 范围不完整只禁用自动填充。允许手写说明及载入已有计划，不能把被截断的列表用于推荐升级。
	commits, rangeErr := releaseCommits(ctx, dir, plan.BaseSHA, st.HeadSHA)
	if rangeErr != nil {
		plan.RangeWarning = rangeErr.Error()
	}
	plan.Commits = len(commits)
	plan.Groups, plan.Level = groupCommits(commits)
	plan.Changelog = changelog(plan.Groups)

	base, ok := parseSemver(plan.LastTag)
	if !ok {
		base = semver{prefix: "v"}
		if plan.LastTag == "" {
			plan.Suggested = "v0.1.0"
		}
	}
	for _, l := range []string{"patch", "minor", "major"} {
		plan.Suggestions[l] = base.bump(l).String()
	}
	if plan.RangeWarning != "" {
		plan.Suggested = ""
	} else if plan.Suggested == "" {
		plan.Suggested = plan.Suggestions[plan.Level]
	}
	for _, w := range localWorkflows(dir) {
		if len(w.Tags) > 0 {
			plan.TagWorkflows = append(plan.TagWorkflows, w.File)
		}
	}
	if ghRepo != "" {
		if _, _, err := m.gh.auth.token(ctx); err == nil {
			plan.GitHub = true
		}
	}
	return plan, nil
}

// handleReleasePlan 读取 r（*http.Request）的项目并将预览写入 w（http.ResponseWriter）。
// 无返回值。读取历史失败时不能把未完成的发布显示为空，目标不唯一时仅允许本地建标签。
func (m *Module) handleReleasePlan(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "private, no-store")
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	info := m.syncRemote(r.Context(), p, dir)
	if info == nil {
		writeErr(w, 400, errors.New("无法核对本地仓库"))
		return
	}
	plan, err := m.releasePlan(r.Context(), dir, p.GithubRepo, p.DefaultBranch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	plan.Provider = rr.Provider
	plan.ProviderLabel = providerLabel(rr.Provider)
	dest := releaseTarget(r.Context(), dir, p, info, rr)
	if dest.source == "" {
		writeErr(w, http.StatusConflict, errors.New(dest.problem))
		return
	}
	plan.Remote = info.RemoteName
	plan.Source, plan.Target, plan.Destination, plan.PushError = dest.source, dest.target, info.Remote, dest.problem
	plan.CanRelease = rr.Capabilities().Releases && matchesReviewRemote(rr, info.Remote) && dest.problem == ""
	plan.History, err = m.st.releasePlans(p.ID)
	if err != nil {
		storeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, plan)
}

// rejectLegacyRelease 对缺少固定提交的 r（*http.Request）向 w（http.ResponseWriter）返回 410，无返回值。
// 旧客户端不能把刷新后的 HEAD 当作原先审批的目标。
func rejectLegacyRelease(w http.ResponseWriter, r *http.Request) {
	writeErr(w, http.StatusGone, errors.New("请更新客户端并重新确认版本、目标和完整提交"))
}

// mountRelease 将只读中心、预览及分别受权限限制的保存、执行入口挂到 r（chi.Router），无返回值或运行时错误。
func (m *Module) mountRelease(r chi.Router) {
	r.Get("/projects-hub/{id}/release", m.handleReleasePlan)
	r.Get("/projects-hub/{id}/release/changes", m.handleReleaseChanges)
	r.Get("/projects-hub/{id}/release/center", m.handleReleaseCenter)
	r.Post("/projects-hub/{id}/release/plans", m.handleSaveReleaseIntent)
	r.Post("/projects-hub/{id}/release/reconcile", m.handleReconcileRelease)
	r.Post("/projects-hub/{id}/release", rejectLegacyRelease)
	r.Post("/projects-hub/{id}/release/v2", m.handleRelease)
}
