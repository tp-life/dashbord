// 通用训练写入用例。调用者负责事务，所有事件、证据和同步意图一并提交或回滚。
package application

import (
	"dashbord/modules/practice/domain"
	"reflect"
	"slices"
	"time"
)

// TopicRepository 只向本机核对用例开放必要的读取，使用调用方现有事务，避免校验和写入之间切换路线版本。
type TopicRepository interface {
	// TutorGoal 接收目标号，返回该目标当前投影，记录缺失或读取失败时返回错误。
	TutorGoal(string) (domain.Projection, error)
	// InterviewWeaknesses 接收面试号，返回当前事务中的薄弱项版本、缺失的空值或读取错误。
	InterviewWeaknesses(string) (*domain.InterviewWeaknesses, error)
}

// CheckTopicSource 接收同一事务中的只读端口 repo、用户选择 src、训练快照 board 和时间 now。
// 返回读取或来源冲突错误。预览、发送、交付和发布共享核对逻辑，读取的目标与面试内容不返回给模型。
func CheckTopicSource(repo TopicRepository, src domain.TutorSource, board domain.DrillBoard, now time.Time) error {
	var goal *domain.Projection
	var points *domain.InterviewWeaknesses
	switch src.Kind {
	case "goal_step":
		current, err := repo.TutorGoal(src.ID)
		if err != nil {
			return err
		}
		goal = &current
	case "interview_weak":
		current, err := repo.InterviewWeaknesses(src.ID)
		if err != nil {
			return err
		}
		points = current
	}
	if err := src.CheckTopic(board, now, goal, points); err != nil {
		return DrillConflict(err.Error())
	}
	return nil
}

// DrillRepository 限定当前事务可以读写的训练事实和知识点证据。远端接收不经过本地提交用例。
type DrillRepository interface {
	TopicRepository
	// MaterialRevisions 接收资料号，返回同一事务中的全部修订或读取错误。只有新建资料变式才需要查询。
	MaterialRevisions(string) ([]domain.MaterialRevision, error)
	// DrillBoard 无参数，返回当前训练投影或读取、重放错误。
	DrillBoard() (domain.DrillBoard, error)
	// AppendDrill 接收不可变事件，写入事实与同步意图，返回存储错误。
	AppendDrill(domain.DrillEvent) error
	// CanRecord 接收知识点编号，返回是否允许新建关联或读取错误。
	CanRecord(string) (bool, error)
	// EvidenceHistory 接收知识点编号，空串表示全部，返回同一事务内的历史复核记录或读取错误。
	EvidenceHistory(string) ([]domain.Evidence, error)
	// AppendEvidence 接收指向原作答的证据，返回写入错误。
	AppendEvidence(domain.Evidence) error
}

// DrillConflict 表示在当前训练状态下无法接受的操作。存储和提交事务失败保留原错误，避免把暂时故障当成用户需要修改的冲突。
type DrillConflict string

// Error 无参数，返回可供用户核对的领域拒绝原因字符串，不产生新的错误。
func (reason DrillConflict) Error() string { return string(reason) }

// SubmitDrill 接收事务仓储 repo、客户端操作 cmd 和服务端时间 now，返回确认事件或冲突、格式及存储错误。
func SubmitDrill(repo DrillRepository, cmd domain.DrillCommand, now time.Time) (domain.DrillEvent, error) {
	return SubmitCheckedDrill(repo, cmd, now, nil)
}

// SubmitCheckedDrill 接收同一事务的训练仓储 repo、命令 cmd、服务端时间 now 及可选分组错因 cause。
// 返回确认事件或版本、归属、存储错误。nil 表示普通操作，空字符串表示仅允许未归因组，核对条件不进入同步实体。
func SubmitCheckedDrill(repo DrillRepository, cmd domain.DrillCommand, now time.Time, cause *string) (domain.DrillEvent, error) {
	return SubmitDrillWithChecks(repo, cmd, now, DrillChecks{Cause: cause})
}

// TopicPublication 是单次授权，不嵌入 DrillCommand。这样同步、导出、恢复和训练报告都接触不到私人来源。
type TopicPublication struct {
	Source  domain.TutorSource `json:"source"`
	Confirm bool               `json:"confirm"`
}

// DrillChecks 与训练事件分开传递本次校验意图。陌生题、复测和独立命题互斥，远端重放不读本机许可。
type DrillChecks struct {
	// 只接收本次选段的弱引用。原件权限在事务外核实，事务内只对照本模块的书目与考试状态。
	Passage     *domain.TutorPassage `json:"passage,omitempty"`
	Pattern     string               `json:"check_pattern,omitempty"`
	Publication *TopicPublication    `json:"publication,omitempty"`
	Cause       *string              `json:"check_cause,omitempty"`
}

// CheckPassagePublication 接收待保存命令 cmd，返回用途或确认错误。读取外部来源前与事务内调用同一规则，拒绝夹带正文。
func (checks DrillChecks) CheckPassagePublication(cmd domain.DrillCommand) error {
	p, pub := checks.Passage, checks.Publication
	if p != nil && (cmd.Variation == nil || !cmd.Variation.Detached || pub == nil || !pub.Confirm || pub.Source.Kind != "topic" || p.Purpose != "variation" || p.Text != "" || p.WorkspaceExcerpt() && p.CheckExcerpt(true) != nil) {
		return DrillConflict("请重新核对选段出题授权与独立发布范围")
	}
	return nil
}

// SubmitDrillWithChecks 接收同事务仓储 repo、操作 cmd、时间 now 和本机核对选项 checks。
// 返回不可变回执或存储与规则错误。先处理同号重试，再核对题组，确保重试不会被误认为重复开卷。
func SubmitDrillWithChecks(repo DrillRepository, cmd domain.DrillCommand, now time.Time, checks DrillChecks) (domain.DrillEvent, error) {
	cause, publication := checks.Cause, checks.Publication
	var zero domain.DrillEvent
	independent := cmd.Variation != nil && cmd.Variation.Detached
	if independent != (publication != nil) || publication != nil && (!publication.Confirm || !publication.Source.Independent() || cause != nil) {
		return zero, DrillConflict("请单独确认脱敏后的题目可进入普通题库并随学习同步备份")
	}
	b, err := repo.DrillBoard()
	if err != nil {
		return zero, err
	}
	// 浏览器多选为空时发送空数组，数据库按 omitempty 省略空数组。先统一空值，确保断线重试仍能匹配同一操作。
	if len(cmd.More) == 0 {
		cmd.More = nil
	}
	if len(cmd.MergeHeads) == 0 {
		cmd.MergeHeads = nil
	}
	if cmd.Variation != nil && len(cmd.Variation.MergeHeads) == 0 {
		meta := *cmd.Variation
		meta.MergeHeads = nil
		cmd.Variation = &meta
	}
	// 重试必须先匹配已提交内容，避免恢复旧版本、关联已移除知识点时把已经成功的操作误报为冲突。
	if old, ok := b.Events[cmd.ID]; ok {
		if !reflect.DeepEqual(old.DrillCommand, cmd) {
			return zero, DrillConflict("操作号已被使用，请核对原始内容")
		}
		return old, nil
	}
	// 原件读取期间本机可能发生解绑或进入考试。与新事件使用同一事务快照，避免把旧的核对结果带进新版本。
	if p := checks.Passage; p != nil {
		if err = checks.CheckPassagePublication(cmd); err != nil {
			return zero, err
		}
		var rows []domain.MaterialRevision
		if !p.WorkspaceExcerpt() {
			rows, err = repo.MaterialRevisions(p.Material)
			if err != nil {
				return zero, err
			}
		}
		if err = p.CheckMaterial(rows, b, now); err != nil {
			return zero, DrillConflict(err.Error())
		}
	}
	if checks.Pattern != "" {
		if cause != nil || publication != nil {
			return zero, DrillConflict("请单独确认专题练习")
		}
		if err = b.CheckPattern(checks.Pattern, cmd, now); err != nil {
			return zero, DrillConflict(err.Error())
		}
	}
	if cmd.Set != nil && cmd.Set.Concept != "" {
		ok, err := repo.CanRecord(cmd.Set.Concept)
		if err != nil {
			return zero, err
		}
		if !ok {
			return zero, DrillConflict("该知识点已不可用，请重新选择")
		}
	}
	// 抽题后另一端可能先提交新失败或撤回主观复核。开卷前在本次写事务重新检查，失败不留下空会话。
	if cause != nil || cmd.Set != nil && (cmd.Set.Spot || cmd.Set.Mode == "retest") {
		history, err := repo.EvidenceHistory("")
		if err != nil {
			return zero, err
		}
		b.ResolveReviews(history, now)
		// 沿用训练写事务和原号回执。所有复测入口读取同一份最新事实，避免双击或旧页面绕开分组校验。
		if cause != nil || cmd.Set.Mode == "retest" {
			err = b.CheckRetest(cmd, cause)
		} else {
			err = b.CheckSpot(*cmd.Set)
		}
		if err != nil {
			return zero, DrillConflict(err.Error())
		}
	}
	// 内置题在第一次使用时才进入持久层，确保读页面不触发同步，同时让备份携带原始答案和解析。
	for _, seed := range domain.DrillSeeds() {
		if seed.ID == cmd.ID || seed.ID == cmd.Base {
			return zero, DrillConflict("内置题目不能覆盖，请另建题目")
		}
		if cmd.Set == nil || !slices.Contains(cmd.Set.Items, seed.ID) || b.Events[seed.ID].ID != "" {
			continue
		}
		// 通道诊断题可直接从启动目录选择。未发布的专题题号不能用普通组卷绕开核对或提前暴露题面。
		if checks.Pattern == "" && domain.IsAlgorithmSeed(seed.ID) {
			return zero, DrillConflict("请从算法专题确认首次开卷")
		}
		if err = repo.AppendDrill(seed); err != nil {
			return zero, err
		}
		b.Events[seed.ID] = seed
	}
	e, err := b.Next(cmd, now.UTC().Unix())
	if err != nil {
		return zero, DrillConflict(err.Error())
	}
	// Next 已校验来源结构。只在本机首次发布时核对资料版本，旧题修订沿用原引用，不因原件被移除而锁死。
	if cmd.Variation != nil && cmd.Variation.Reading != nil {
		src := cmd.Variation.ReadingSource()
		rows, err := repo.MaterialRevisions(src.ID)
		if err != nil {
			return zero, err
		}
		if err = src.CheckReading(b, now, rows); err != nil {
			return zero, DrillConflict(err.Error())
		}
	}
	// 先命中原操作回执，再核对新操作的私人来源。删除面试不应使已成功发布的同号重试变成失败。
	if publication != nil {
		if err = CheckTopicSource(repo, publication.Source, b, now); err != nil {
			return zero, err
		}
	}
	if err = repo.AppendDrill(e); err != nil {
		return zero, err
	}
	if cmd.Action == "submit" {
		// 只在开场时检查目标可用性。后续路线变化不影响已经固定的弱引用，诊断只建议起点。
		for _, s := range b.Sessions {
			if s.Head != cmd.Base || s.Set.Concept == "" || s.Set.Mode == "diagnose" {
				continue
			}
			kind := "quiz"
			if s.Current.Subjective() {
				kind = "retell"
			}
			err = repo.AppendEvidence(domain.Evidence{ID: e.ID, Root: e.ID, Ref: e.ID, Kind: kind, Concept: s.Set.Concept, Scene: s.Set.Scene, Seq: 1, At: e.At})
			if err != nil {
				return zero, err
			}
			break
		}
	}
	return e, nil
}

// DownloadDrill 接收只读仓储、所见会话头和下载数量，返回最小试卷或读取、业务冲突错误。
// 不登记出站意图。设备副本可按会话重建，正式作答仍逐条经 SubmitDrill 核验并进入学习同步与备份。
func DownloadDrill(repo DrillRepository, head string, count int) (domain.OfflinePaper, error) {
	b, err := repo.DrillBoard()
	if err != nil {
		return domain.OfflinePaper{}, err
	}
	paper, err := b.DownloadPaper(head, count)
	if err != nil {
		return domain.OfflinePaper{}, DrillConflict(err.Error())
	}
	return paper, nil
}
