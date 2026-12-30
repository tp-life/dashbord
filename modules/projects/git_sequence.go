// 变更集成以一个固定提交为起点，所有写操作要求独立批准。中断后仅依据真实 Git 状态提供下一步，不自动重放。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"net/http"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/repository"
)

// sequenceCommand 的选择字段参与批准，客户端不提供命令参数、工作树路径或可执行编辑器。
type sequenceCommand struct {
	repository.SequenceIntent
	Token string `json:"token"`
}

// sequencePlan 记录双方可能同时改动的路径及影响范围。预估不是合并结果，真正冲突必须从执行后的索引读取。
type sequencePlan struct {
	State     sequenceSnapshot `json:"state"`
	Subject   string           `json:"subject"`
	Summary   string           `json:"summary"`
	Base      string           `json:"base"`
	Overlap   []string         `json:"overlap"`
	Replayed  int              `json:"replayed"`
	Published int              `json:"published"`
	Backups   int              `json:"backups"`
	Token     string           `json:"token"`
	copies    []sequenceCopy
}

// sequenceRange 接收 ctx（请求）、in（固定操作）及 plan（待填充预览），返回提交范围或引用已变化等错误。
// Merge 与 Rebase 比较共同祖先两侧。摘取和反做以指定父提交为基准，反做的改动方向正好相反。
func sequenceRange(ctx context.Context, in repository.SequenceIntent, plan *sequencePlan) error {
	s := plan.State
	if in.Ref != "" {
		if !strings.HasPrefix(in.Ref, "refs/heads/") && !strings.HasPrefix(in.Ref, "refs/remotes/") {
			return errors.New("只支持明确的本地或远端跟踪分支")
		}
		ref, err := runGit(ctx, s.root, "show-ref", "--verify", "--hash", in.Ref)
		if err != nil || strings.TrimSpace(string(ref)) != in.Target {
			return errors.New("所选分支已移动，请刷新分支列表")
		}
	}
	raw, err := runGit(ctx, s.root, "show", "-s", "--format=%H%x00%P%x00%s", in.Target, "--")
	if err != nil {
		return errors.New("无法解析所选提交，请刷新")
	}
	parts := bytes.SplitN(raw, []byte{0}, 3)
	if len(parts) != 3 || string(parts[0]) != in.Target {
		return errHistoryDrift
	}
	parents := strings.Fields(string(parts[1]))
	if err = in.ValidateMainline(len(parents)); err != nil {
		return err
	}
	plan.Subject = gitDiagnostic(strings.TrimSpace(string(parts[2])))
	if err = checkHistoryPaths(ctx, s.root, in.Target); err != nil {
		return err
	}
	from, to := s.Head, in.Target
	switch in.Kind {
	case "merge", "rebase":
		common, e := runGit(ctx, s.root, "merge-base", "--all", s.Head, in.Target)
		bases := strings.Fields(string(common))
		if e != nil || len(bases) != 1 {
			return errors.New("需要唯一的共同祖先，复杂合并请先在本机核对")
		}
		plan.Base = bases[0]
		if plan.Base == in.Target {
			return errors.New("目标已包含在当前历史中，无需重复操作")
		}
		if in.Kind == "rebase" {
			plan.Replayed, plan.Published, e = historyReach(ctx, s.root, s.Head, repository.HistoryIntent{Target: in.Target})
			if e != nil {
				return e
			}
			// 线性变基会压平合并拓扑，不能无提示改写已有合并提交。
			merges, e := runGit(ctx, s.root, "rev-list", "--merges", "-1", s.Head, "^"+in.Target, "--")
			if e != nil || len(merges) > 0 {
				return errors.New("待重放范围含合并提交或无法核对，请在本机选择保留拓扑的操作")
			}
		}
		from = plan.Base
	case "cherry-pick", "revert":
		if len(parents) > 0 {
			from = parents[max(0, in.Mainline-1)]
			if in.Kind == "revert" {
				if err = checkHistoryPaths(ctx, s.root, from); err != nil {
					return err
				}
				from, to = to, from
			}
		} else {
			// 根提交的改动相对于空树。只计算空树标识，不创建对象或改写引用。
			empty, e := runGit(ctx, s.root, "hash-object", "-t", "tree", "--stdin")
			if e != nil {
				return e
			}
			from = strings.TrimSpace(string(empty))
			if in.Kind == "revert" {
				from, to = to, from
			}
		}
		plan.Base = from
	}
	// paths 接收 a、b（提交或树标识），返回改动路径或 Git 错误。以零字节分隔路径。关闭重命名折叠，使同一个文件的旧名称与新名称都能参与交集判断。
	paths := func(a, b string) ([]byte, error) {
		return runGit(ctx, s.root, "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--name-only", "-z", a, b, "--")
	}
	own, e := paths(plan.Base, s.Head)
	if e != nil {
		return e
	}
	incoming, e := paths(from, to)
	if e != nil {
		return e
	}
	touched := map[string]bool{}
	for _, path := range strings.Split(string(own), "\x00") {
		touched[path] = true
	}
	for _, path := range strings.Split(string(incoming), "\x00") {
		if path != "" && touched[path] {
			plan.Overlap = append(plan.Overlap, path)
		}
	}
	summary, e := runGit(ctx, s.root, "diff", "--no-ext-diff", "--no-textconv", "--stat", "--stat-count=100", from, to, "--")
	if e != nil {
		return e
	}
	plan.Summary = strings.TrimSpace(string(summary))
	return nil
}

// checkStagedResolution 接收 ctx（限时请求）和 root（工作树），返回新增冲突标记或 Git 诊断失败。
// git add 会把仍有标记的文件视作已解决。继续前额外检查已暂存补丁，忽略纯空白提示，不能输出可能含私有源码的检查正文。
func checkStagedResolution(ctx context.Context, root string) error {
	cmd := exec.CommandContext(ctx, "git", "-C", root, "-c", "color.ui=never", "diff", "--cached", "--no-ext-diff", "--no-textconv", "--check", "--")
	cmd.Env = gitEnv()
	out, err := cmd.Output()
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		return errors.New("不能核对已暂存的冲突处理结果")
	}
	if bytes.Contains(out, []byte("leftover conflict marker")) {
		return errors.New("暂存区仍有新冲突标记，请处理后重新暂存")
	}
	return nil
}

// inspectSequence 接收 ctx（限时请求）、p（项目事实）和 in（意图），返回预览和批准版本，状态不符时返回错误。
// 开始前核对目标，后续步骤核对索引、操作标记、消息与可能丢失的内容。绝不从浏览器接收备份正文。
func inspectSequence(ctx context.Context, p *Project, in repository.SequenceIntent) (sequencePlan, error) {
	view := sequencePlan{Overlap: []string{}}
	state, err := readSequence(ctx, p)
	if err != nil {
		return view, err
	}
	if err = state.Check(in); err != nil {
		return view, err
	}
	view.State = state
	refs, err := runGit(ctx, state.root, "for-each-ref", "--format=%(refname)%00%(objectname)", "refs/heads", "refs/remotes")
	if err != nil {
		return view, err
	}
	replaced, err := runGit(ctx, state.root, "for-each-ref", "--count=1", "--format=%(refname)", "refs/replace")
	if err != nil || len(replaced) > 0 {
		return view, errors.New("无法核对替代对象，请在本机确认提交历史")
	}
	index, _, err := partialIndex(filepath.Join(state.meta, "index"))
	if err != nil {
		return view, err
	}
	var digest string
	if in.Action == "start" {
		if err = sequenceRange(ctx, in, &view); err != nil {
			return view, err
		}
	} else {
		if in.Action == "abort" || in.Action == "skip" {
			if err = checkIgnoredPaths(ctx, state.root, state.Original); err != nil {
				return view, err
			}
			view.copies, digest, err = sequenceCopies(ctx, state)
			if err != nil {
				return view, err
			}
			view.Backups = len(view.copies)
		}
		if in.Action == "continue" {
			if err = checkStagedResolution(ctx, state.root); err != nil {
				return view, err
			}
			summary, e := runGit(ctx, state.root, "diff", "--cached", "--no-ext-diff", "--no-textconv", "--stat", "--stat-count=100", "--")
			if e != nil {
				return view, e
			}
			view.Summary = strings.TrimSpace(string(summary))
		}
	}
	view.Token, err = partialDigest(in, state.version, sha256.Sum256(index), refs, view, digest)
	return view, err
}

// runSequence 接收 ctx（有截止时间的批准请求）、dir（真实工作树）和 in（已通过领域校验的意图），返回 Git 执行错误。
// 只允许固定动作。关闭自动更新其他分支、自动储藏和自动暂存已记忆的冲突解法，使用 Git 生成的提交说明。
func runSequence(ctx context.Context, dir string, in repository.SequenceIntent) error {
	args := []string{"-c", "rerere.autoupdate=false", "-c", "rebase.autoSquash=false", "-c", "rebase.updateRefs=false", "-c", "rebase.autoStash=false", "-c", "merge.autoStash=false", "-c", "submodule.recurse=false", in.Kind}
	if in.Action != "start" {
		args = append(args, "--"+in.Action)
	} else {
		switch in.Kind {
		case "merge":
			args = append(args, "--ff", "--no-edit", "--no-autostash", "--no-overwrite-ignore")
		case "rebase":
			args = append(args, "--merge", "--no-fork-point", "--no-rebase-merges", "--no-autostash", "--no-update-refs")
		case "cherry-pick", "revert":
			args = append(args, "--no-edit")
			if in.Mainline > 0 {
				args = append(args, "-m", strconv.Itoa(in.Mainline))
			}
		}
		args = append(args, in.Target)
	}
	_, err := runGitEnv(ctx, dir, []string{"GIT_EDITOR=:", "GIT_SEQUENCE_EDITOR=:", "GIT_MERGE_AUTOEDIT=no"}, args...)
	return err
}

// handleSequencePreview 接收 w（响应流）和 r（操作选择），无返回值。预览不生成恢复引用，不写入工作树或索引。
func (m *Module) handleSequencePreview(w http.ResponseWriter, r *http.Request) {
	p, _, ok := m.project(w, r)
	if !ok {
		return
	}
	var in repository.SequenceIntent
	if !decode(w, r, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
	defer cancel()
	view, err := inspectSequence(ctx, p, in)
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, view)
}

// handleSequenceWrite 接收 w（本机响应）和 r（明确批准），无返回值。失败可能已经写入冲突，必须重读状态。
// 操作等待和执行都不占用 SQLite 写事务。取消或回执丢失时只刷新实际状态，绝不重发或自动中止。
func (m *Module) handleSequenceWrite(w http.ResponseWriter, r *http.Request) {
	p, dir, ok := m.project(w, r)
	if !ok {
		return
	}
	var cmd sequenceCommand
	if !decode(w, r, &cmd) {
		return
	}
	if cmd.Token == "" {
		writeErr(w, 409, errors.New("请先预览操作范围"))
		return
	}
	release, ok := m.acquireGitOperation(w, r, p, "sequence")
	if !ok {
		return
	}
	defer release()
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	in := cmd.SequenceIntent
	view, err := inspectSequence(ctx, p, in)
	if err != nil || view.Token != cmd.Token {
		writeErr(w, 409, errHistoryDrift)
		return
	}
	// 每一步先保护当前提交，包括变基过程中可能不可达的游离提交。恢复引用不参与分支版本计算。
	refs, err := saveHistory(ctx, historyPlan{root: view.State.root, Head: view.State.Head})
	if err != nil {
		writeErr(w, 409, err)
		return
	}
	defer m.changed("本机 Git 操作状态已更新 · " + p.Name)
	if err = retainSequenceCopies(view.State.meta, view.copies); err != nil {
		writeErr(w, 409, err)
		return
	}
	view.copies = nil
	current, err := m.st.GetProject(p.ID)
	if err != nil || current.Archived || ctx.Err() != nil {
		writeErr(w, 409, errHistoryDrift)
		return
	}
	latest, err := inspectSequence(ctx, current, in)
	if err != nil || latest.Token != cmd.Token {
		writeErr(w, 409, errHistoryDrift)
		return
	}
	runErr := runSequence(ctx, view.State.root, in)
	// Git 遇到冲突会返回非零值。只要仍有序列标记，就把真实进度连同诊断交给页面，不能把失败简化为无副作用。
	after, err := readSequence(ctx, current)
	if err != nil {
		writeErr(w, 409, errors.New("未能确认最终状态，请刷新操作进度并核对本机恢复点，勿直接重试"))
		return
	}
	status, _ := m.refreshStatusResponse(ctx, current, dir)
	note := ""
	if runErr != nil {
		note = "Git 未完成本步，请核对当前工作树。" + truncUTF8(runErr.Error(), 4096)
	}
	finished := runErr == nil && after.Kind == "" && after.Blocked == "" && len(after.Conflicts) == 0
	// 钩子和外部程序不受服务内的仓库锁约束。Git 成功退出后仍需核对真实分支，中止时还必须回到操作起点。
	if finished && (after.Branch != view.State.Branch || in.Action == "abort" && after.Head != view.State.Original) {
		finished = false
		note = "Git 已退出，但分支或中止后的起点不符合预期，请从历史与恢复核对。"
	}
	w.Header().Set("Cache-Control", "private, no-store")
	writeJSON(w, 200, map[string]any{"state": after, "finished": finished, "note": note, "recovery": refs, "backups": view.Backups, "status": status, "project": current})
}
