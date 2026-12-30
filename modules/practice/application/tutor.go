// 一次授权只对应一次预览。操作号、权限和可重用回执绑定当前进程及身份，不从同步或备份自动恢复。
package application

import (
	"context"
	"crypto/sha256"
	"dashbord/modules/practice/domain"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

// TutorRoute 只向客户端显示模型提供方与目的站点。配置指纹包含凭据变动，仅在服务端内存比较。
type TutorRoute struct {
	// 仅在按用途选择同站点内另一模型时携带宿主原模型，供预览界面识别配置变化。
	BaseModel   string   `json:"base_model,omitempty"`
	Provider    string   `json:"provider"`
	Site        string   `json:"site"`
	Model       string   `json:"model"`
	Proxy       bool     `json:"proxy"`
	Fingerprint [32]byte `json:"-"`
}

// PriceKey 无参数，返回服务商、公开站点和模型的计价标识。与授权指纹分离，避免把凭据或私有路径带入同步记录，无外部错误。
func (r TutorRoute) PriceKey() string {
	raw, _ := json.Marshal([]string{r.Provider, r.Site, r.Model})
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// TutorPreview 是本轮的确切请求及短期操作标识。用户修改任一字段都须重新预览。
type TutorPreview struct {
	Quote   domain.TutorQuote  `json:"quote"`
	ID      string             `json:"id"`
	Route   TutorRoute         `json:"route"`
	Prompt  domain.TutorPrompt `json:"prompt"`
	Expires int64              `json:"expires"`
}

// TutorOutput 没有写入能力。结果仅返回给发起人，正式保存复用现有目标和题目用例。
type TutorOutput struct {
	Raw      string                `json:"-"`
	RawModel string                `json:"-"`
	Segments []domain.SpeechCue    `json:"segments,omitempty"`
	Lines    []domain.CaptionLine  `json:"lines,omitempty"`
	Guide    string                `json:"guide,omitempty"`
	Items    []domain.Exercise     `json:"items,omitempty"`
	Feedback *domain.TutorFeedback `json:"feedback,omitempty"`
	Goal     *domain.Goal          `json:"goal,omitempty"`
	Reply    *domain.TutorReply    `json:"reply,omitempty"`
	Exercise *domain.Exercise      `json:"exercise,omitempty"`
}

// TutorCompletion 是服务商返回的文本和可选用量，不推算未知费用。
type TutorCompletion struct {
	Segments      []domain.SpeechCue
	Text          string
	Input, Output int
}

// TutorModel 是对宿主模型的最小端口。必须在发送前重新核对目的地，不允许自动改用第二个模型。
type TutorModel interface {
	// Destination 无参数，返回当前有效路由或未配置错误，不能产生外部请求。
	Destination() (TutorRoute, error)
	// Generate 接收可取消上下文、预览路由及提示，一次请求返回文本和用量，失败禁止盲重试。
	Generate(context.Context, TutorRoute, domain.TutorPrompt) (TutorCompletion, error)
}

// TutorCall 仅记录本机服务执行情况，不保留正文、完整地址、访问令牌或原始供应商错误。
type TutorCall struct {
	LocalMedia bool               `json:"-"`
	Background bool               `json:"-"`
	Quote      domain.TutorQuote  `json:"-"`
	Micros     int64              `json:"micros"`
	Reserved   int64              `json:"reserved"`
	Memories   []domain.MemoryRef `json:"-"`
	ID         string             `json:"id"`
	Purpose    string             `json:"purpose"`
	Model      string             `json:"model"`
	Provider   string             `json:"provider"`
	State      string             `json:"state"`
	Started    int64              `json:"started"`
	Duration   int64              `json:"duration"`
	Running    bool               `json:"running,omitempty"`
	Input      int                `json:"input_tokens"`
	Output     int                `json:"output_tokens"`
}

// tutorPassageReader 是本轮请求单独装配的外部来源端口。普通本地仓储没有跨来源读取权限。
type tutorPassageReader interface {
	// CheckTutorPassage 接收授权范围，返回原件缺失、版本变化、选文越界或用户撤权错误。不会获得其他资料。
	CheckTutorPassage(domain.TutorPassage) error
}

// TutorRepository 只允许核对用户选择的学习资料、授权范围和本机调用流水，模型不能写入正式业务数据。
type TutorRepository interface {
	// CurrentBudget 无参数，返回本机生效规则或禁用、缺项、冲突和读取错误。
	CurrentBudget() (domain.BudgetRule, error)
	// PreviewBudget 接收已确认范围的完整提示和计价标识，返回额度估计或超额错误，不占名额。
	PreviewBudget(domain.TutorPrompt, string) (domain.TutorQuote, error)
	// DrillBoard 无参数，返回本机题目历史或读取错误，用于交付前再查重，绝不把题库传给模型。
	DrillBoard() (domain.DrillBoard, error)
	// CheckTutorFocus 接收一次专注选段和可选目标号，返回核对版本后的范围摘要。来源变化或读取失败时阻断外发。
	CheckTutorFocus(domain.TutorFocus, string) (string, error)
	// CheckTutorSource 接收本地来源和已观察到的版本。返回过期、撤销或考试限制错误，不向模型提供附加资料。
	CheckTutorSource(domain.TutorSource) error
	// TutorMemories 接收身份与预览请求，返回核对本机许可、范围与禁止项后的片段、最早到期秒或读取错误。
	TutorMemories(string, domain.TutorInput) ([]string, int64, error)
	// TutorGoal 接收指定目标 ID，返回当前版本或缺失、读取错误。
	TutorGoal(string) (domain.Projection, error)
	// BeginTutor 接收身份和本机流水，唯一操作号冲突或写入失败时返回错误，禁止继续外发。
	BeginTutor(string, TutorCall) error
	// EndTutor 接收身份和已完成流水，返回落盘错误，失败保留费用未知标记。
	EndTutor(string, TutorCall) error
}

// tutorDigest 分别绑定完整输入和专注资料。追问能更换问题，仍须验证本轮选择与之前使用的材料版本相同。
type tutorDigest struct {
	request [32]byte
	focus   string
}

// tutorGrant 仅在内存保留摘要与已确认的排队输入。结果用于处理回执丢失，过期、手动停止及关闭时销毁。
type tutorGrant struct {
	// 排队后仅在许可期内保留手填输入，避免重启时从任务流水恢复私密提示或再次扣费。
	queued *domain.TutorInput
	// 外部选文只保留来源类别。来源模块的变更事件不能可靠定位到单一划线，按类别停止尚未交付的许可。
	passageFormat string
	// 仅持有复查所需的标识，不能在通知回调中保留原始提问、摘录或推断。
	check    *domain.TutorInput
	quote    domain.TutorQuote
	owner    string
	route    TutorRoute
	scope    tutorScope
	previous string
	digest   tutorDigest
	expires  time.Time
	cancel   context.CancelFunc
	result   *TutorOutput
}

// tutorScope 是上一轮可以被引用的范围。只保留标识和版本，不缓存用户问题或所选资料正文。
type tutorScope struct {
	report                                 domain.ReportLink
	purpose, mode, goal, version, memories string
	// 题内、英语和实验回执不能移作其他训练或实验版本的上下文。同一会话切题、继续作答及离线分叉都会产生新版本。
	kind, session, head string
}

// scopeOf 接收导师输入 in，返回不含正文的可比较范围，无错误。报告和记忆独立绑定各自所见的版本。
func scopeOf(in domain.TutorInput) tutorScope {
	scope := tutorScope{purpose: in.Purpose, mode: in.Mode, goal: in.Goal, version: in.Version}
	if in.Report != nil {
		scope.report = *in.Report
	}
	if src := in.Source; src != nil && (in.Purpose == "guidance" || src.BoundCoach()) && len(src.Heads) == 1 {
		scope.kind, scope.session, scope.head = src.Kind, src.ID, src.Heads[0]
	}
	if len(in.Memories) > 0 {
		raw, _ := json.Marshal(in.Memories)
		scope.memories = in.Access + ":" + string(raw)
	}
	return scope
}

// InvalidatePassages 接收来源类别 format（string），撤销该来源尚未交付的划线授权，无返回值或外部错误。
// 锁内只删除短期许可并通知取消，不等待网络。账本仍由原调用完成结算，已经收到请求的服务商可能计费。
func (g *TutorGate) InvalidatePassages(format string) {
	if format == "" {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	for key, grant := range g.grants {
		if grant.passageFormat == format {
			delete(g.grants, key)
			if grant.cancel != nil {
				grant.cancel()
			}
		}
	}
}

// InvalidateMemories 无参数，在本机许可、记忆或恢复变化时取消依赖记忆的请求并删除回执。普通问答不受影响，无外部调用或错误。
func (g *TutorGate) InvalidateMemories() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id, v := range g.grants {
		if v.scope.memories != "" {
			delete(g.grants, id)
			if v.cancel != nil {
				v.cancel()
			}
		}
	}
}

// allowsQuote 接收本次身份、模型、输入及专注范围摘要，返回是否可引用上轮对话。调用者持有授权锁，拒绝失效或跨范围引用，无外部错误。
func (g *TutorGate) allowsQuote(owner string, route TutorRoute, in domain.TutorInput, focus string) bool {
	if in.Previous == "" {
		return true
	}
	prev := g.grants[in.Previous]
	if prev == nil || prev.owner != owner || prev.route != route || prev.result == nil || prev.result.Reply == nil ||
		!time.Now().Before(prev.expires) || prev.scope != scopeOf(in) || prev.digest.focus != focus {
		return false
	}
	// 题内摘录只允许截取模型上次展示的回答。学生自己的反例或纠错单独放在本轮问题中，不能伪装为上轮原话。
	return in.Purpose != "guidance" || strings.Contains(prev.result.Reply.Answer, in.Quote)
}

// TutorGate 按身份限一项在途调用，所有外部 I/O 都在互斥区之外进行。可直接使用零值。
type TutorGate struct {
	mu     sync.Mutex
	grants map[string]*tutorGrant
	active map[string]string
	closed bool
}

// tutorMaterial 接收只读端口 repo、身份与用户输入 in，返回完整请求、绑定原始版本的摘要和最早授权截止时间。资料变化或字段不合法时返回错误。
func tutorMaterial(repo TutorRepository, owner string, in domain.TutorInput) (domain.TutorPrompt, tutorDigest, time.Time, error) {
	expires := time.Now().Add(5 * time.Minute)
	// 报告摘要由本人核对和删改。重读只验证版本，不得用原文替换用户缩减后的片段。
	if in.Source != nil && in.Source.BoundCoach() && (len(in.Compare) > 0 || in.Purpose != "coach") {
		return domain.TutorPrompt{}, tutorDigest{}, expires, errors.New("请单独确认专项点评")
	}
	if in.Report != nil {
		if err := checkReportInput(repo, in); err != nil {
			return domain.TutorPrompt{}, tutorDigest{}, expires, err
		}
	}
	var goal *domain.Projection
	if in.Goal != "" {
		p, err := repo.TutorGoal(in.Goal)
		if err != nil {
			return domain.TutorPrompt{}, tutorDigest{}, expires, errors.New("目标暂不可用，请刷新资料范围")
		}
		goal = &p
	}
	var p domain.TutorPrompt
	var err error
	if len(in.Compare) > 0 || in.Purpose == "material_compare" {
		// 单次目录查询取得一致快照。每次调用都重算双方版本，不重用上一轮的书目权限。
		reader, ok := repo.(MaterialRepository)
		if !ok {
			return p, tutorDigest{}, expires, errors.New("暂时无法核对资料")
		}
		rows, e := reader.MaterialRevisions("")
		if e != nil {
			return p, tutorDigest{}, expires, errors.New("资料不可用")
		}
		states, e := domain.MaterialHistory(rows)
		if e != nil {
			return p, tutorDigest{}, expires, errors.New("目录暂不可用")
		}
		p, err = in.ComparisonPrompt(states)
	} else {
		p, err = domain.BuildTutorPrompt(in, goal)
	}
	if err != nil {
		return p, tutorDigest{}, expires, err
	}
	// 每次生成或比对授权摘要时都重新核对来源，禁止把本机曾预览的文字当成当前有效许可。
	if in.Passage != nil {
		reader, ok := repo.(tutorPassageReader)
		if !ok {
			return p, tutorDigest{}, expires, errors.New("当前请求没有划线授权")
		}
		if err = reader.CheckTutorPassage(*in.Passage); err != nil {
			return p, tutorDigest{}, expires, err
		}
	}
	// 手填问题、后台任务和旧版入口同样不能绕过考试限制。预览、预留后、外发前及交付时重新读取现状。
	board, e := repo.DrillBoard()
	if e != nil || board.CheckTopicAccess(time.Now()) != nil {
		return p, tutorDigest{}, expires, errors.New("考试中或训练记录不完整，暂不可调用导师")
	}
	var focus string
	if in.Focus != nil {
		focus, err = repo.CheckTutorFocus(*in.Focus, in.Goal)
		if err != nil {
			return p, tutorDigest{}, expires, err
		}
	}
	if in.Source != nil {
		if err := repo.CheckTutorSource(*in.Source); err != nil {
			return p, tutorDigest{}, expires, err
		}
	}
	if len(in.Memories) > 0 {
		lines, until, err := repo.TutorMemories(owner, in)
		if err != nil {
			return p, tutorDigest{}, expires, err
		}
		// 许可一旦过期，正在等待的请求和可复用回执都必须同时失效。
		expires = minTime(expires, time.Unix(until, 0))
		p.User += "\n\n本人选中的记忆（仅供参考）\n" + strings.Join(lines, "\n")
		if len(p.User) > 32768 {
			return p, tutorDigest{}, expires, errors.New("本次资料过长，请减少引用")
		}
	}
	// 预算修订也是授权范围。调整额度或停用后，已经生成的预览、在途请求和旧回执均不能越过新规则。
	rule, err := repo.CurrentBudget()
	if err != nil {
		return p, tutorDigest{}, expires, err
	}
	// 固定结构只含整数、字符串与嵌套值对象。序列化包含用途、模式与目标版本，不能用相同文字换用另一份授权。
	raw, err := json.Marshal(struct {
		In     domain.TutorInput
		Prompt domain.TutorPrompt
		Budget string
	}{in, p, rule.ID})
	return p, tutorDigest{request: sha256.Sum256(raw), focus: focus}, expires, err
}

// Preview 接收本机仓储、模型、身份、随机操作号和用户请求，返回最长五分钟且不超过所选记忆有效期的本地预览。不配置模型或授权池满时返回错误。
func (g *TutorGate) Preview(repo TutorRepository, model TutorModel, owner, id string, in domain.TutorInput) (TutorPreview, error) {
	var zero TutorPreview
	if owner == "" || id == "" || model == nil {
		return zero, errors.New("缺少身份或可用模型")
	}
	route, err := tutorDestination(repo, model, in)
	if err != nil {
		return zero, err
	}
	p, digest, expires, err := tutorMaterial(repo, owner, in)
	if err != nil {
		return zero, err
	}
	if in.LocalBatch != "" {
		rule, e := repo.CurrentBudget()
		if e != nil || route.MediaBinding(owner, in.Purpose, rule) != in.LocalBatch {
			return zero, errors.New("本机服务或预算已变化，请重新授权整轨处理")
		}
	}
	quote, err := repo.PreviewBudget(p, route.PriceKey())
	if err != nil {
		return zero, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return zero, errors.New("导师服务已关闭")
	}
	if g.grants == nil {
		g.grants = map[string]*tutorGrant{}
		g.active = map[string]string{}
	}
	if len(g.grants) >= 128 || g.grants[id] != nil {
		return zero, errors.New("待核对的预览过多，请先关闭旧预览")
	}
	if !g.allowsQuote(owner, route, in, digest.focus) {
		return zero, errors.New("上一轮已过期或范围发生变化，请移除引文后重新预览")
	}
	// 追问不能借新的五分钟预览延长上次已授权的材料期限。与停止操作共用同一把锁，避免读到已释放的回执。
	if in.Previous != "" {
		expires = minTime(expires, g.grants[in.Previous].expires)
	}
	grant := &tutorGrant{quote: quote, previous: in.Previous, owner: owner, route: route, digest: digest, expires: expires, scope: scopeOf(in)}
	if in.Passage != nil {
		grant.passageFormat = in.Passage.Source.Format
	}
	if len(in.Memories) > 0 {
		grant.check = &domain.TutorInput{Purpose: in.Purpose, Goal: in.Goal, Access: in.Access, Memories: append([]domain.MemoryRef(nil), in.Memories...)}
	}
	g.grants[id] = grant
	// 定时器只持有标识，过期后清除回执并取消尚未完成的调用。重新启动不会恢复外发许可。
	time.AfterFunc(time.Until(expires), func() { g.Stop(owner, id) })
	return TutorPreview{Quote: quote, ID: id, Route: route, Prompt: p, Expires: grant.expires.Unix()}, nil
}

// Stop 接收身份和操作号。先移除授权再取消在途操作，未知或其他身份的标识幂等忽略，无返回值和错误。
func (g *TutorGate) Stop(owner, id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if v := g.grants[id]; v != nil && v.owner == owner {
		delete(g.grants, id)
		// 撤销被引用的上一轮时，一并取消尚未交付的追问。已经交付的回复拥有独立的单次回执。
		for key, child := range g.grants {
			if child.previous == id && child.result == nil {
				delete(g.grants, key)
				if child.cancel != nil {
					child.cancel()
				}
			}
		}
		if v.cancel != nil {
			v.cancel()
		}
	}
}

// Running 接收本机身份和操作号，返回该调用是否仍占用执行名额。停止后也要等在途调用退出，避免人工核对覆盖真实回执。
func (g *TutorGate) Running(owner, id string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return id != "" && g.active[owner] == id
}

// Reconcile 接收本机流水存储、身份、操作号和用户核实的服务商计费情况。只允许确认已退出的未知调用，无网络发送。
func (g *TutorGate) Reconcile(repo TutorLedger, owner, id string, charged bool) error {
	g.mu.Lock()
	busy := g.active[owner] == id || g.grants[id] != nil
	g.mu.Unlock()
	if owner == "" || id == "" || busy {
		return errors.New("请求仍在处理，请等待结束后再核对")
	}
	// 操作号由服务端随机生成且禁止复用，退出后不会重新调度。并发核对由数据库条件写入仲裁。
	return repo.ResolveTutor(owner, id, charged)
}

// TutorLedger 只处理本机账单核对，不授予任何再次调用模型的能力。
type TutorLedger interface {
	// ResolveTutor 接收身份、操作号与是否计费，返回条件写入结果，已被另一页面处理时拒绝覆盖。
	ResolveTutor(string, string, bool) error
}

// Close 无参数，模块关闭时取消所有请求并拒绝后续预览，无返回值或外部错误。
func (g *TutorGate) Close() {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closed = true
	for id, v := range g.grants {
		if v.cancel != nil {
			v.cancel()
		}
		delete(g.grants, id)
	}
}

// decodeTutor 接收原始模型响应、已确认请求、实际提示和本地标识生成器，返回经过校验的草案或错误。禁止混合用途和尾随指令。
func decodeTutor(text string, in domain.TutorInput, p domain.TutorPrompt, next func() string) (TutorOutput, error) {
	var out TutorOutput
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```json") && strings.HasSuffix(text, "```") {
		text = strings.TrimSuffix(strings.TrimPrefix(text, "```json"), "```")
	}
	d := json.NewDecoder(strings.NewReader(text))
	d.DisallowUnknownFields()
	// decode 接收目标结构指针，返回是否只有一个严格匹配的对象，解析错误不回显敏感原文。
	decode := func(dst any) bool { return len(text) <= 65536 && d.Decode(dst) == nil && d.Decode(new(any)) == io.EOF }
	purpose := in.Purpose
	switch purpose {
	case "caption_translation":
		// 严格拒绝额外字段和部分成功，只有逐句匹配原授权顺序的临时译文可以交给用户校对。
		var batch struct {
			Lines []domain.CaptionLine `json:"lines"`
		}
		if decode(&batch) && in.Captions.AcceptsTranslation(batch.Lines) {
			out.Lines = batch.Lines
			return out, nil
		}
	case "hint":
		// 模型只能推荐本阶段的一个方法。丢弃所有其他字段和自由文字，实际提示由学习领域在保存步骤后提供。
		var choice struct {
			Guide string `json:"guide"`
		}
		if decode(&choice) && in.AcceptsGuide(choice.Guide) {
			out.Guide = choice.Guide
			return out, nil
		}
	case "variation":
		var batch struct {
			Items []domain.Exercise `json:"items"`
		}
		if decode(&batch) && in.Variants != nil && in.Variants.CheckCandidates(batch.Items) == nil {
			out.Items = batch.Items
			return out, nil
		}
	case "cause", "critique", "project_review":
		var v domain.TutorFeedback
		if decode(&v) && v.Valid(purpose, p.User) {
			out.Feedback = &v
			return out, nil
		}
	case "route":
		var v domain.RouteProposal
		if decode(&v) {
			if goal, err := v.Draft(next); err == nil {
				out.Goal = &goal
				return out, nil
			}
		}
	case "job_focus", "job_follow":
		var reply domain.TutorReply
		if decode(&reply) && in.AcceptsJobReply(reply) {
			out.Reply = &reply
			return out, nil
		}
	case "coach", "diagnose", "guidance", "material_compare":
		var v domain.TutorReply
		if decode(&v) {
			if answer, err := v.Verified(p); err == nil {
				out.Reply = &answer
				return out, nil
			}
		}
	case "exercise":
		var v domain.Exercise
		if decode(&v) && v.ValidateProposal() == nil {
			out.Exercise = &v
			return out, nil
		}
	}
	return out, errors.New("模型输出未通过格式或内容校验，未保存。请核对用量后再决定是否重新生成")
}

// beforeTutorKey 在本次调用中传递最终复核步骤，避免代理等待期间授权到期或目标被修改。
type beforeTutorKey struct{}

// CheckTutorSend 接收当前上下文，返回取消或资料失效错误。无附加校验的独立传输测试仅检查上下文状态。
func CheckTutorSend(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if check, ok := ctx.Value(beforeTutorKey{}).(func() error); ok {
		return check()
	}
	return nil
}

// Run 接收可取消请求、存储与模型端口、身份、操作号、确认内容和本地 ID 生成器。
// 返回同一操作的临时结果。预览变化、重复并发、超时或回执未知均停止，不因重试或刷新重复扣费。
func (g *TutorGate) Run(parent context.Context, repo TutorRepository, model TutorModel, owner, id string, in domain.TutorInput, next func() string) (TutorOutput, error) {
	return g.execute(parent, repo, model, owner, id, in, next, false)
}

// execute 接收父上下文、仓储、模型、身份与票据字符串、输入、编号工厂及后台标志。返回已核对结果或授权、预算、模型错误。
// 转交后台的票据禁止前台执行，避免用户在暂停后从旧页面绕开任务控制。
func (g *TutorGate) execute(parent context.Context, repo TutorRepository, model TutorModel, owner, id string, in domain.TutorInput, next func() string, background bool) (TutorOutput, error) {
	var zero TutorOutput
	if parent.Err() != nil || owner == "" || model == nil {
		return zero, errors.New("导师请求不可用")
	}
	prompt, digest, _, err := tutorMaterial(repo, owner, in)
	if err != nil {
		g.Stop(owner, id)
		return zero, err
	}
	route, err := tutorDestination(repo, model, in)
	if err != nil {
		g.Stop(owner, id)
		return zero, err
	}
	g.mu.Lock()
	v := g.grants[id]
	if v != nil && (v.queued != nil) != background {
		g.mu.Unlock()
		return zero, errors.New("请在原入口核对任务状态")
	}
	if v != nil && v.owner != owner {
		g.mu.Unlock()
		return zero, errors.New("操作身份无效")
	}
	if v == nil || v.owner != owner || v.route != route || v.digest != digest || !time.Now().Before(v.expires) || v.result == nil && !g.allowsQuote(owner, route, in, digest.focus) {
		g.mu.Unlock()
		g.Stop(owner, id)
		return zero, errors.New("授权已失效，或模型、资料、用途有变化，请重新预览")
	}
	if v.result != nil {
		saved := *v.result
		g.mu.Unlock()
		return saved, nil
	}
	if g.active[owner] != "" {
		g.mu.Unlock()
		return zero, errors.New("已有导师请求正在执行，请等待或停止后再试")
	}
	// 占位与授权核验在同一临界区内。取消后仍需等实际调用退出再释放并发名额，避免旧请求尚未结束时重复计费。
	ctx, cancel := context.WithDeadline(parent, minTime(v.expires, time.Now().Add(90*time.Second)))
	v.cancel = cancel
	g.active[owner] = id
	g.mu.Unlock()
	// 只有本机预算明确拒绝且尚未登记调用时才能暂停保留许可。回执不明或已经发出时永远不走该路径。
	pause := false
	// 无参数清理函数保证任一失败路径都释放名额。仅成功且未撤销的回执可在授权期内重读。
	defer func() {
		cancel()
		g.mu.Lock()
		defer g.mu.Unlock()
		delete(g.active, owner)
		if pause && g.grants[id] == v {
			v.cancel = nil
		} else if v.result == nil {
			delete(g.grants, id)
		}
	}()
	started := time.Now()
	rule, err := repo.CurrentBudget()
	// 避免解析路由与预留之间发生降权，即使单价不变也按最新规则重新核对站点和用途。
	effective, routeErr := route.HostRoute().ForInput(rule, in)
	if err != nil || routeErr != nil || effective != route || rule.Quote(prompt, route.PriceKey()) != v.quote {
		return zero, errors.New("导师预算已变化，请重新预览")
	}
	// 逐片校验配置和预算。预览与调度间发生开关变化时不能把本地批次切到外部服务。
	if in.LocalBatch != "" && route.MediaBinding(owner, in.Purpose, rule) != in.LocalBatch {
		return zero, errors.New("已停止本次本机媒体处理")
	}
	call := TutorCall{LocalMedia: in.LocalBatch != "", Background: background || in.LocalBatch != "", Quote: v.quote, Reserved: v.quote.Reserved, Memories: in.Memories, ID: id, Purpose: in.Purpose, Model: route.Model, Provider: route.Provider, Started: started.Unix(), State: "unknown"}
	// 账本区分外部划线与手填讲解，只记录用途，不保留来源标识、标题、选文或个人问题。
	if in.Passage != nil {
		call.Purpose = "passage_" + in.Purpose
	}
	if err = repo.BeginTutor(owner, call); err != nil {
		var rejected BudgetRejected
		if errors.As(err, &rejected) {
			pause = background
			return zero, rejected
		}
		return zero, errors.New("无法登记本次操作，已停止发送。请先核对调用记录")
	}
	// 预留成功后再核对来源，避免数据库等待期间的修改被带入旧授权。网络请求不占用写事务。
	_, current, _, checkErr := tutorMaterial(repo, owner, in)
	if ctx.Err() != nil || checkErr != nil || current != digest {
		call.State = "skipped"
		if err = repo.EndTutor(owner, call); err != nil {
			return zero, errors.New("未发送，记录更新失败")
		}
		return zero, errors.New("请求已取消或资料更新，未发送")
	}
	// 无参回调只比较本轮材料摘要，不持有互斥锁跨越存储或网络调用。传输前再检查一次，错误即停止发送。
	ctx = context.WithValue(ctx, beforeTutorKey{}, func() error {
		_, latest, _, e := tutorMaterial(repo, owner, in)
		if e != nil || latest != digest {
			return errors.New("授权材料已变化")
		}
		return ctx.Err()
	})
	response, sendErr := model.Generate(ctx, route, prompt)
	call.Duration = time.Since(started).Milliseconds()
	// 不接受负数、缺失或异常大用量来冲减余额。未取得可信的完整用量时按预留占用，费用继续显示未知。
	if response.Input > 0 && response.Input <= 100000000 {
		call.Input = response.Input
	}
	if response.Output > 0 && response.Output <= 100000000 {
		call.Output = response.Output
	}
	call.Micros = rule.Estimate(int64(call.Input), int64(call.Output), route.PriceKey())
	var out TutorOutput
	if sendErr == nil {
		// 语音接口返回的相对时间只能由本次授权区间解释，不能进入文本模型的提示、批改或出题分支。
		if in.Legacy != nil {
			if strings.TrimSpace(response.Text) == "" || len(response.Text) > 65536 {
				err = errors.New("未收到有效回复")
			} else {
				out.Raw = response.Text
				out.RawModel = route.Model
			}
		} else if prompt.Speech {
			out.Segments, err = in.Transcript(response.Segments)
		} else {
			out, err = decodeTutor(response.Text, in, prompt, next)
		}
		// 模型提交后才核对本机历史。只校验临时题组，发布时会在写事务里重新核对并发新增的题目。
		if err == nil && len(out.Items) > 0 {
			board, loadErr := repo.DrillBoard()
			if loadErr != nil {
				err = errors.New("暂时无法核对题库，请先检查调用记录")
			} else {
				err = board.CheckNewPrompts(out.Items)
			}
		}
		call.State = "done"
		// 对明确选择的不计费本机服务，成功回执即结算。请求失败、丢弃或无法核对仍进入人工核查。
		if call.LocalMedia {
			call.State = "local"
		}
		if err != nil {
			call.State = "invalid"
		}
	} else {
		err = errors.New("请求中断或未取得有效回执，费用待核对。系统不会自动重发")
	}
	// 外部已经收到的输入无法撤回。结果交付前再校验来源、身份、配置与授权，切换后的旧结果不得继续使用。
	currentRoute, routeErr := tutorDestination(repo, model, in)
	_, current, _, checkErr = tutorMaterial(repo, owner, in)
	if ctx.Err() != nil || routeErr != nil || currentRoute != route || checkErr != nil || current != digest {
		call.State = "discarded"
		err = errors.New("请求已停止或授权范围变化，已丢弃结果。请核对服务商用量")
	}
	if storeErr := repo.EndTutor(owner, call); storeErr != nil {
		return zero, errors.New("未能确认本机调用记录，费用待核对，请勿直接重发")
	}
	if err != nil {
		return zero, err
	}
	// 账本落盘可能等待其他事务。等待期间模型配置、考试状态、目标和引用资料都可能变化。
	// 结算描述已发生的调用，不能因结果失效而退回额度。交付前在授权锁外重新核对，失败则不缓存也不重发。
	if ctx.Err() != nil {
		return zero, errors.New("请求已停止，模型调用已登记，未交付结果")
	}
	_, current, _, checkErr = tutorMaterial(repo, owner, in)
	currentRoute, routeErr = tutorDestination(repo, model, in)
	if checkErr != nil || current != digest || routeErr != nil || currentRoute != route {
		return zero, errors.New("结算期间模型或授权范围变化，已丢弃结果，请核对调用记录")
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.grants[id] != v || ctx.Err() != nil || !time.Now().Before(v.expires) {
		return zero, errors.New("授权已撤销，结果已丢弃")
	}
	// 划线、转写和翻译不提供后续对话引用。交付后立即销毁授权，不缓存私有结果，也不允许重复提交同一票据。
	if len(in.Compare) == 0 && in.Job == nil && in.Legacy == nil && in.Speech == nil && in.Captions == nil && in.Passage == nil {
		v.result = &out
	}
	return out, nil
}

// minTime 接收两个绝对截止时间，返回较早的时刻。请求上限不能延长已有授权，无错误。
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

// BudgetRejected 仅用于可公开的预算拒绝原因，数据库和服务商的内部错误不会透传到页面。
type BudgetRejected string

// Error 无参数，返回已通过领域校验的提示文字，无外部错误。
func (e BudgetRejected) Error() string { return string(e) }

// InvalidateBudget 无参数，清除已变更预算下的临时许可并取消在途调用。实际退出前继续保留并发名额，无返回值。
func (g *TutorGate) InvalidateBudget() {
	g.mu.Lock()
	defer g.mu.Unlock()
	for id, v := range g.grants {
		if v.cancel != nil {
			v.cancel()
		}
		delete(g.grants, id)
	}
}

// RecheckMemories 接收当前学习仓储 repo，无返回值。记录被撤销或修正后复查已有授权，读取失败即取消，不持互斥锁等待数据库。
func (g *TutorGate) RecheckMemories(repo TutorRepository) {
	g.mu.Lock()
	pending := map[string]*tutorGrant{}
	for id, v := range g.grants {
		if v.check != nil {
			pending[id] = v
		}
	}
	g.mu.Unlock()
	for id, v := range pending {
		if _, _, err := repo.TutorMemories(v.owner, *v.check); err != nil {
			g.Stop(v.owner, id)
		}
	}
}
