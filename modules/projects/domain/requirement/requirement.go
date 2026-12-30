// 需求领域包定义项目需求及任务关联。需求是否验收由用户记录，不随关联任务状态自动改变。
package requirement

import (
	"errors"
	"strings"
	"unicode/utf8"

	"dashbord/modules/projects/domain/relation"
)

// Content 是需求正文。方案可以记录资料引用，按普通文本处理，不自动读取本机文件或远程地址。
type Content struct {
	Title      string `json:"title"`
	Background string `json:"background"`
	Proposal   string `json:"proposal"`
	Criteria   string `json:"criteria"`
	Conclusion string `json:"conclusion"`
}

// Validate 无参数，返回标题缺失或文本过长错误。结论允许留空，不能将所有任务完成解释为已经验收。
func (c Content) Validate() error {
	if c.Title == "" || strings.TrimSpace(c.Title) != c.Title || utf8.RuneCountInString(c.Title) > 300 {
		return errors.New("请填写不超过 300 个字符的需求标题")
	}
	for _, field := range []string{c.Background, c.Proposal, c.Criteria, c.Conclusion} {
		if utf8.RuneCountInString(field) > 20000 {
			return errors.New("需求的每项说明不能超过 20000 个字符")
		}
	}
	return nil
}

// Links 是需求到任务的有向关联，沿用原有奇偶版本和便携格式。
type Links = relation.Links
