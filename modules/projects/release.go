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

	"github.com/tp-life/dashbord/pkg/workbench/events"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// A release here is: an annotated tag on HEAD with a generated changelog, pushed to the remote;
// optionally a GitHub Release. Building and uploading binaries is left to a tag-triggered workflow.

var semverRe = regexp.MustCompile(`^(v?)(\d+)\.(\d+)\.(\d+)(-[0-9A-Za-z.-]+)?(\+[0-9A-Za-z.-]+)?$`)

type semver struct {
	prefix              string
	major, minor, patch int
	pre                 string
}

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

func (v semver) String() string {
	return fmt.Sprintf("%s%d.%d.%d%s", v.prefix, v.major, v.minor, v.patch, v.pre)
}

// bump returns the next version; a pre-release is finished by dropping its suffix.
func (v semver) bump(level string) semver {
	if v.pre != "" {
		v.pre = ""
		return v
	}
	switch level {
	case "major":
		if v.major == 0 { // 0.x: breaking changes bump the minor version
			return semver{prefix: v.prefix, major: 0, minor: v.minor + 1}
		}
		return semver{prefix: v.prefix, major: v.major + 1}
	case "minor":
		return semver{prefix: v.prefix, major: v.major, minor: v.minor + 1}
	}
	return semver{prefix: v.prefix, major: v.major, minor: v.minor, patch: v.patch + 1}
}

// ChangeGroup is one section of the changelog.
type ChangeGroup struct {
	Key     string   `json:"key"` // breaking | feat | fix | other
	Title   string   `json:"title"`
	Commits []Commit `json:"commits"`
}

var conventional = regexp.MustCompile(`^(\w+)(\([^)]*\))?(!)?[:：]\s*(.+)$`)

// classify sorts a commit into a changelog group. Conventional commits are understood, and so are
// common Chinese prefixes (新增 / 修复).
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

func groupCommits(commits []Commit) ([]ChangeGroup, string) {
	groups := []ChangeGroup{{Key: "breaking", Title: "不兼容变更"}, {Key: "feat", Title: "新功能"}, {Key: "fix", Title: "修复"}, {Key: "other", Title: "其它"}}
	idx := map[string]int{"breaking": 0, "feat": 1, "fix": 2, "other": 3}
	for _, c := range commits {
		if len(c.Parents) > 1 {
			continue // merge commits repeat their branch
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

// TagInfo is an existing tag.
type TagInfo struct {
	Name    string    `json:"name"`
	SHA     string    `json:"sha"`
	At      time.Time `json:"at"`
	Subject string    `json:"subject"`
}

func gitTags(ctx context.Context, dir string, limit int) ([]TagInfo, error) {
	out, err := runGit(ctx, dir, "for-each-ref", "--sort=-creatordate", "--count="+strconv.Itoa(limit),
		"--format=%(refname:short)%00%(*objectname)%(objectname)%00%(creatordate:unix)%00%(contents:subject)", "refs/tags")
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
		sha := f[1]
		if len(sha) > 40 { // annotated: peeled commit first, then the tag object
			sha = sha[:40]
		}
		list = append(list, TagInfo{Name: f[0], SHA: sha, At: time.Unix(sec, 0).UTC(), Subject: f[3]})
	}
	return list, nil
}

// ReleasePlan is what the release dialog shows.
type ReleasePlan struct {
	LastTag       string            `json:"last_tag"`
	Commits       int               `json:"commits"`
	Groups        []ChangeGroup     `json:"groups"`
	Level         string            `json:"level"` // major | minor | patch
	Suggestions   map[string]string `json:"suggestions"`
	Suggested     string            `json:"suggested"`
	Changelog     string            `json:"changelog"`
	Tags          []TagInfo         `json:"tags"`
	Branch        string            `json:"branch"`
	Default       string            `json:"default_branch"`
	Dirty         bool              `json:"dirty"`
	Unpushed      int               `json:"unpushed"`
	Remote        string            `json:"remote"`
	TagWorkflows  []string          `json:"tag_workflows"`  // local workflows triggered by pushing tags
	GitHub        bool              `json:"github"`         // a GitHub Release can be created (kept for backward compatibility)
	Provider      string            `json:"provider"`       // github | gitlab | gitea | ""
	ProviderLabel string            `json:"provider_label"` // GitHub | GitLab | Gitea | ""
	CanRelease    bool              `json:"can_release"`    // a remote platform Release can be created
}

func (m *Module) releasePlan(ctx context.Context, dir string, ghRepo, defBranch string) (*ReleasePlan, error) {
	st, err := gitStatus(ctx, dir)
	if err != nil {
		return nil, err
	}
	if st.HeadSHA == "" {
		return nil, errors.New("仓库还没有提交")
	}
	plan := &ReleasePlan{Branch: st.Branch, Default: defBranch, Dirty: st.Dirty(), Unpushed: st.Ahead, Suggestions: map[string]string{}, TagWorkflows: []string{}}
	if st.Upstream == "" {
		plan.Unpushed = -1 // no upstream: unknown
	}
	if info, err := gitRepoInfo(ctx, dir); err == nil {
		plan.Remote = info.RemoteName
	}
	plan.Tags, _ = gitTags(ctx, dir, 20)

	var commits []Commit
	if out, err := runGit(ctx, dir, "describe", "--tags", "--abbrev=0", "HEAD"); err == nil {
		plan.LastTag = strings.TrimSpace(string(out))
		sha, err := runGit(ctx, dir, "rev-parse", "refs/tags/"+plan.LastTag+"^{commit}")
		if err != nil {
			return nil, err
		}
		if commits, err = gitLogRange(ctx, dir, strings.TrimSpace(string(sha)), st.HeadSHA, 500); err != nil {
			return nil, err
		}
	} else if commits, err = gitLog(ctx, dir, "HEAD", 0, 500); err != nil {
		return nil, err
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
	if plan.Suggested == "" {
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

func (m *Module) handleReleasePlan(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	m.syncRemote(r.Context(), p, dir)
	plan, err := m.releasePlan(r.Context(), dir, p.GithubRepo, p.DefaultBranch)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	rr := m.resolveProjectRemote(r.Context(), p)
	plan.Provider = rr.Provider
	plan.ProviderLabel = providerLabel(rr.Provider)
	plan.CanRelease = rr.Capabilities().Releases || plan.GitHub
	writeJSON(w, http.StatusOK, plan)
}

func (m *Module) handleRelease(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var in struct {
		Version       string `json:"version"`
		Notes         string `json:"notes"`
		Push          bool   `json:"push"`
		GitHubRelease bool   `json:"github_release"`
		CreateRelease bool   `json:"create_release"`
		Draft         bool   `json:"draft"`
		Prerelease    bool   `json:"prerelease"`
	}
	if !decode(w, r, &in) {
		return
	}
	wantRelease := in.CreateRelease || in.GitHubRelease
	in.Version = strings.TrimSpace(in.Version)
	if _, ok := parseSemver(in.Version); !ok {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("版本号格式应为 v1.2.3（可带 -beta.1 之类后缀）：%q", in.Version))
		return
	}
	if len(in.Notes) > 64<<10 {
		writeErr(w, http.StatusBadRequest, errors.New("更新说明过长"))
		return
	}
	if wantRelease && !in.Push {
		writeErr(w, http.StatusBadRequest, errors.New("创建远端 Release 需要先推送标签"))
		return
	}
	if _, err := runGit(r.Context(), dir, "rev-parse", "-q", "--verify", "refs/tags/"+in.Version); err == nil {
		writeErr(w, http.StatusConflict, fmt.Errorf("标签 %s 已存在", in.Version))
		return
	}

	m.opMu.Lock()
	if cur := m.busy[p.ID]; cur != "" {
		m.opMu.Unlock()
		writeErr(w, http.StatusConflict, fmt.Errorf("%s 正在执行 %s", p.Name, cur))
		return
	}
	m.busy[p.ID] = "release"
	m.opMu.Unlock()
	defer func() {
		m.opMu.Lock()
		delete(m.busy, p.ID)
		m.opMu.Unlock()
	}()

	task := events.Task{
		ID: uuid.NewString(), Kind: "git", Module: "projects", Title: p.Name + " · 发布 " + in.Version,
		Status: "running", Link: &events.Link{Module: "projects", Tab: p.ID, Ref: "release"}, StartedAt: time.Now().UTC(),
	}
	m.publish(events.TaskEvent(task, true))
	ctx := context.WithoutCancel(r.Context())
	res := map[string]any{"tag": in.Version}
	steps := []string{}
	err := func() error {
		msg := strings.TrimSpace(in.Notes)
		if msg == "" {
			msg = in.Version
		} else {
			msg = in.Version + "\n\n" + msg
		}
		if _, err := runGit(ctx, dir, "tag", "-a", in.Version, "-m", msg); err != nil {
			return fmt.Errorf("创建标签失败：%w", err)
		}
		steps = append(steps, "已创建标签 "+in.Version)
		if !in.Push {
			return nil
		}
		info, err := gitRepoInfo(ctx, dir)
		if err != nil || info.RemoteName == "" {
			return errors.New("标签已创建，但没有可推送的远端")
		}
		pctx, cancel := context.WithTimeout(ctx, remoteTimeout)
		defer cancel()
		if _, err := runGit(pctx, dir, "push", info.RemoteName, "refs/tags/"+in.Version); err != nil {
			return fmt.Errorf("标签已创建，推送失败：%w", err)
		}
		steps = append(steps, "已推送到 "+info.RemoteName)
		if wantRelease {
			rr := m.resolveProjectRemote(ctx, p)
			if rr.Provider != "" && rr.RepoPath != "" {
				url, err := m.createPlatformRelease(ctx, rr, in.Version, strings.TrimSpace(in.Notes), in.Draft, in.Prerelease)
				if err != nil {
					return fmt.Errorf("标签已推送，创建 %s Release 失败：%w", providerLabel(rr.Provider), err)
				}
				res["release_url"] = url
				steps = append(steps, fmt.Sprintf("已创建 %s Release", providerLabel(rr.Provider)))
			}
		}
		return nil
	}()
	fin := time.Now().UTC()
	task.FinishedAt = &fin
	task.Message = strings.Join(steps, "，")
	if err != nil {
		task.Status, task.Message = "error", err.Error()
	} else {
		task.Status = "success"
	}
	m.publish(events.TaskEvent(task, false))
	m.Refresh(context.Background(), p)
	if in.Push {
		m.forceCIPoll(p.ID)
	}
	res["steps"] = steps
	if err != nil {
		res["error"] = err.Error()
		writeJSON(w, http.StatusOK, res) // partial progress is shown in the dialog
		return
	}
	res["ok"] = true
	writeJSON(w, http.StatusOK, res)
}

func (m *Module) mountRelease(r chi.Router) {
	r.Get("/projects-hub/{id}/release", m.handleReleasePlan)
	r.Post("/projects-hub/{id}/release", m.handleRelease)
}
