// 宿主为需要超出日志保留周期的模块提供不可变基线。宿主认证对象与模块归属，只有业务所有者解释内容。
package syncer

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"

	wb "github.com/tp-life/workbench/syncer"
)

// datasetBaselineOwner 是同步开始前的协议端口。导出仅包含模块基线，合入必须由所有者在自己的事务中完成。
type datasetBaselineOwner interface {
	DatasetBaselinesV1(context.Context) ([][]byte, error)
	MergeDatasetBaselinesV1(context.Context, [][]byte) (bool, error)
	CheckRestoreBaselinesV1(context.Context, []wb.ChangeRecord, [][]byte) error
}

// datasetBaselineConflictReporter 是可选的错误分类端口。只允许所有者确认本机状态与远端清理不符，
// 不向宿主传递冲突正文、凭据或设备标识。旧适配器仍按原协议停止本轮同步。
type datasetBaselineConflictReporter interface {
	IsDatasetBaselineConflictV1(error) bool
}

const baselineRoot = "datasets/baselines/v1/"

var errDatasetBaseline = errors.New("无法核对设备删除基线，已停止本模块同步，请检查连接、客户端版本和离线修改")
var errDatasetBaselineConflict = errors.New("远端删除基线与本机状态冲突，本模块同步已停止，本机内容已保留。请先另存离线修改，再核对回收批次、待同步记录和本机关联")

// baselineMergeError 接收 owner（基线所有者）及 cause（合入失败原因），返回可显示的固定错误。
// 仅在已认证的基线交给所有者且事务未提交时调用。网络、存储和协议错误不能伪装成已保护的离线异议。
func baselineMergeError(owner datasetBaselineOwner, cause error) error {
	if reporter, ok := owner.(datasetBaselineConflictReporter); ok && reporter.IsDatasetBaselineConflictV1(cause) {
		return errDatasetBaselineConflict
	}
	return errDatasetBaseline
}

// baselineKey 接收 prefix（模块专属前缀）及 raw（不含凭据的规范消息），返回稳定对象键，无错误。
// 消息本身含随机操作标识。对象名不暴露任务或项目标识，独立事件之间没有共享索引的最后写入者竞争。
func baselineKey(prefix string, raw []byte) string {
	sum := sha256.Sum256(raw)
	return prefix + hex.EncodeToString(sum[:]) + ".enc"
}

// reconcileBaselines 接收 ctx（同步上下文）、be（当前对象后端）与 id（逻辑模块），返回通道或所有者故障。
// 只在普通拉取已列举日志、尚未交付快照时调用。顺序保证发送端先发布保护再上传墓碑，接收端先核实保护再读旧正文。
func (b *datasetBackend) reconcileBaselines(ctx context.Context, be wb.Backend, id string) error {
	e := b.engine
	e.mu.RLock()
	owner, ok := e.registered[id].(datasetBaselineOwner)
	e.mu.RUnlock()
	if !ok {
		return nil
	}
	status, err := e.Status(ctx, false)
	if err != nil {
		return errDatasetBaseline
	}
	if !status.Running {
		return nil
	}
	prefix := baselineRoot + id + "/"
	objects, err := be.List(ctx, prefix)
	if err != nil {
		return errDatasetBaseline
	}
	raws, err := owner.DatasetBaselinesV1(ctx)
	if err != nil {
		return err
	}
	if len(objects) == 0 && len(raws) == 0 {
		return nil
	}
	local := make(map[string][]byte, len(raws))
	for _, raw := range raws {
		if len(raw) == 0 || len(raw) > maxReceipt {
			return errDatasetBaseline
		}
		local[baselineKey(prefix, raw)] = raw
	}
	// 收敛轮次仅核对对象清单。内容寻址的键在本机均有独立副本时，无需再读取密钥或重复解封历史内容。
	if len(objects) == len(local) {
		matched := make(map[string]bool, len(objects))
		for _, obj := range objects {
			if _, ok := local[obj.Key]; ok && obj.Size > 0 && obj.Size <= maxReceipt {
				matched[obj.Key] = true
			}
		}
		if len(matched) == len(local) {
			return ctx.Err()
		}
	}
	// 手动同步在总开关关闭时仍可进入拉取。只有确实要交换删除基线时才需要加密通道，
	// 此时明确提示用户缺少的授权，不能跳过基线继续读旧快照，也不能替用户打开自动同步。
	if !status.Enabled {
		return errors.New("核对删除基线需要启用多端同步。本次已停止，请在同步设置中启用后重试")
	}
	// 通道还会重新核对模块授权与连接。运行中切换设置或认证失败均不可透传后端细节。
	channel, secret, err := e.ModuleBlobChannel(ctx, id)
	if err != nil || channel != b {
		return errDatasetBaseline
	}
	known, incoming, err := readBaselines(ctx, be, secret, prefix, objects, local)
	if err != nil {
		return err
	}
	// 先合入全部未知基线。存在离线冲突时不能继续发布或交付旧快照，也不能推进任何设备的游标。
	if len(incoming) > 0 {
		changed, err := owner.MergeDatasetBaselinesV1(ctx, incoming)
		if err != nil {
			return baselineMergeError(owner, err)
		}
		if changed {
			e.notify(wb.Notice{Kind: wb.NoticeModuleChanged, Module: id})
		}
	}
	for key, raw := range local {
		if known[key] {
			continue
		}
		sealed, err := wb.Seal(secret, key, raw)
		if err != nil || len(sealed) > maxReceipt {
			return errDatasetBaseline
		}
		if err = be.Put(ctx, key, sealed, "application/octet-stream"); err != nil {
			return errDatasetBaseline
		}
	}
	return ctx.Err()
}

// readBaselines 以 ctx（请求）、be（对象后端）、secret（密钥）、prefix（模块前缀）、objects（清单）及 local（已有内容）读取未知基线。
// 返回已列举的键、认证后的增量和错误。恢复预检传空本机索引，只读全部基线，不能为预览修改本机或云端。
func readBaselines(ctx context.Context, be wb.Backend, secret []byte, prefix string, objects []wb.ObjectInfo, local map[string][]byte) (map[string]bool, [][]byte, error) {
	known := map[string]bool{}
	var incoming [][]byte
	for _, obj := range objects {
		suffix, found := strings.CutPrefix(obj.Key, prefix)
		if !found || len(suffix) != 64+len(".enc") || !strings.HasSuffix(suffix, ".enc") || obj.Size > maxReceipt || known[obj.Key] {
			return nil, nil, errDatasetBaseline
		}
		known[obj.Key] = true
		// 已持有相同内容时不再下载，防止每轮同步都重新读取所有历史清理记录。
		if _, exists := local[obj.Key]; exists {
			continue
		}
		sealed, err := be.Get(ctx, obj.Key)
		if err != nil || len(sealed) > maxReceipt {
			return nil, nil, errDatasetBaseline
		}
		raw, err := wb.Open(secret, obj.Key, sealed)
		if err != nil || baselineKey(prefix, raw) != obj.Key {
			return nil, nil, errDatasetBaseline
		}
		incoming = append(incoming, raw)
	}
	return known, incoming, nil
}
