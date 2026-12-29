// Package application 编排账本预览、提交与冲突选择。业务判断由领域重建负责，持久化只接收验证通过的批次。
package application

import (
	"context"
	"dashbord/modules/portfolio/domain"
	"errors"
	"fmt"
	"github.com/google/uuid"
	"slices"
	"strings"
	"time"
)

// Repository 是账本持久化端口，快照读取和带版本条件的追加由适配器实现。
type Repository interface {
	Read(context.Context) (domain.Journal, int64, error)
	Append(context.Context, domain.Batch, int64) error
}

// Service 持有当前用户的受保护账本端口，不持有行情、模型或消息发送权限。
type Service struct{ Repo Repository }

// Command 输入版本来自最后一次确认的页面，不允许用新版本自动重试旧指令。
type Command struct {
	Revision int64
	Branch   string
	Batch    domain.Batch
	Resolve  bool
	Preview  bool
}

// View 仅发送至资产页面。出现分支时默认只提供两端批次，明确选择后才能预览计算结果。
type View struct {
	Revision   int64
	Branches   []domain.Batch
	Ledger     *domain.Ledger
	Projection *domain.Projection
	Duplicate  bool
	Pending    bool
}

// validate 输入版本图和目标头，返回可重建的有效流水与投影，失败拒绝提交。
func validate(j domain.Journal, id string) (*domain.Ledger, *domain.Projection, error) {
	l, err := j.Project(id)
	if err != nil {
		return nil, nil, err
	}
	p, err := l.Replay("")
	if err != nil {
		return nil, nil, err
	}
	p.ApplyMarks(l)
	return &l, &p, nil
}

// Run 输入请求上下文、可选命令和本机操作者标识，返回当前或预览视图。并发写入、缺失版本、无效分录均返回错误。
func (s Service) Run(ctx context.Context, cmd *Command, actor string) (View, error) {
	j, ver, err := s.Repo.Read(ctx)
	v := View{Revision: ver}
	if err != nil {
		return v, err
	}
	if err = j.CheckGraph(); err != nil {
		return v, err
	}
	heads := j.Heads()
	head := ""
	if len(heads) == 1 {
		head = heads[0]
	}
	if len(heads) > 1 {
		for _, id := range heads {
			v.Branches = append(v.Branches, j[id])
		}
		if cmd == nil {
			return v, nil
		}
		if !slices.Contains(heads, cmd.Branch) || !cmd.Resolve {
			return v, errors.New("存在并行修改，请先核对分支再选择保留版本")
		}
		head = cmd.Branch
	}
	if cmd == nil {
		v.Ledger, v.Projection, err = validate(j, head)
		return v, err
	}
	if cmd.Revision != ver {
		return v, errors.New("账本已更新，请重新预览")
	}
	b := cmd.Batch
	b.Parents = nil
	if head != "" {
		b.Parents = []string{head}
	}
	if cmd.Resolve {
		if len(heads) < 2 || strings.TrimSpace(b.Reason) == "" {
			return v, errors.New("请选择冲突版本并填写原因")
		}
		b = domain.Batch{Parents: b.Parents, Reason: b.Reason}
		for _, id := range heads {
			if id != head {
				b.Parents = append(b.Parents, id)
			}
		}
	} else if b.Account == nil && b.Point == nil && len(b.Entries) == 0 && len(b.Reverse) == 0 && b.Method == "" {
		return v, errors.New("空批次不能提交")
	}
	if b.File != "" {
		l, e := j.Project(head)
		if e != nil {
			return v, e
		}
		for _, x := range l.History {
			if x.File == b.File {
				v.Duplicate = true
				v.Ledger, v.Projection, err = validate(j, head)
				return v, err
			}
		}
	}
	b.Actor = actor
	b.At = time.Now().UTC()
	b.ID = uuid.NewString()
	if b.Account != nil && b.Account.ID == "" {
		b.Account.ID = uuid.NewString()
	}
	for i := range b.Entries {
		b.Entries[i].ID = fmt.Sprintf("%s:%d", b.ID, i+1)
	}
	j[b.ID] = b
	v.Ledger, v.Projection, err = validate(j, b.ID)
	if err != nil || cmd.Preview {
		return v, err
	}
	if err = s.Repo.Append(ctx, b, ver); err != nil {
		return View{}, err
	}
	v.Branches = nil
	v.Revision++
	return v, nil
}
