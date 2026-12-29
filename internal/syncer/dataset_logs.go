// 设备日志的唯一身份是模块、设备和序号。新旧目录共用一个游标，不能按目录优先级覆盖同一位置的不同修改。
package syncer

import (
	"bytes"
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"

	wb "github.com/tp-life/workbench/syncer"
)

// 错误只说明处理范围，不能把私有对象路径、设备名或后端响应带到恢复界面。
var (
	errLogCollision = errors.New("同一设备序号存在不同的同步日志，已暂停该模块。请保留两份日志并核对是否有多台设备使用同一身份")
	errLogFormat    = errors.New("同步日志的设备标识或序号无效，已暂停该模块")
	errLogRead      = errors.New("无法核对同序号同步日志，请检查连接后重试")
)

// logPosition 对应内核的一个游标位置。历史文件名可能没有补齐八位，比较时使用数字而非文件名。
type logPosition struct {
	module string
	device string
	seq    int64
}

// parseLogPosition 接收 key（string，逻辑对象路径），返回日志位置、是否处于日志目录和格式错误。
// 只有明确属于增量目录的密文才按日志解析，不能把快照、归档原件或对象目录占位符当作日志。
func parseLogPosition(key string) (logPosition, bool, error) {
	rest, ok := strings.CutPrefix(key, "sync/")
	module, tail, found := strings.Cut(rest, "/")
	tail, logs := strings.CutPrefix(tail, "logs/")
	if !ok || !found || !logs || !strings.HasSuffix(tail, ".enc") {
		return logPosition{}, false, nil
	}
	device, file, ok := strings.Cut(tail, "/")
	digits := strings.TrimSuffix(file, ".enc")
	seq, err := strconv.ParseInt(digits, 10, 64)
	if !ok || !validPeerID(module) || !validPeerID(device) || err != nil || seq <= 0 || strings.HasPrefix(digits, "+") {
		return logPosition{module: module}, true, errLogFormat
	}
	return logPosition{module, device, seq}, true, nil
}

// equalLogCopies 接收 ctx（context.Context）、be（wb.Backend）以及 a、b（物理对象元数据）。
// 仅当同名密文逐字节一致才承认是副本。逻辑路径参与对象认证，不同文件名不能互换。
// 仅碰到重复位置才下载原件。读取失败返回核对错误，绝不依据大小、上传时间或列举次序猜测新旧。
func equalLogCopies(ctx context.Context, be wb.Backend, a, b wb.ObjectInfo) error {
	if a.Key == b.Key {
		return nil
	}
	if a.Size != b.Size || strings.TrimPrefix(a.Key, datasetRoot) != strings.TrimPrefix(b.Key, datasetRoot) {
		return errLogCollision
	}
	left, err := be.Get(ctx, a.Key)
	if err != nil {
		return errLogRead
	}
	right, err := be.Get(ctx, b.Key)
	if err != nil {
		return errLogRead
	}
	if len(left) == 0 || !bytes.Equal(left, right) {
		return errLogCollision
	}
	return nil
}

// mergeDatasetObjects 接收 ctx（context.Context）、be（原始后端）、items（物理对象清单）和 scoped（是否属于隔离通道）。
// 返回按逻辑路径排序的清单或冲突错误。先核对所有增量位置，再允许调用者处理删除基线、快照和游标。
func mergeDatasetObjects(ctx context.Context, be wb.Backend, items []wb.ObjectInfo, scoped bool) ([]wb.ObjectInfo, error) {
	positions := map[logPosition]wb.ObjectInfo{}
	rows := make(map[string]wb.ObjectInfo, len(items))
	for _, item := range items {
		logical, newer := strings.CutPrefix(item.Key, datasetRoot)
		if scoped {
			pos, isLog, err := parseLogPosition(logical)
			if err != nil {
				return nil, err
			}
			if isLog {
				if prior, exists := positions[pos]; exists {
					if err := equalLogCopies(ctx, be, prior, item); err != nil {
						return nil, err
					}
				}
				positions[pos] = item
			}
		}
		// 快照和整机备份仍按同一时间点优先展示新版，日志只有经过上面的核对才能合并。
		if _, exists := rows[logical]; !exists || newer {
			item.Key = logical
			rows[logical] = item
		}
	}
	out := make([]wb.ObjectInfo, 0, len(rows))
	for _, item := range rows {
		out = append(out, item)
	}
	sortDatasetObjects(out)
	return out, nil
}

// sortDatasetObjects 接收 items（[]wb.ObjectInfo），原地按键排序，无返回值和错误。后端不保证不同分页的返回顺序。
func sortDatasetObjects(items []wb.ObjectInfo) {
	// 比较 i、j（int，列表位置），返回前者是否应排在前面，无错误。
	sort.Slice(items, func(i, j int) bool { return items[i].Key < items[j].Key })
}

// checkLogWrite 接收 ctx（context.Context）、be（物理后端）、key、target（旧和新路径）及 body（待上传密文）。
// 返回本次写入是否已经完成和核对错误。只有明确不存在才允许新建，避免覆盖另一个进程刚发布的批次。
// 预检后由 publishLog 进行条件创建，保护同一个物理键。跨目录并发写入还要在下次列举时复核。
func checkLogWrite(ctx context.Context, be wb.Backend, key, target string, body []byte) (bool, error) {
	for _, path := range []string{key, target} {
		info, err := be.Head(ctx, path)
		if errors.Is(err, wb.ErrNotFound) {
			continue
		}
		if err != nil {
			return false, errLogRead
		}
		if info.Size != int64(len(body)) {
			return false, errLogCollision
		}
		current, err := be.Get(ctx, path)
		if err != nil {
			return false, errLogRead
		}
		if !bytes.Equal(current, body) {
			return false, errLogCollision
		}
		if path == target {
			return true, nil
		}
	}
	return false, nil
}
