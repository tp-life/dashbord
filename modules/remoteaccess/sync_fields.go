// 同步适配层只借用内核已有字段时钟，不新增业务表。仅登记便携非敏感字段的摘要，
// 密码、密钥、敏感模板、信任记录和本地运行态即使关闭凭据同步也不会出现在元数据中。
package remoteaccess

import (
	"context"
	"encoding/json"

	wbstore "github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
)

// mergeKeys 按实体类型 kind（string）返回可独立编辑的公开字段名切片。
// 只采用白名单，未知实体返回空且不产生错误，避免新增凭据意外进入摘要。
func mergeKeys(kind string) []string {
	switch kind {
	case EntityDevice:
		return []string{"alias", "favorite", "sort_order", "notes", "subnet_cidr", "os_hint"}
	case EntityGroup:
		return []string{"name", "sort_order"}
	case EntityCommand:
		return []string{"name", "group_name", "description", "favorite", "sort_order"}
	case EntityProfile:
		return []string{"name", "open_mode", "use_tmux", "tmux_session_name", "read_only"}
	}
	return nil
}

// fieldHashes 对规范化载荷 raw（JSON）中 kind（string）允许的字段分别计算摘要。
// 返回字段到摘要的映射，省略的零值也保留位置。无效载荷返回空映射，由实体解码器处理错误。
func fieldHashes(kind string, raw json.RawMessage) map[string]string {
	var values map[string]json.RawMessage
	out := map[string]string{}
	if json.Unmarshal(raw, &values) != nil {
		return out
	}
	for _, k := range mergeKeys(kind) {
		h, _ := syncer.CanonicalHash(values[k])
		out[k] = h
	}
	return out
}

// stampFields 为待导出记录 rec（*syncer.ChangeRecord）补齐字段基线。
// 返回只读账本查询错误。此处不写数据库，不持有跨表锁，推送成功后由内核统一更新账本。
func (a *SyncAdapter) stampFields(rec *syncer.ChangeRecord) error {
	if rec == nil || len(mergeKeys(rec.EntityType)) == 0 {
		return nil
	}
	prev, err := a.st.wb.GetSyncState(SyncModRemoteAccess, rec.EntityType, rec.EntityID)
	if err != nil {
		return err
	}
	rec.FieldHLCs = map[string]string{}
	for k, h := range fieldHashes(rec.EntityType, rec.Payload) {
		rec.FieldHLCs["h:"+k] = h
		// 空时钟表示该字段跟随此次推送的实体时钟，未改变的字段保留旧版本。
		if prev != nil && prev.FieldHLCs["h:"+k] == h {
			rec.FieldHLCs[k] = firstNonEmpty(prev.FieldHLCs[k], prev.BaseHLC)
		}
	}
	return nil
}

// ExportEntity 为增量导出读取记录并附加与全量导出相同的标记。
// 参数 ctx 为上下文，kind、id 为字符串标识，opts 为导出选项。返回记录或空，读取失败返回错误。
func (a *SyncAdapter) ExportEntity(ctx context.Context, kind, id string, opts syncer.ExportOpts) (*syncer.ChangeRecord, error) {
	rec, err := a.exportPayload(ctx, kind, id, opts)
	if err != nil {
		return nil, err
	}
	return rec, a.stampFields(rec)
}

// mergeFields 只在一次冲突处理期间持有双方字段版本，避免不同设备或并发请求共享裁决状态。
type mergeFields struct {
	base                  *wbstore.SyncState
	rec                   syncer.ChangeRecord
	local, remote, clocks map[string]string
	localHLC              string
	conflict              bool
}

// newMergeFields 根据基线 base、远端记录 rec、本地 JSON 载荷 raw 与字符串时钟 hlc 初始化比较器。
// 返回当前实体专用的比较器，无外部写入及错误。
func newMergeFields(base *wbstore.SyncState, rec syncer.ChangeRecord, raw json.RawMessage, hlc string) *mergeFields {
	f := &mergeFields{base: base, rec: rec, local: fieldHashes(rec.EntityType, raw), remote: fieldHashes(rec.EntityType, rec.Payload), localHLC: hlc, clocks: map[string]string{}}
	for _, k := range mergeKeys(rec.EntityType) {
		f.choose(k)
	}
	return f
}

// choose 对比字段 k（string）相对于共同基线的变化。返回是否采用远端及获胜版本，无错误。
// 基线相同时仅一端修改就直接保留，多端修改再以各自字段时钟稳定裁决，兼容旧记录没有字段摘要的情况。
func (f *mergeFields) choose(k string) (bool, string) {
	l, r := f.localHLC, firstNonEmpty(f.rec.FieldHLCs[k], f.rec.HLC)
	lh, rh := f.local[k], f.remote[k]
	baseline := ""
	if f.base != nil {
		baseline = f.base.FieldHLCs["h:"+k]
		if baseline != "" && baseline == lh {
			l = firstNonEmpty(f.base.FieldHLCs[k], f.base.BaseHLC)
		}
	}
	useRemote := syncer.CompareHLC(r, l) >= 0
	if lh != rh && baseline != "" && f.base != nil && f.rec.BaseHLC == f.base.BaseHLC {
		switch {
		case baseline == lh:
			useRemote = true
		case baseline == rh:
			useRemote = false
		default:
			f.conflict = true
		}
	}
	if useRemote {
		l, lh = r, rh
	}
	f.clocks[k] = l
	f.clocks["h:"+k] = lh
	return useRemote, l
}

// ApplyRemote 应用远端记录并保留正确的推送基线。ctx 为上下文，rec 为同步记录，base 为本地账本，opts 控制凭据。
// 返回内核合并结果和仓储错误。待推送合并结果必须与远端摘要比较，否则内核会误判为已上传并清除脏标记。
func (a *SyncAdapter) ApplyRemote(ctx context.Context, rec syncer.ChangeRecord, base *wbstore.SyncState, opts syncer.ApplyOpts) (syncer.ApplyResult, error) {
	result, err := a.applyRecord(ctx, rec, base, opts)
	if err == nil && result.NeedsPush {
		result.NewHash = rec.Hash
	}
	return result, err
}
