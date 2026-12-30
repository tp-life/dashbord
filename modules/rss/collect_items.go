// 阅读只通过已声明的公开能力与可选来源协作，能力不可用时保留本模块操作。
package rss

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"
)

var errCollectUnavailable = errors.New("收藏模块未启用")

// collectItem 接收上下文与编号字符串，返回学习媒体需要的元数据，来源停用或条目失效时返回错误。
func (m *Module) collectItem(ctx context.Context, id string) (*savedItem, error) {
	res, err := savedGetItemV1.Invoke(ctx, m.Broker, m.ID(), savedGetItemReq{ID: id})
	if broker.IsUnavailable(err) || errors.Is(err, module.ErrModuleDisabled) {
		return nil, errCollectUnavailable
	}
	if err != nil {
		return nil, err
	}
	if !res.Found || res.Item == nil {
		return nil, errors.New("收藏条目不存在")
	}
	return res.Item, nil
}

// collectLocalFile 接收上下文与文件摘要字符串，返回本机路径、是否存在与服务错误，路径不参与同步。
func (m *Module) collectLocalFile(ctx context.Context, sha string) (string, bool, error) {
	res, err := savedLocalFileV1.Invoke(ctx, m.Broker, m.ID(), savedLocalFileReq{SHA: sha})
	if err != nil {
		return "", false, errCollectUnavailable
	}
	return res.Path, res.Found, nil
}
