// 语境取词与练习的写入用例。调用方在同一事务中提供仓储，避免归档和新作答之间出现检查窗口。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
)

// LanguageRepository 定义语境生词本所需的读取与追加端口，远端乱序合入由同步适配器独立处理。
type LanguageRepository interface {
	// LanguageRows 接收根编号及操作号，空串表示不过滤，返回已有记录或读取错误。
	LanguageRows(root, id string) ([]domain.LanguageEntry, error)
	// AppendLanguage 接收已核对的本地记录，返回追加或登记出站错误。
	AppendLanguage(domain.LanguageEntry) error
}

// SaveLanguage 接收事务仓储、本人提交的记录和服务器秒数，返回实际保存记录或校验错误。
// 重试不刷新时间戳。已归档的词条仍可回看和接收此前的离线记录，不再接受本地新增作答。
func SaveLanguage(repo LanguageRepository, e domain.LanguageEntry, now int64) (domain.LanguageEntry, error) {
	e.At = now
	if err := e.Validate(); err != nil {
		return e, err
	}
	prior, err := repo.LanguageRows("", e.ID)
	if err != nil {
		return e, err
	}
	if len(prior) > 0 {
		e.At = prior[0].At
		if e != prior[0] {
			return e, errors.New("本次保存编号已用于其他内容")
		}
		return e, nil
	}
	if e.ID != e.Root {
		rows, err := repo.LanguageRows(e.Root, "")
		if err != nil {
			return e, err
		}
		var origin domain.LanguageEntry
		for _, row := range rows {
			if row.Kind == "archive" {
				return e, errors.New("词条已经归档，请刷新生词本")
			}
			if row.Kind == "word" {
				origin = row
			}
		}
		if err := e.CheckOrigin(origin); err != nil {
			return e, err
		}
	}
	return e, repo.AppendLanguage(e)
}
