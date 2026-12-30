// 整桶清单仅供配额统计、连接探测与历史清理使用。统计每个物理对象，但只向内核清理器暴露可写集合。
package syncer

import (
	"maps"
	"strings"

	wb "github.com/tp-life/workbench/syncer"
)

// datasetInventory 接收 items（[]wb.ObjectInfo，完整物理清单），返回只供清理与统计的逻辑视图，无外部错误。
// 旧快照不能证明新版日志已被覆盖，旧备份也不能挤占新版保留名额。只读对象保留原模块或设备分组，
// 在路径中加入清理器不识别的层级。此处只转换内存中的清单，不移动、不改写远端文件。
func (b *datasetBackend) datasetInventory(items []wb.ObjectInfo) []wb.ObjectInfo {
	// 只在复制注册表时持读锁，遍历远端清单时不阻塞其他模块注册或读取。
	isolated := b.frozenArchives
	if isolated == nil {
		b.engine.mu.RLock()
		isolated = maps.Clone(b.engine.archives)
		b.engine.mu.RUnlock()
	}
	// 清理不能调用解密或依赖网络比对。发现重复位置或损坏路径时，保留该模块全部日志和时间点，
	// 即使普通拉取后来证明两份密文相同，也不允许清理自动消除潜在冲突的证据。
	protected := map[string]bool{}
	seen := map[logPosition]bool{}
	for _, obj := range items {
		key := strings.TrimPrefix(obj.Key, datasetRoot)
		pos, isLog, err := parseLogPosition(key)
		if !isLog || isolated[pos.module] == nil {
			continue
		}
		if err != nil || seen[pos] {
			protected[pos.module] = true
		}
		seen[pos] = true
	}
	out := make([]wb.ObjectInfo, 0, len(items))
	for _, obj := range items {
		logical, modern := strings.CutPrefix(obj.Key, datasetRoot)
		parts := strings.SplitN(logical, "/", 3)
		if len(parts) == 3 {
			mod := parts[1]
			moduleScope := parts[0] == "sync" && isolated[mod] != nil
			backupScope := parts[0] == "backups" && len(isolated) > 0
			if moduleScope || backupScope {
				if !modern || (moduleScope && protected[mod]) {
					// 保留物理键作为后缀，确保同名的两份文件在清理器重新汇总占用量时不会互相覆盖。
					obj.Key = parts[0] + "/" + mod + "/.readonly/" + obj.Key
				} else {
					obj.Key = logical
				}
			}
		}
		out = append(out, obj)
	}
	sortDatasetObjects(out)
	return out
}
