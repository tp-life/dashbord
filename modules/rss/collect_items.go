package rss

import (
	"context"
	"errors"

	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/module"

	collectcontract "dashbord/modules/collect/contract"
)

var errCollectUnavailable = errors.New("收藏模块未启用")

// collectItem reads a collect item's metadata through collect.get_item.v1.
func (m *Module) collectItem(ctx context.Context, id string) (*collectcontract.Item, error) {
	res, err := collectcontract.GetItemV1.Invoke(ctx, m.Broker, m.ID(), collectcontract.GetItemReq{ID: id})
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

// collectLocalFile locates a collected file on this device through collect.local_file.v1.
func (m *Module) collectLocalFile(ctx context.Context, sha string) (string, bool, error) {
	res, err := collectcontract.LocalFileV1.Invoke(ctx, m.Broker, m.ID(), collectcontract.LocalFileReq{SHA: sha})
	if err != nil {
		return "", false, errCollectUnavailable
	}
	return res.Path, res.Found, nil
}
