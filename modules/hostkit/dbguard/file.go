// 包 dbguard 提供 SQLite 主库旁的协作式文件锁。锁文件只标识本机资源，
// 不保存操作内容或授权状态，不参与同步和备份。业务模块自行决定哪些操作需要独占。
package dbguard

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"time"
)

// Location 绑定单个仓储使用的连接池。仅首次写入解析主库路径，构造仓储和只读展示无需借用连接。
type Location struct {
	mu    sync.Mutex
	ready bool
	main  string
}

// File 由主库路径和调用方的固定资源名生成。无文件的内存库沿用调用方的进程内协调。
type File struct{ path string }

// ErrBusy 表示另一个持有者与本次操作不兼容。业务层据此保留原请求并提示重新核对。
var ErrBusy = errors.New("同一数据库的操作尚未结束")

// ErrUnavailable 不暴露本机路径。没有权限或文件系统不支持锁时必须停止写入，不能退回无保护执行。
var ErrUnavailable = errors.New("无法建立数据库写入保护，请检查数据目录和文件锁权限")

// Resolve 接收 ctx（操作上下文）、db（当前仓储的 SQLite 连接池）及 scope（固定资源名）。
// 返回对应锁文件或取消、目录及查询错误。必须在开启业务事务、取得操作名册互斥锁前调用。
func (l *Location) Resolve(ctx context.Context, db *sql.DB, scope string) (File, error) {
	if !filepath.IsLocal(scope) || filepath.Base(scope) != scope || scope == "." {
		return File{}, ErrUnavailable
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return File{}, err
	}
	if !l.ready {
		// 只读取当前连接自身的主库元信息。限制单连接池排队时间，查询失败不缓存，也不猜测工作目录。
		lookup, cancel := context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
		var path string
		if err := db.QueryRowContext(lookup, "SELECT coalesce(file, '') FROM pragma_database_list WHERE name = 'main'").Scan(&path); err != nil {
			if ctx.Err() != nil {
				return File{}, ctx.Err()
			}
			return File{}, ErrUnavailable
		}
		if path != "" {
			// 统一实际路径和符号链接入口。禁止另行打开并关闭数据库本身，以免干扰 SQLite 的进程级记录锁。
			canonical, err := filepath.EvalSymlinks(path)
			if err != nil || !filepath.IsAbs(canonical) {
				return File{}, ErrUnavailable
			}
			l.main = canonical
		}
		l.ready = true
	}
	if l.main == "" {
		return File{}, nil
	}
	return File{path: l.main + "." + scope + ".lock"}, nil
}

// Try 接收 exclusive（是否独占），返回无参幂等释放函数或占用、文件错误。绝不等待另一操作结束。
// 普通写入共享占用，独占操作必须排除全部共享持有者。持有期间无需占用 SQLite 连接或开启长事务。
func (f File) Try(exclusive bool) (func(), error) {
	if f.path == "" {
		return releaseMemory, nil
	}
	// 锁文件保留为空文件，不能在释放时删除。删除后新请求可能锁住另一个文件而越过原持有者。
	// 不跟随最后一段符号链接，不阻塞在误建的命名管道上，子进程执行外部程序时也不继承描述符。
	file, err := os.OpenFile(f.path, os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, ErrUnavailable
	}
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		_ = file.Close()
		return nil, ErrUnavailable
	}
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	if err := syscall.Flock(int(file.Fd()), mode|syscall.LOCK_NB); err != nil {
		_ = file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrBusy
		}
		return nil, ErrUnavailable
	}
	// 无参数与返回值。关闭最后一个描述符即释放锁，异常退出也由系统回收，不能按时间强行夺锁。
	return sync.OnceFunc(func() { _ = file.Close() }), nil
}

// releaseMemory 无参数、无返回值或错误。内存库没有文件资源可释放。
func releaseMemory() {}
