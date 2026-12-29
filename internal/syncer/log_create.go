// 增量日志是只追加对象。普通快照和可更新的设备回执继续使用原有写入接口，不能据此放宽日志的创建条件。
package syncer

import (
	"bytes"
	"context"
	"errors"
	"sync"

	wb "github.com/tp-life/workbench/syncer"
)

// logCreator 是版本化通道的条件创建端口。key 是带数据集前缀的物理键，body 是已经封装的密文。
// 只有新建成功或确定目标与本次密文逐字节相同才返回 nil，不能将普通覆盖写入实现为此接口。
type logCreator interface {
	CreateLog(ctx context.Context, key string, body []byte, mime string) error
}

var (
	errConditionalLog = errors.New("对象存储未能保证增量日志只写一次，已停止上传。请核对存储服务对 If-None-Match 条件创建的支持")
	errLogUpload      = errors.New("无法确认增量日志是否上传成功，已保留本机待同步修改，请检查连接和对象存储权限")
	// 内存后端不跨进程，所有设备实例共用这一把锁。只在内存对象操作期间持有，不能用进程锁保护网络存储。
	memoryLogMu sync.Mutex
)

// publishLog 接收 ctx（context.Context）、be（物理后端）、key、target（逻辑键和版本化键）、
// body（加密字节）与 mime（内容类型），返回预检或创建错误。任何失败都要在内核清理出站前返回。
func publishLog(ctx context.Context, be wb.Backend, key, target string, body []byte, mime string) error {
	_, memory := be.(*wb.MemoryBackend)
	if memory {
		memoryLogMu.Lock()
		defer memoryLogMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// 预检负责识别旧目录占位和已经成功的重放。实际发布仍由存储端裁决并发创建。
	if done, err := checkLogWrite(ctx, be, key, target, body); err != nil || done {
		return err
	}
	if memory {
		return be.Put(ctx, target, body, mime)
	}
	creator, ok := be.(logCreator)
	if !ok {
		return errConditionalLog
	}
	return creator.CreateLog(ctx, target, body, mime)
}

// confirmLog 接收 ctx（context.Context）、be（真实对象后端）、key（物理路径）与 body（本次密文）。
// 返回已存在且相同、尚未出现或核对失败。不能仅凭对象大小认定响应丢失前的写入成功。
func confirmLog(ctx context.Context, be wb.Backend, key string, body []byte) (bool, error) {
	current, err := be.Get(ctx, key)
	if errors.Is(err, wb.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, errLogRead
	}
	if !bytes.Equal(current, body) {
		return false, errLogCollision
	}
	return true, nil
}
