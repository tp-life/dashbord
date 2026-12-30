// 独立进程使用同一临时文件验证操作系统的协作锁，无需启动服务、访问真实数据库或等待定时器。
package dbguard

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// TestFileAcrossProcesses 接收 t（*testing.T），无返回值。共享操作互相阻塞、独占越过共享或关闭后仍占用时失败。
func TestFileAcrossProcesses(t *testing.T) {
	const childFile = "DASHBORD_TEST_GUARD_PATH"
	if path := os.Getenv(childFile); path != "" {
		file := File{path: path}
		shared, err := file.Try(false)
		if err != nil {
			t.Fatal("不同进程不能共享写入占用", err)
		}
		shared()
		if release, err := file.Try(true); !errors.Is(err, ErrBusy) {
			if release != nil {
				release()
			}
			t.Fatal("另一进程仍有写入时取得独占", err)
		}
		return
	}
	file := File{path: filepath.Join(t.TempDir(), "data.lock")}
	shared, err := file.Try(false)
	if err != nil {
		t.Fatal(err)
	}
	defer shared()
	// 以进程退出作为完成信号。超时只用于终止失控的子进程，不能按时间推断是否取得锁。
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestFileAcrossProcesses$")
	child.Env = append(os.Environ(), childFile+"="+file.path)
	if output, err := child.CombinedOutput(); err != nil {
		t.Fatalf("子进程协调失败 %v %s", err, output)
	}
	shared()
	exclusive, err := file.Try(true)
	if err != nil {
		t.Fatal("归还共享锁后无法独占", err)
	}
	defer exclusive()
	shared()
	if release, err := file.Try(false); !errors.Is(err, ErrBusy) {
		if release != nil {
			release()
		}
		t.Fatal("重复关闭旧句柄影响了新持有者", err)
	}
}
