// 复习疑问是独立于评分和重练的学习事实，不提供成绩、独立完成证据或排期输入。
package domain

import (
	"encoding/hex"
	"errors"
	"strings"
)

// ReviewDoubt 用原卡、挖空与版本标定一次疑问。只记录原因类别，不复制题面、答案或来源内容。
type ReviewDoubt struct {
	ID      string `json:"id"`
	Card    string `json:"card_id"`
	Cloze   int    `json:"cloze"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
	Order   int64  `json:"order"`
	Solved  bool   `json:"solved"`
}

// Validate 无参数，返回标识、版本摘要、毫秒时间或原因不合法的错误，避免把任意文本当作可同步的疑问类型。
func (d ReviewDoubt) Validate() error {
	if d.ID == "" || d.Card == "" || d.Cloze < 0 || d.Order <= 0 || d.Order > 8640000000000000 || len(d.Version) != 64 || strings.ToLower(d.Version) != d.Version {
		return errors.New("疑问的原卡、版本或时间无效")
	}
	if _, err := hex.DecodeString(d.Version); err != nil {
		return errors.New("疑问的卡面版本无效")
	}
	switch d.Reason {
	case "explain", "answer", "source":
		return nil
	}
	return errors.New("请选择疑问原因")
}

// Merge 接收同号记录 other（ReviewDoubt），返回合并结果或身份冲突。解决只前进，迟到标记不能重开疑问，新疑问使用新编号。
func (d ReviewDoubt) Merge(other ReviewDoubt) (ReviewDoubt, error) {
	solved := d.Solved || other.Solved
	d.Solved, other.Solved = solved, solved
	if d != other {
		return ReviewDoubt{}, errors.New("同号疑问的内容不一致")
	}
	return d, d.Validate()
}
