// 本机服务独立解析受托进程请求，不持有调用方仓储。命令、凭据和绝对路径仅在本机传递，
// 进程规格及其日志沿用设备本地存储，不加入跨端同步和模块快照。
package localsvc

const deploymentProcessV1 = "local.deployment_process.v1"

// EnvVar 保存进程环境键值，仍使用本机服务原有的加密字段格式。
type EnvVar struct {
	Key   string `json:"key"`
	Value string `json:"value"`
}

// deploymentRequest 只描述一次进程操作，服务标识由本机服务生成。
type deploymentRequest struct {
	Op          string   `json:"op"`
	ProjectID   string   `json:"project_id"`
	ServiceID   string   `json:"service_id"`
	Name        string   `json:"name"`
	Command     string   `json:"command"`
	Cwd         string   `json:"cwd"`
	AutoStart   bool     `json:"auto_start"`
	EnvVars     []EnvVar `json:"env_vars"`
	ConfigPaths []string `json:"config_paths"`
	LogPath     string   `json:"log_path"`
	Notes       string   `json:"notes"`
	Follow      bool     `json:"follow"`
	Lines       int      `json:"lines"`
}

// deploymentReply 不回传进程环境、命令或日志路径，避免敏感字段进入调用方历史。
type deploymentReply struct {
	ID      string `json:"service_id"`
	Status  string `json:"status,omitempty"`
	Message string `json:"message,omitempty"`
}
