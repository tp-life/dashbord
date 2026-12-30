// 专业扩展按发行环境回退。配置由本机进程启动时读取，属于运行环境限制，不是用户偏好。
// 既不写入业务库，也不进入同步或备份。其他设备的修订、恢复和只读历史不依赖本机是否开放新训练。
package practice

import (
	"net/http"
	"strings"

	"dashbord/modules/practice/domain"
)

// rollout 按入口号保存关闭项。构造后只读，多个请求共用，不需要数据库锁或额外并发控制。
type rollout map[string]bool

// disabledExtensions 接收启动配置 raw（逗号分隔的字符串），返回本进程停用的扩展集合。
// 空白或不支持的名称不向前端暴露，避免把配置内容当作任意路由。旧题单、文字面试及通用训练始终独立可用。
func disabledExtensions(raw string) rollout {
	disabled := rollout{}
	for _, field := range strings.Split(raw, ",") {
		name := strings.ToLower(strings.TrimSpace(field))
		switch name {
		case "algorithm", "lab", "research", "job", "architecture", "english", "workshop", "subjects", "share":
			disabled[name] = true
		default:
			// 语言粒度仅关闭运行器，允许在缺少对应工具链时继续编辑、保存和恢复代码。
			if language, ok := strings.CutPrefix(name, "lab."); ok && domain.LabEntry(language) != "" {
				disabled[name] = true
			}
		}
	}
	return disabled
}

// reject 接收响应器 w 与扩展名 name（string）。停用时写入明确的冲突提示并返回 true，否则返回 false。
// 使用 409 表示当前发行环境不支持提交，避免客户端将其当成账号失效而清空尚未提交的草稿。
func (d rollout) reject(w http.ResponseWriter, name string) bool {
	if !d[name] {
		return false
	}
	writeJSON(w, http.StatusConflict, map[string]string{"code": "practice_extension_disabled", "error": "本机已停用这项扩展，请保留草稿。历史记录仍可读取。"})
	return true
}

// guard 接收扩展名 name（string）与已注册的处理器 next，返回仅在开放时执行操作的 HTTP 处理器，无额外错误。
// 在路由注册处区分只读与写入，不能只隐藏菜单，否则旧客户端和书签仍可调用已停用的训练入口。
func (d rollout) guard(name string, next http.HandlerFunc) http.HandlerFunc {
	// 请求回调接收响应器与原始请求，无返回值。业务错误继续由原处理器报告。
	return func(w http.ResponseWriter, r *http.Request) {
		if !d.reject(w, name) {
			next(w, r)
		}
	}
}

// allowTool 接收语言号 language（string），返回是否允许在该机探测对应运行器，无错误。
// 项目实战只依赖 Go。停用自由实验时不影响已单独开放的实战，也不探测无关镜像。
func (d rollout) allowTool(language string) bool {
	return !d["lab."+language] && (!d["lab"] || language == "go" && !d["workshop"])
}
