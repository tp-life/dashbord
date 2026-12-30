// 内容库用例仅协调当前学习工作区的父项读取、考试限制、幂等与提交。用户可在任何设备从历史版本创建新的独立学习场次。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"reflect"
	"time"
)

// LibraryRepository 是内容库的本地端口，调用方用同一工作单元核对考试和父项，防止并发写入穿透检查。
type LibraryRepository interface {
	// LibraryRows 接收操作号，空串表示读取全部，返回记录或存储错误。
	LibraryRows(string) ([]domain.LibraryEvent, error)
	// AppendLibrary 接收已验证操作，返回持久化与同步登记错误。
	AppendLibrary(domain.LibraryEvent) error
	// DrillBoard 无参数，返回训练快照或读取错误，用于限制考试中的参考资料访问。
	DrillBoard() (domain.DrillBoard, error)
}

// SaveLibrary 接收事务仓储、用户命令与当前时刻，返回已保存事实或业务、读写错误。相同请求重试只返回原回执。
func SaveLibrary(repo LibraryRepository, in domain.LibraryInput, now time.Time) (domain.LibraryEvent, error) {
	var parent domain.LibraryEvent
	if in.ID == "" {
		return parent, errors.New("缺少操作编号")
	}
	if in.Parent != "" {
		rows, err := repo.LibraryRows(in.Parent)
		if err != nil {
			return parent, err
		}
		if len(rows) != 1 {
			return parent, errors.New("原版本或学习场次尚未同步")
		}
		parent = rows[0]
	}
	e, err := domain.NewLibraryEvent(in, parent, now.Unix())
	if err != nil {
		return e, err
	}
	prev, err := repo.LibraryRows(in.ID)
	if err != nil {
		return e, err
	}
	if len(prev) > 0 {
		e.At = prev[0].At
		if !reflect.DeepEqual(prev[0], e) {
			return e, errors.New("操作号已用于另一项内容，请刷新后核对")
		}
		return e, nil
	}
	b, err := repo.DrillBoard()
	if err != nil {
		return e, err
	}
	if err = b.CheckTopicAccess(now); err != nil {
		return e, errors.New("考试中或训练记录不完整，暂不能修改内容库")
	}
	return e, repo.AppendLibrary(e)
}
