// 本文件在 Git 诊断文本进入任务缓存、事件或接口响应前移除远端地址中的敏感信息。
package projects

import (
	"bytes"
	"regexp"
	"strings"

	"dashbord/modules/projects/domain/repository"
)

// 只处理诊断中的协议地址，不能对文件差异、提交正文或 Git 原始机器输出做全局替换。
var diagnosticURL = regexp.MustCompile(`(?i)(?:https?|git|ssh|git\+ssh|ssh\+git|file)://[^\s"]+`)

// gitDiagnostic 接受 text（string，完整诊断行或多行输出），返回清理后的 string。
// 无解析异常外传。地址不可信时移除整个匹配项，不能在解析失败时回显原始凭据。
func gitDiagnostic(text string) string {
	// 单引号可以出现在认证信息中，提前截断会泄漏剩余口令。只剥离 Git 在末尾添加的引号。
	// 回调接收完整匹配项（string），返回脱敏后的地址及原有标点，不返回错误。
	return diagnosticURL.ReplaceAllStringFunc(text, func(match string) string {
		address := strings.TrimRight(match, "'")
		return repository.PortableRemote(address) + match[len(address):]
	})
}

// cloneDiagnostics 只接收 os/exec 合并的标准输出和错误流，两者使用同一指针以保证串行写入。
// Git 会拆分写入同一个地址，必须等到换行或进度回车后再交给 CloneTask 发布。
type cloneDiagnostics struct {
	task    *CloneTask
	line    []byte
	discard bool
}

// Write 接收 p（[]byte，进程输出片段），返回消费的字节数与 nil，任务输出仅写内存。
// 异常长行超过缓存上限时整行丢弃，避免无界增长或在截断位置泄漏口令后半段。
func (w *cloneDiagnostics) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 {
		end := bytes.IndexAny(p, "\r\n")
		size := len(p)
		if end >= 0 {
			size = end + 1
		}
		if len(w.line)+size > maxCloneOutput {
			w.discard = true
		}
		if !w.discard {
			w.line = append(w.line, p[:size]...)
		}
		p = p[size:]
		if end >= 0 {
			w.flush()
		}
	}
	return n, nil
}

// flush 在行结束或进程完全退出后提交最后的诊断，无参数、返回值或外部写入错误。
// 仅由串行写入方或 Wait 返回后的调用方使用，任务缓冲区自行加锁。
func (w *cloneDiagnostics) flush() {
	if w.discard {
		_, _ = w.task.Write([]byte("[已省略超长 Git 输出]\n"))
	} else if len(w.line) != 0 {
		_, _ = w.task.Write([]byte(gitDiagnostic(string(w.line))))
	}
	w.line = w.line[:0]
	w.discard = false
}
