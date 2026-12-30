// 资料拆解用例只接收当前执行身份已授权的文字及本地检查点，不依赖原件阅读器、模型或外部服务。
package application

import "dashbord/modules/practice/domain"

// ChapterRepository 由当前请求或分段事务的仓储实现，资料与可重用检查点必须处在同一读取快照内。
type ChapterRepository interface {
	// MaterialRevisions 接收非空资料号，返回原始修订及存储错误。
	MaterialRevisions(string) ([]domain.MaterialRevision, error)
	// ChapterHistory 接收本机身份、资料号和当前时间戳，返回可复用的本机任务或读取错误。
	ChapterHistory(string, string, int64) ([]domain.ChapterJob, error)
}

// ChapterCommand 不接受客户端提交的章节结果、费用、授权身份或版本定位。预览仅解析范围，启动需要再次确认摘要和勾选项。
type ChapterCommand struct {
	Action   string `json:"action"`
	ID       string `json:"id"`
	Material string `json:"material"`
	Mode     string `json:"mode"`
	Text     string `json:"text"`
	Digest   string `json:"digest"`
	Picks    []int  `json:"picks"`
	Control  int    `json:"control"`
	Index    int    `json:"index"`
	Priority bool   `json:"priority"`
	Confirm  bool   `json:"confirm"`
}

// ChapterSource 接收仓储及资料号，返回当前单份投影或读取错误。资料缺失时交给领域决定等待或拒绝，不读取全工作区。
func ChapterSource(repo ChapterRepository, id string) (domain.MaterialState, error) {
	var zero domain.MaterialState
	if len(id) != 36 {
		return zero, domain.ChapterIssue("资料号无效")
	}
	rows, err := repo.MaterialRevisions(id)
	if err != nil {
		return zero, err
	}
	states, err := domain.MaterialHistory(rows)
	if err != nil || len(states) != 1 {
		return zero, err
	}
	return states[0], nil
}

// PrepareChapters 接收当前事务、执行者、命令与当前秒数。返回有复用标志的计划或预览失效错误，预览路径不写入数据库。
func PrepareChapters(repo ChapterRepository, owner string, c ChapterCommand, now int64) (domain.ChapterJob, error) {
	var zero domain.ChapterJob
	m, err := ChapterSource(repo, c.Material)
	if err != nil {
		return zero, err
	}
	if c.Action == "preview" {
		c.Picks = nil
	}
	j, err := domain.PlanChapters(m, c.Mode, c.Text, c.Picks)
	if err != nil {
		return zero, err
	}
	if c.Action != "preview" && (c.Action != "start" || !c.Confirm || len(c.Picks) == 0 || c.Digest != j.Digest) {
		return zero, domain.ChapterIssue("内容、资料版本或范围已变化，请重新预览")
	}
	old, err := repo.ChapterHistory(owner, c.Material, now)
	if err != nil {
		return zero, err
	}
	j.ID, j.Priority, j.Expires = c.ID, c.Priority, now+7*86400
	j.Reuse(old)
	return j, nil
}
