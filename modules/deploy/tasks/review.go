// 本机交付预览先解析目标，再签发一次性确认号。只有明确提交才占用回执，预览、读取和恢复均不启动任务。
package tasks

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/deploy/deployer"
	"dashbord/modules/deploy/domain/delivery"
)

// ReviewTarget 仅包含可展示的发布目标，不向客户端发送主机密钥、配置内容或环境变量值。
type ReviewTarget struct {
	usesPackage   bool
	ID            string             `json:"id"`
	Instance      string             `json:"instance"`
	HostID        string             `json:"host_id"`
	Host          string             `json:"host"`
	Account       string             `json:"account"`
	Platform      string             `json:"platform"`
	EnvironmentID string             `json:"environment_id,omitempty"`
	Environment   string             `json:"environment"`
	Risk          string             `json:"risk"`
	Current       string             `json:"current"`
	Directory     string             `json:"directory"`
	Commit        string             `json:"commit,omitempty"`
	Destination   string             `json:"destination,omitempty"`
	Configuration string             `json:"configuration"`
	Dependencies  string             `json:"dependencies"`
	Findings      []delivery.Finding `json:"findings"`
}

// DeliveryReview 只返回本次确认所需的摘要。确认号只留在当前页面内存，关闭后不自动续期。
type DeliveryReview struct {
	Schedule      *StartWindowView   `json:"schedule,omitempty"`
	CI            *delivery.CheckRun `json:"ci,omitempty"`
	Device        string             `json:"device"`
	Findings      []delivery.Finding `json:"findings"`
	RequestID     string             `json:"request_id"`
	Confirmation  string             `json:"confirmation"`
	Expires       time.Time          `json:"expires_at"`
	Level         delivery.Level     `json:"level"`
	ProjectID     string             `json:"project_id"`
	ArtifactID    string             `json:"artifact_id,omitempty"`
	BuildDigest   string             `json:"build_digest,omitempty"`
	InputSHA256   string             `json:"input_sha256,omitempty"`
	Project       string             `json:"project"`
	Action        string             `json:"action"`
	Source        string             `json:"source"`
	TargetVersion string             `json:"target_version,omitempty"`
	SHA256        string             `json:"sha256,omitempty"`
	Waves         *delivery.WavePlan `json:"waves,omitempty"`
	Targets       []ReviewTarget     `json:"targets"`
	// 同一份包可能有不同的来源记录。单独回显结构化字段，页面无需解析展示文案或读取本机路径。
	ArtifactVersion string `json:"artifact_version,omitempty"`
	ArtifactArch    string `json:"artifact_arch,omitempty"`
	ArtifactCommit  string `json:"artifact_commit,omitempty"`
}

// reviewPermit 保存输入与各实例独立摘要，避免长期持有命令、主机凭据、路径或文件正文。
type reviewPermit struct {
	// 同一任务号可能收到不同时段的预览。按开始读取的顺序区分，防止慢响应替换较新的用户选择。
	requestID  string
	order      uint64
	session    *automaticSession
	plan       delivery.ConditionalPlan
	input      string
	preflight  [32]byte
	ciSnapshot delivery.CheckRun
	warnings   bool
	source     deployer.ReviewedSource
	expires    time.Time
	targets    map[string]deployer.TargetBinding
}

const reviewTTL = 5 * time.Minute

// TargetIDs 接收者为本次任务，无参数，返回有序实例列表或混用目标的错误。不自动增补项目中的其他实例。
func (req DeployTaskRequest) TargetIDs() ([]string, error) {
	ids := req.DeploymentIDs
	if len(ids) == 0 && req.Kind != "batch" {
		ids = []string{req.DeploymentID}
	} else if req.DeploymentID != "" {
		return nil, delivery.ErrTargetChanged
	}
	if req.ExpectedVersions == nil {
		return nil, delivery.ErrTargetChanged
	}
	return ids, req.ExpectedVersions.Validate(ids)
}

// RunReader 是交付预检的只读端口。实现由装配时提供，调用方无法提交检查通过标志。
type RunReader interface {
	// ReadCheckRun 接收上下文、项目标识、运行号、提交及归档摘要，返回指定平台运行或授权与读取错误。
	ReadCheckRun(context.Context, string, int64, string, string) (delivery.CheckRun, error)
}

// inspectReview 接收 ctx（请求上下文）与 req（本次任务参数），返回脱敏预览、内存许可或核对错误。
// 只有用户提供 CI 运行号才通过只读能力访问平台。预检不连接目标机或运行构建。
// 页面任何可执行字段的改变都使原许可失效。依次读取目标，不持有回执锁或跨模块事务。
func (m *DeployManager) inspectReview(ctx context.Context, req DeployTaskRequest) (DeliveryReview, reviewPermit, error) {
	var view DeliveryReview
	var permit reviewPermit
	ids, err := req.TargetIDs()
	if err != nil {
		return view, permit, err
	}
	permit.session, err = m.scheduleScope(req)
	if err != nil {
		return view, permit, err
	}
	batch := req.Kind == "batch" || len(req.DeploymentIDs) > 0
	if err = delivery.ValidateIntent(req.Kind, req.Mode, req.Action, req.Strategy, batch); err != nil {
		return view, permit, err
	}
	if id, parseErr := uuid.Parse(req.RequestID); parseErr != nil || id == uuid.Nil || id.String() != req.RequestID {
		return view, permit, errors.New("无效的发布确认标识")
	}
	if batch {
		waves, err := req.wavePlan()
		if err != nil {
			return view, permit, err
		}
		view.Waves = &waves
	} else if req.Rollout != nil {
		return view, permit, errors.New("单项发布不接受批量策略")
	}
	view.RequestID = req.RequestID
	view.Action = req.Action
	if view.Action == "" {
		view.Action = "deploy"
	}
	if req.Mode == "rollback" {
		view.Action = "rollback"
		if !delivery.ValidReleaseVersion(req.TargetVersion) {
			return view, permit, errors.New("请指定有效回滚版本")
		}
	}
	if req.CIRun != "" && (req.ArtifactID == "" || m.Checks == nil) {
		return view, permit, delivery.ErrRunEvidence
	}
	if req.ArtifactSHA256 != "" && req.ArtifactID == "" {
		return view, permit, delivery.ErrReviewRequired
	}
	if req.ArtifactID != "" && (req.BuildNow || req.OverridePath != "" || view.Action != "deploy") {
		return view, permit, errors.New("不能混用已有归档、构建或其他交付动作")
	}
	if batch && (req.ProjectID == "" || req.OverridePath != "") {
		return view, permit, delivery.ErrTargetChanged
	}
	permit.input, err = req.inputDigest()
	if err != nil {
		return view, permit, err
	}
	permit.targets = make(map[string]deployer.TargetBinding, len(ids))
	projectID := req.ProjectID
	platforms := make(map[string]string)
	// 批量操作共用同一选择，每个实例都必须支持，避免首批启动后才发现后续目标无法执行。
	shared := deployer.SharedSyncOptions{OverrideConfigs: req.OverrideConfigs, FillMissingPaths: req.FillMissingPaths, ReinitPaths: req.ReinitPaths}
	var localDir string
	for _, id := range ids {
		d, err := m.store.GetDeployment(id)
		if err != nil || d == nil || d.ID != id || req.ExpectedVersions.Check(id, d.UpdatedAt) != nil {
			return view, permit, delivery.ErrTargetChanged
		}
		if projectID == "" {
			projectID = d.ProjectID
		}
		if d.ProjectID != projectID {
			return view, permit, delivery.ErrTargetChanged
		}
		p, err := m.store.GetProject(projectID)
		if err != nil || p == nil {
			return view, permit, delivery.ErrTargetChanged
		}
		h, err := m.store.GetHost(d.HostID)
		if err != nil || h == nil {
			return view, permit, delivery.ErrTargetChanged
		}
		binding, findings, err := deployer.BindReleaseTarget(d, p, h)
		if err != nil {
			return view, permit, err
		}
		ruleCount, err := m.deployer.ReviewTarget(ctx, p, d, view.Action, shared)
		if err != nil {
			return view, permit, err
		}
		if view.Waves != nil && view.Waves.ObserveSeconds > 0 && !deployer.CanObserve(d) {
			return view, permit, errors.New("观察窗要求每个实例都已配置 HTTP 或 TCP 健康检查")
		}
		permit.targets[id] = binding
		view.Project = p.Name
		target, err := m.inspectTarget(d, p, h, view.Action, req.TargetVersion, findings, ruleCount)
		if err != nil {
			return view, permit, err
		}
		target.usesPackage = view.Action == "deploy" && deployer.UsesPackage(p, d, view.Action)
		if permit.session != nil {
			permit.plan.Environment, err = conditionalTarget(d, p, h, target)
			if err != nil {
				return view, permit, err
			}
		}
		view.Targets = append(view.Targets, target)
		localDir = p.LocalDir
		if target.usesPackage {
			platforms[h.TargetPlatform()] = req.ArtifactID
		}
	}
	view.ProjectID = projectID
	build := len(platforms) > 0 && req.ArtifactID == ""
	if permit.session != nil {
		view.Level = delivery.Conditional
	} else {
		view.Level, err = (delivery.Authorization{Targets: len(ids), Batch: batch, Build: build, Action: view.Action, Level: req.Level}).HumanReview()
		if err != nil {
			return view, permit, err
		}
	}
	switch {
	case view.Action == "rollback":
		// 版本与提交分别展示，不能用重复的提交或自由文本代替目标发布目录。
		view.TargetVersion = req.TargetVersion
		view.Source = "回滚到 " + req.TargetVersion
	case view.Action == "config_sync":
		view.Source = "仅同步配置并重启，保留当前代码版本"
	case len(platforms) == 0:
		if req.ArtifactID != "" {
			return view, permit, errors.New("所选目标不使用本机归档")
		}
		view.Source = "使用实例现有服务或镜像配置"
	case build:
		// 直接打包同样要读取本机文件。与实际打包保持相同的授权条件，执行时还会再次校验。
		if m.deployer != nil && m.deployer.BuildGuard != nil && m.deployer.BuildGuard() != nil {
			return view, permit, errors.New("当前设备没有本机构建或打包权限")
		}
		permit.source, err = deployer.ReviewBuildSource(ctx, localDir, req.OverridePath)
		if err != nil {
			return view, permit, err
		}
		view.Source = "构建并打包本机项目"
		view.InputSHA256 = permit.source.SHA256
		if req.SkipBuild || req.OverridePath != "" {
			view.Source = "直接打包本机文件，跳过构建"
		}
	default:
		if m.deployer == nil {
			return view, permit, errors.New("所选本机归档不可用")
		}
		// 展示和确认都取自同一次校验，不能先查询元数据、再按相同编号检查另一份包。
		verified, err := m.deployer.CheckBatchPackages(ctx, projectID, platforms)
		if err != nil {
			return view, permit, err
		}
		a, ok := verified[req.ArtifactID]
		if !ok || (req.ArtifactSHA256 != "" && req.ArtifactSHA256 != a.SHA256) {
			return view, permit, delivery.ErrReviewRequired
		}
		view.Source = "归档 " + a.Version + " · " + a.Arch
		view.ArtifactVersion, view.ArtifactArch, view.ArtifactCommit = a.Version, a.Arch, a.Commit
		view.ArtifactID, view.SHA256, view.BuildDigest = a.ArtifactID, a.SHA256, a.BuildDigest
		permit.source = a
	}
	if view.Action == "deploy" {
		for i := range view.Targets {
			if view.Targets[i].usesPackage {
				view.Targets[i].Destination = permit.source.Commit
			}
		}
	}
	if req.CIRun != "" {
		// 同批必须全部使用这份归档。镜像或已有服务没有对应包，不能用其他实例的运行结果覆盖它们。
		for _, target := range view.Targets {
			if !target.usesPackage {
				return view, permit, delivery.ErrRunEvidence
			}
		}
		run, err := m.checkArchive(ctx, projectID, req.CIRun, permit.source)
		if err != nil {
			return view, permit, err
		}
		view.CI = &run
		permit.ciSnapshot = run
	}
	if permit.session != nil {
		if err = permit.bindSchedule(req, &view); err != nil {
			return view, permit, err
		}
	}
	permit.preflight, err = sealPreflight(&view, req, build)
	// 只要求人工确认实际存在的警告，普通提示不会单独阻止交付。
	for _, finding := range view.Findings {
		permit.warnings = permit.warnings || finding.Level == "warning"
	}
	for _, target := range view.Targets {
		for _, finding := range target.Findings {
			permit.warnings = permit.warnings || finding.Level == "warning"
		}
	}
	return view, permit, err
}

// checkArchive 接收 ctx（请求上下文）、project 和 number（项目及运行号）、source（已核对的本机归档），返回成功运行或统一错误。
// 平台等待不持有数据库或受理锁。每次预览和确认分别读取一次，超过时限不能复用前次成功的结果。
func (m *DeployManager) checkArchive(ctx context.Context, project, number string, source deployer.ReviewedSource) (delivery.CheckRun, error) {
	id, err := delivery.RunNumber(number, source.Commit, source.SHA256)
	if err != nil || m.Checks == nil || source.ArtifactID == "" || source.Build {
		return delivery.CheckRun{}, delivery.ErrRunEvidence
	}
	limit, cancel := context.WithTimeout(ctx, 18*time.Second)
	defer cancel()
	run, err := m.Checks.ReadCheckRun(limit, project, id, source.Commit, source.SHA256)
	if err != nil || limit.Err() != nil || run.Validate(id, source.Commit) != nil {
		return delivery.CheckRun{}, delivery.ErrRunEvidence
	}
	return run, nil
}

// PrepareReview 接收 ctx（请求上下文）和 req（带请求号及所见版本的意图），返回五分钟内有效的确认预览或错误。
// 只在短锁内清除过期项和签发，限制常驻数量。内存属于执行进程，重启失效，永不写同步与备份。
func (m *DeployManager) PrepareReview(ctx context.Context, req DeployTaskRequest) (DeliveryReview, error) {
	// 只在读取证据前后持锁。停用期间直接拒绝，重新启用也不能让旧请求借用新的发布权限。
	m.admission.Lock()
	if m.reviewsDisabled {
		m.admission.Unlock()
		return DeliveryReview{}, delivery.ErrReviewRequired
	}
	m.reviewOrder++
	epoch, order := m.reviewEpoch, m.reviewOrder
	m.admission.Unlock()

	view, permit, err := m.inspectReview(ctx, req)
	if err != nil {
		return DeliveryReview{}, err
	}
	// 已受理的定时号即使已撤销也不能再次签发。这里只为用户提前给出可查询的号码，
	// 不对并发预览加数据库锁，首次提交仍由受理回执的唯一主键裁决。
	if permit.session != nil {
		receipt, readErr := m.store.DeliveryReceipt(view.RequestID)
		if readErr != nil {
			return DeliveryReview{}, ErrReceiptUnavailable
		}
		if receipt != nil {
			return DeliveryReview{}, errors.New("该实例已受理过同一运行和归档，请核对原任务 " + view.RequestID)
		}
	}
	m.admission.Lock()
	defer m.admission.Unlock()
	if err := ctx.Err(); err != nil {
		return DeliveryReview{}, err
	}
	if m.reviewsDisabled || m.reviewEpoch != epoch {
		return DeliveryReview{}, delivery.ErrReviewRequired
	}
	now := time.Now().UTC()
	if permit.session != nil && (permit.session != m.session || permit.plan.CheckScheduled(now) != nil || req.AuthorizeOnce) {
		return DeliveryReview{}, errors.New("请在当前设备选择未来 24 小时内的开始时间并重新预览")
	}
	if m.reviews == nil {
		m.reviews = make(map[string]reviewPermit)
	}
	for key, item := range m.reviews {
		if !now.Before(item.expires) {
			delete(m.reviews, key)
			continue
		}
		// 定时任务号由目标和归档派生，不含开始时间。重选时段后旧窗口不能再抢先登记。
		// 先比较请求顺序再替换，保持同一任务号最多有一个待确认许可，其他任务互不影响。
		if item.requestID == view.RequestID {
			if item.order > order {
				return DeliveryReview{}, delivery.ErrReviewRequired
			}
			delete(m.reviews, key)
		}
	}
	if len(m.reviews) >= 512 {
		return DeliveryReview{}, errors.New("本机待确认计划过多，请稍后重新预览")
	}
	view.Confirmation = uuid.NewString()
	view.Expires = now.Add(reviewTTL)
	// 窗口开始后不能补领许可，预览期限取五分钟和开始时刻中较早者。
	if permit.session != nil && permit.plan.From.Before(view.Expires) {
		view.Expires = permit.plan.From
	}
	permit.requestID, permit.order = view.RequestID, order
	permit.expires = view.Expires
	m.reviews[view.Confirmation] = permit
	return view, nil
}

// DiscardReview 接收 confirmation（本机预览号），无返回值。空号和已消费的号码可重复撤销。
// 与受理共用短锁，只清除未受理的许可。已受理任务仍通过持久回执查询，不会被重复请求或断线取消。
func (m *DeployManager) DiscardReview(confirmation string) {
	if confirmation == "" {
		return
	}
	m.admission.Lock()
	defer m.admission.Unlock()
	delete(m.reviews, confirmation)
}

// confirmReview 接收 ctx（请求上下文）和 req（本次确认），返回可传入执行器的只读许可或失效错误。
// 再次核对配置和包体时不占用登记锁。重复确认由受理事务的请求主键去重，不能靠令牌缺失推断前次执行失败。
func (m *DeployManager) confirmReview(ctx context.Context, req DeployTaskRequest) (reviewPermit, error) {
	m.admission.Lock()
	permit, ok := m.reviews[req.Confirmation]
	m.admission.Unlock()
	if !ok || (permit.session != nil) != req.AuthorizeOnce || permit.warnings && !req.AcknowledgeWarnings || !time.Now().Before(permit.expires) || req.digest != permit.input {
		return reviewPermit{}, delivery.ErrReviewRequired
	}
	_, current, err := m.inspectReview(ctx, req)
	if err != nil {
		return reviewPermit{}, err
	}
	// 平台等待会消耗确认时间。即使可见字段未变，账号或数字仓库变化仍使先前确认失效。
	if ctx.Err() != nil || !time.Now().Before(permit.expires) || !permit.sameReview(current) {
		return reviewPermit{}, delivery.ErrReviewRequired
	}
	return permit, nil
}
