//go:build darwin || freebsd || netbsd

// 这些系统的文件状态变更时间使用 Ctimespec，不能用创建时间替代后续写入的标记。
package projects

import "syscall"

// compareChangeTime 接收 st（*syscall.Stat_t，已核实的本机属性），返回状态变更的秒和纳秒，无额外系统调用或错误。
func compareChangeTime(st *syscall.Stat_t) [2]int64 {
	return [2]int64{int64(st.Ctimespec.Sec), int64(st.Ctimespec.Nsec)}
}
