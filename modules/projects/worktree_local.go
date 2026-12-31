// 工作树本机适配器只检查进程工作目录并保存单个 TCP 端口。路径、进程和设备端口不进入同步与备份。
package projects

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// treeProcess 仅在服务端匹配工作目录，界面只显示命中的 PID，不收集参数或环境变量。
type treeProcess struct {
	pid int
	cwd string
}

// treeContains 接收 root、path（规范绝对目录），返回是否位于同一目录或其子树，无错误。按路径分段比较以免误判同名前缀。
func treeContains(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// treeProcesses 接收 ctx（限时请求），返回当前用户可核实的进程目录和探测是否成功。
// 每次清单只探测一次。读取期间退出的进程可以跳过，权限不足或不支持的平台不能当作空闲。
func treeProcesses(ctx context.Context) ([]treeProcess, bool) {
	var result []treeProcess
	uid := os.Geteuid()
	switch runtime.GOOS {
	case "linux":
		entries, err := os.ReadDir("/proc")
		if err != nil {
			return nil, false
		}
		known := true
		for _, entry := range entries {
			if ctx.Err() != nil {
				return nil, false
			}
			pid, err := strconv.Atoi(entry.Name())
			if err != nil {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				if !os.IsNotExist(err) {
					known = false
				}
				continue
			}
			if int(info.Sys().(*syscall.Stat_t).Uid) != uid {
				continue
			}
			cwd, err := os.Readlink(filepath.Join("/proc", entry.Name(), "cwd"))
			if err != nil {
				if !os.IsNotExist(err) {
					known = false
				}
				continue
			}
			result = append(result, treeProcess{pid, cwd})
		}
		return result, known
	case "darwin":
		// -F0 保留目录中的换行，-a 同时限制当前用户和 cwd，不读取其他打开文件。
		raw, err := exec.CommandContext(ctx, "lsof", "-nP", "-a", "-u", strconv.Itoa(uid), "-d", "cwd", "-F0pn").Output()
		if err != nil {
			return nil, false
		}
		pid := 0
		for _, field := range strings.Split(string(raw), "\x00") {
			field = strings.TrimLeft(field, "\n")
			if strings.HasPrefix(field, "p") {
				pid, _ = strconv.Atoi(field[1:])
			}
			if strings.HasPrefix(field, "n") {
				if pid <= 0 || !filepath.IsAbs(field[1:]) {
					return result, false
				}
				result = append(result, treeProcess{pid, field[1:]})
			}
		}
		return result, len(result) > 0
	default:
		return nil, false
	}
}

// 多个窗口和运行配置共用宿主进程。仅串行化本机短暂试绑，不在锁内读取 Git、查询数据库或等待服务就绪。
var treePortProbe sync.Mutex

// treePortFree 接收 port（设备端口，零表示不覆盖），返回本机当前是否可绑定，无异常。
// 短暂试绑后立即释放，只用来提前发现冲突。启动前必须重查，不能保证外部进程不会抢占。
func treePortFree(port int) bool {
	if port == 0 {
		return true
	}
	if port < 1024 || port > 65535 {
		return false
	}
	// 同时扫描同一端口时，后一个请求可能把前一个探针的监听误认成外部服务。
	// 将全部地址的试绑和关闭放在同一临界区内，每次仍重新检查，不缓存可用结论。
	treePortProbe.Lock()
	defer treePortProbe.Unlock()
	// 部分系统允许通配地址与已有的回环监听共存。分别试绑两个地址族的回环和通配地址，避免误报空闲。
	// 每次只保留一个监听器，防止试探之间互相占用。仅跳过本机缺少的地址族，权限或占用错误一律阻止启动。
	checked := false
	for _, address := range []struct{ network, host string }{
		{"tcp4", "127.0.0.1"}, {"tcp4", "0.0.0.0"}, {"tcp6", "::1"}, {"tcp6", "::"},
	} {
		listener, err := net.Listen(address.network, net.JoinHostPort(address.host, strconv.Itoa(port)))
		if err != nil {
			if errors.Is(err, syscall.EAFNOSUPPORT) || errors.Is(err, syscall.EADDRNOTAVAIL) {
				continue
			}
			return false
		}
		if listener.Close() != nil {
			return false
		}
		checked = true
	}
	return checked
}

const treePortFile = "dashbord-worktree-port"

// readTreePort 接收 meta（已校验的私有 Git 目录），返回设备端口或读取错误。拒绝符号链接和非普通文件，不解释任意环境文件。
func readTreePort(meta string) (int, error) {
	path := filepath.Join(meta, treePortFile)
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return 0, nil
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 5 {
		return 0, errors.New("工作树端口文件异常")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	port, err := strconv.Atoi(string(raw))
	if err != nil || port < 1024 || port > 65535 || strconv.Itoa(port) != string(raw) {
		return 0, errors.New("工作树端口配置无效")
	}
	return port, nil
}

// saveTreePort 接收 meta（工作树私有目录）和 port（已核对的端口），返回落盘错误。
// 公共仓库锁内先写权限为 0600 的临时文件再原子改名，避免读到半个端口。清空只删除本模块自己的文件。
func saveTreePort(meta string, port int) error {
	path := filepath.Join(meta, treePortFile)
	if port == 0 {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	if port < 1024 || port > 65535 {
		return errors.New("端口应为 1024 至 65535")
	}
	temp, err := os.CreateTemp(meta, treePortFile+".")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.WriteString(strconv.Itoa(port))
	closeErr := temp.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), path)
}
