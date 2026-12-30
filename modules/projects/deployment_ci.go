// 交付核对能力按已授权的项目账号读取单次平台运行。只在本机总线开放，不接受客户端指定平台、地址或凭据。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

const deploymentCIV1 = "projects.deployment_ci.v1"

var errDeploymentCI = errors.New("无法核实所选运行、提交或项目授权")

// deploymentCIQuery 只携带部署所有者已经核实的归档标识信息。摘要仅在本地比较，禁止将本机包上传给平台。
type deploymentCIQuery struct {
	Project string `json:"project"`
	Run     int64  `json:"run"`
	Commit  string `json:"commit"`
	Digest  string `json:"sha256"`
}

// deploymentCIResult 限于固定字段。版本绑定实际账号、数字仓库和本次运行尝试，避免同名仓库替换后沿用已有确认。
type deploymentCIResult struct {
	Project    string    `json:"project"`
	Digest     string    `json:"sha256"`
	Passed     bool      `json:"passed"`
	Provider   string    `json:"provider"`
	Run        int64     `json:"run"`
	Workflow   int64     `json:"workflow"`
	Attempt    int       `json:"attempt"`
	Branch     string    `json:"branch"`
	Commit     string    `json:"commit"`
	Updated    time.Time `json:"updated"`
	BranchHead bool      `json:"branch_head"`
	Matched    bool      `json:"matched"`
	Revision   string    `json:"revision"`
}

// valid 无参数，返回请求是否包含完整提交和归档摘要，无错误。短提交和全零占位值不能参与发布核对。
func (q deploymentCIQuery) valid() bool {
	return strings.TrimSpace(q.Project) != "" && q.Run > 0 && (len(q.Commit) == 40 || len(q.Commit) == 64) && len(q.Digest) == 64 &&
		validSHA(q.Commit) == nil && validSHA(q.Digest) == nil && strings.Trim(q.Commit, "0") != "" && strings.Trim(q.Digest, "0") != ""
}

// deliveryRun 接收 q（选包条件）、provider（平台）、run（运行详情），返回成功运行的最小投影或不匹配错误。
// 只核实用户明确选中的运行。成功不能外推到分支最新提交、必需检查集合或任意其他运行。
func deliveryRun(q deploymentCIQuery, provider string, run WorkflowRun) (deploymentCIResult, error) {
	if !q.valid() || run.ID != q.Run || run.HeadSHA != q.Commit || run.Status != "completed" || run.Conclusion != "success" ||
		run.UpdatedAt.IsZero() || run.HeadBranch == "" || len(run.HeadBranch) > 255 || strings.IndexFunc(run.HeadBranch, unsafeCIRef) >= 0 {
		return deploymentCIResult{}, errDeploymentCI
	}
	switch provider {
	case GitProviderGitHub:
		if run.WorkflowID <= 0 || run.RunAttempt <= 0 {
			return deploymentCIResult{}, errDeploymentCI
		}
	case GitProviderGitLab:
		// GitLab 管线没有工作流尝试号。使用管线编号及更新时间形成版本。
	default:
		return deploymentCIResult{}, errDeploymentCI
	}
	return deploymentCIResult{Project: q.Project, Digest: q.Digest, Passed: true, Provider: provider, Run: run.ID, Workflow: run.WorkflowID, Attempt: run.RunAttempt, Branch: run.HeadBranch, Commit: run.HeadSHA, Updated: run.UpdatedAt.UTC()}, nil
}

// unsafeCIRef 接收 r（rune，平台分支字符），返回是否包含空白或不可见控制字符，无错误。拒绝可能使确认文字变向的输入。
func unsafeCIRef(r rune) bool { return !unicode.IsPrint(r) || unicode.IsSpace(r) }

// matchesCIArchive 接收 page（平台产物页）、digest（归档摘要）和 now（核对时刻），返回是否存在尚有效的同摘要产物，无错误。
// 首批未命中、过期时间缺失或过期均不推断字节一致。平台运行的产物与本地重新打包的归档可能使用不同封装。
func matchesCIArchive(page ciArtifactPage, digest string, now time.Time) bool {
	for _, item := range page.Artifacts {
		if !item.Expired && item.Expires != nil && now.Before(*item.Expires) && item.Bytes > 0 && item.Digest == "sha256:"+digest {
			return true
		}
	}
	return false
}

// readDeploymentCI 接收 ctx（限时上下文）、caller（内核调用者）和 arg（进程内 JSON 消息），返回 JSON 字节或固定错误。
// 权限与项目归属先于网络请求核实。读库不跨网络持锁，仅调用只读平台接口，不轮询、不重试、不使用观察缓存。
func (m *Module) readDeploymentCI(ctx context.Context, caller broker.Caller, arg any) (any, error) {
	if !caller.Internal || caller.Kind != module.KindBuiltin || caller.ID != "deploy" {
		return nil, broker.ErrCapabilityDenied
	}
	raw, ok := arg.(json.RawMessage)
	var q deploymentCIQuery
	if !ok || json.Unmarshal(raw, &q) != nil || !q.valid() || ctx.Err() != nil {
		return nil, errDeploymentCI
	}
	p, err := m.st.GetProject(q.Project)
	if err != nil || p == nil || p.Archived {
		return nil, errDeploymentCI
	}
	source := ciSource(p, m.resolveProjectRemote(ctx, p))
	rr, err := m.ciTarget(ctx, p, source)
	if err != nil {
		return nil, errDeploymentCI
	}
	base, repoID, err := m.issueRepoIdentity(ctx, rr, true)
	if err != nil {
		return nil, errDeploymentCI
	}
	run, _, err := m.readCIRun(ctx, rr, base, q.Run)
	if err != nil {
		return nil, errDeploymentCI
	}
	result, err := deliveryRun(q, rr.Provider, run)
	if err != nil {
		return nil, err
	}
	// 运行级产物清单无法区分重试前后的产物。只有首次尝试可作正向比对，其他情况保留同提交证据和明确的人工核对提示。
	if rr.Provider == GitProviderGitHub && run.RunAttempt == 1 {
		page, readErr := m.githubArtifacts(ctx, rr, base, q.Run)
		if readErr == nil {
			result.Matched = matchesCIArchive(page, q.Digest, time.Now())
		}
	}
	// 仅同仓库的推送运行可证明分支来源。先核对当前分支尖端，然后重读运行以排除读取产物期间发生的重跑。
	// 分支接口缺席时还可供人工核对单次结果，自动执行必须收到明确的正向证据。
	if result.Matched && run.Event == "push" && run.headRepositoryID == repoID {
		head, headErr := m.reviewBranchSHA(ctx, reviewPlan{remote: rr, repoURL: base}, run.HeadBranch)
		if headErr == nil && head == q.Commit {
			current, _, readErr := m.readCIRun(ctx, rr, base, q.Run)
			if readErr != nil || current.Event != "push" || current.headRepositoryID != repoID || ciRevision(source, current) != ciRevision(source, run) {
				return nil, errDeploymentCI
			}
			result.BranchHead = true
		}
	}
	// 采样期间若项目被回收、切换账号或改绑仓库，丢弃旧结果。凭据只在本次调用中比较，不进入版本或返回值。
	latest, err := m.st.GetProject(q.Project)
	if err != nil || latest == nil || latest.Archived {
		return nil, errDeploymentCI
	}
	current, err := m.ciTarget(ctx, latest, source)
	if err != nil || current.Token != rr.Token || ctx.Err() != nil {
		return nil, errDeploymentCI
	}
	result.Revision = releaseDigest(deploymentCIV1, source, strconv.FormatInt(repoID, 10), ciRevision(source, run), q.Digest, strconv.FormatBool(result.Matched), strconv.FormatBool(result.BranchHead))
	return json.Marshal(result)
}
