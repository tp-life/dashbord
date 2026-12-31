//go:build linux || openbsd || dragonfly || solaris || aix

// 这些系统把状态变更时间记录在 Ctim 中。记录原始精度，避免整秒截断掩盖快速保存。
package projects

import "syscall"

// compareChangeTime 接收 st（*syscall.Stat_t，已核实的本机属性），返回状态变更的秒和纳秒，无额外系统调用或错误。
func compareChangeTime(st *syscall.Stat_t) [2]int64 {
	return [2]int64{int64(st.Ctim.Sec), int64(st.Ctim.Nsec)}
}
