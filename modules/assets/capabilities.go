package assets

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/tp-life/dashbord/pkg/workbench/broker"
	"github.com/tp-life/dashbord/pkg/workbench/module"
)

// RegisterCapabilities publishes assets' read-only search and project collection capabilities
// (`assets.search.v1`, `assets.collections.v1`) onto CapabilityBroker without exposing OSS credentials.
func (m *Module) RegisterCapabilities(b *broker.Broker) {
	if b == nil {
		return
	}

	_ = b.Provide(
		"assets",
		module.CapabilitySpec{
			ID:              "assets.search.v1",
			Title:           "检索多媒体素材库",
			Description:     "按关键词、媒体类型（image / video / audio / file）、存储源、标签或素材集检索活跃素材及预览地址（绝不返回对象存储密钥）",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "检索多媒体素材元数据与预览链接",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				Query        string   `json:"q,omitempty"`
				Kind         string   `json:"kind,omitempty"`
				SourceID     string   `json:"source_id,omitempty"`
				Prefix       string   `json:"prefix,omitempty"`
				TagIDs       []string `json:"tag_ids,omitempty"`
				CollectionID string   `json:"collection_id,omitempty"`
				LicenseType  string   `json:"license,omitempty"`
				Favorite     bool     `json:"favorite,omitempty"`
				Sort         string   `json:"sort,omitempty"`
				Limit        int      `json:"limit,omitempty"`
				Offset       int      `json:"offset,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			limit := req.Limit
			if limit <= 0 {
				limit = 50
			}
			if limit > 200 {
				limit = 200
			}
			items, total, err := m.st.ListAssets(AssetQuery{
				Q:            strings.TrimSpace(req.Query),
				Kind:         strings.TrimSpace(req.Kind),
				SourceID:     strings.TrimSpace(req.SourceID),
				Prefix:       strings.TrimSpace(req.Prefix),
				TagIDs:       req.TagIDs,
				CollectionID: strings.TrimSpace(req.CollectionID),
				LicenseType:  strings.TrimSpace(req.LicenseType),
				Favorite:     req.Favorite,
				Trashed:      false,
				Sort:         strings.TrimSpace(req.Sort),
				Limit:        limit,
				Offset:       req.Offset,
			})
			if err != nil {
				return nil, err
			}
			return map[string]any{
				"items": m.decorateAssets(items),
				"total": total,
			}, nil
		},
	)

	_ = b.Provide(
		"assets",
		module.CapabilitySpec{
			ID:              "assets.collections.v1",
			Title:           "查询素材集与项目关联包",
			Description:     "读取全部素材集或指定项目（project_id）绑定的多媒体素材包列表",
			Effect:          "read",
			Visibility:      "public",
			PermissionLabel: "读取素材集与项目素材包目录",
		},
		func(_ context.Context, _ broker.Caller, raw json.RawMessage) (any, error) {
			var req struct {
				ProjectID string `json:"project_id,omitempty"`
			}
			if len(raw) > 0 {
				if err := json.Unmarshal(raw, &req); err != nil {
					return nil, err
				}
			}
			var (
				list []AssetCollection
				err  error
			)
			if pid := strings.TrimSpace(req.ProjectID); pid != "" {
				list, err = m.st.ListAssetCollectionsByProject(pid)
			} else {
				list, err = m.st.ListAssetCollections()
			}
			if err != nil {
				return nil, err
			}
			return map[string]any{"collections": list}, nil
		},
	)
}
