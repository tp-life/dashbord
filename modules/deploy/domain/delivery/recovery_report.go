// 发布故障与恢复结果分别记录。仅允许固定结论进入本机流水，不接受路径、命令、地址或外部错误正文。
package delivery

import "slices"

// RecoveryReport 保存发布失败时的阶段以及恢复过程中取得的独立证据。空字段表示没有该项证据。
// 手动回滚也记录指向、启动和探活，成功时不填失败阶段。任何一项都不代表数据库或共享目录已还原。
type RecoveryReport struct {
	Failure string `json:"failure,omitempty"`
	Files   string `json:"files,omitempty"`
	// 仅显式替换的普通文件参与逐项核验，目录可能已有业务写入，因此不推断其恢复状态。
	SharedFiles     string `json:"shared_files,omitempty"`
	SharedDirectory string `json:"shared_directory,omitempty"`
	Proxy           string `json:"proxy,omitempty"`
	Pointer         string `json:"pointer,omitempty"`
	Activation      string `json:"activation,omitempty"`
	Health          string `json:"health,omitempty"`
	Receipt         string `json:"receipt,omitempty"`
}

// Valid 无参数，返回是否仅含协议规定的状态，无异常。旧库无报告时由仓储省略整个字段。
// 启动命令成功不能推导服务健康，独立检查可能未配置、失败或中途取消。
func (r RecoveryReport) Valid() bool {
	return r != (RecoveryReport{}) &&
		slices.Contains([]string{"", "artifact", "probe", "build", "record", "connect", "verify", "transfer", "config", "hook", "switch", "activate", "health", "caddy"}, r.Failure) &&
		slices.Contains([]string{"", "restored", "unverified"}, r.Files) &&
		slices.Contains([]string{"", "restored", "unverified"}, r.SharedFiles) &&
		slices.Contains([]string{"", "unverified"}, r.SharedDirectory) &&
		slices.Contains([]string{"", "restored", "files_only", "reloaded", "unverified"}, r.Proxy) &&
		slices.Contains([]string{"", "no_previous", "mismatch", "unverified", "verified"}, r.Pointer) &&
		slices.Contains([]string{"", "completed", "unverified"}, r.Activation) &&
		slices.Contains([]string{"", "passed", "failed", "disabled", "unverified", "process_running", "process_stopped"}, r.Health) &&
		slices.Contains([]string{"", "confirmed", "unverified"}, r.Receipt)
}
