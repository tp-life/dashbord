// 批量导入用例只接受题包和显式选中的行。预览与确认共享领域校验，写入失败由调用方回滚全部题目和同步意图。
package application

import (
	"dashbord/modules/practice/domain"
	"encoding/json"
	"fmt"
	"github.com/google/uuid"
	"strings"
)

// PackWriteError 只公开失败的题号。底层错误可能含有文件位置或题目正文，仅保留在当前调用链内。
type PackWriteError struct {
	Row   int
	cause error
}

// Error 无参数，返回可安全展示的题号与恢复建议，不拼接原始数据库错误，无异常。
func (e *PackWriteError) Error() string {
	return fmt.Sprintf("第 %d 题保存失败，本批未写入。请核对后重新预览", e.Row)
}

// Unwrap 无参数，返回供内部错误分类的持久化错误，无外部副作用。
func (e *PackWriteError) Unwrap() error { return e.cause }

// PackChoice 使用从一开始的行号和预览时的类别。同题面异内容必须本人明确选择另存。
type PackChoice struct {
	Row    int    `json:"row"`
	Status string `json:"status"`
}

// PackRequest 传递独立文本题包和预览时选中的项。仅预览时不允许写入。
type PackRequest struct {
	Pack    domain.ExercisePack `json:"pack"`
	Choices []PackChoice        `json:"choices,omitempty"`
}

// PackResult 返回预览或实际新增题目的标识。跳过项不自动加入当前训练，也不修改历史。
type PackResult struct {
	// 仅内部组合导入使用保护点编号。单独题包接口保持原有响应格式。
	Batch string           `json:"-"`
	Rows  []domain.PackRow `json:"rows"`
	Added []string         `json:"added"`
}

// packID 接收规范化的试题 q，返回同一版本内跨设备一致的 UUID。结构仅含文本和切片，可直接序列化，无外部错误。
func packID(q domain.Exercise) string {
	body, _ := json.Marshal(q)
	return uuid.NewSHA1(uuid.NameSpaceURL, append([]byte("practice.exercises.v1/"), body...)).String()
}

// ImportExercises 接收同一事务内的仓储 repo 和请求 req。返回逐行预览与新增版本号，错误时不允许提交部分记录。
func ImportExercises(repo DrillRepository, req PackRequest) (PackResult, error) {
	var out PackResult
	// 旧题目版本不可变。以事务开始时的全部事件作为保护快照，整批只追加新根，不覆盖任何已有版本或会话。
	board, err := repo.DrillBoard()
	if err != nil {
		return out, err
	}
	out.Rows, err = board.InspectPack(req.Pack, packID)
	if err != nil {
		return out, DrillConflict(err.Error())
	}
	out.Added = []string{}
	previous := 0
	for _, c := range req.Choices {
		if c.Row <= previous || c.Row > len(out.Rows) || (c.Status != "new" && c.Status != "conflict") {
			return PackResult{}, DrillConflict("请按题包顺序核对所选行")
		}
		previous = c.Row
		row := out.Rows[c.Row-1]
		// 回执丢失后原样重发，内容完全相同的项直接跳过。新出现的同题面冲突必须重新核对。
		if row.Status == "duplicate" {
			continue
		}
		if row.Status != c.Status {
			return PackResult{}, DrillConflict(fmt.Sprintf("第 %d 题预览已变化，请重新核对", c.Row))
		}
		if err = repo.AppendDrill(row.Event); err != nil {
			return PackResult{}, &PackWriteError{Row: c.Row, cause: err}
		}
		out.Added = append(out.Added, row.Event.ID)
	}
	// 只有实际新增的题目进入保护点。同一批次在两端按相同顺序导入时使用同一编号，重试跳过全部重复项时不建空批次。
	if len(out.Added) > 0 {
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte("practice.exercises.v1/batch/"+strings.Join(out.Added, "/"))).String()
		out.Batch = id
		batch := domain.DrillEvent{DrillCommand: domain.DrillCommand{ID: id, Action: "pack"}, PackItems: out.Added, Seq: 1, At: 1767225600}
		if err = repo.AppendDrill(batch); err != nil {
			return PackResult{}, err
		}
	}
	return out, nil
}
