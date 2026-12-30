// 项目窗口只传递本次操作需要的版本摘要，原始身份、进程密钥和请求参数不进入同步、备份或持久化日志。
package projects

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"
)

// 随进程更换密钥，使重启前的窗口重新选择资料，避免浏览器从版本摘要推断身份。
var projectWindowKey = []byte(rand.Text())

// windowReader 接收 r（已鉴权的 HTTP 请求），返回本机窗口所属的身份及恢复代次摘要。
// 恢复事务进行中或身份失效时返回空值。读取前后分别核对，避免将恢复前的正文配给恢复后的同名项目。
func (m *Module) windowReader(r *http.Request) string {
	epoch := m.st.restoreEpoch.Load()
	owner := m.requestIdentity(r)
	if owner == "" || m.st.restoring.Load() || epoch != m.st.restoreEpoch.Load() {
		return ""
	}
	return projectWindowScope("reader/v1", "", owner, strconv.FormatUint(epoch, 10))
}

// projectWindowScope 接收用途、项目标识、当前身份和版本字符串，返回进程内比对摘要，无外部错误。
// 使用有序字符串避免分隔符歧义。不同用途不能混用，项目仍逐次复核权限，摘要本身不授予任何读写能力。
func projectWindowScope(purpose, project, owner, version string) string {
	mac := hmac.New(sha256.New, projectWindowKey)
	_ = json.NewEncoder(mac).Encode([]string{purpose, project, owner, version})
	return hex.EncodeToString(mac.Sum(nil))
}

// decodeProjectRequest 接收 w（HTTP 响应）、r（请求）及 input（目标结构指针），返回是否读到唯一、无歧义的对象。
// 完整读取后再核对授权，防止只解析首个对象就开始取材。沿用 1 MiB 上限，外层可为文件选择另设更小限制。
// 失败只写通用错误，不在解析诊断中带出用户输入的文件名、问题或凭据。
func decodeProjectRequest(w http.ResponseWriter, r *http.Request, input any) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	raw = bytes.TrimSpace(raw)
	if err != nil || len(raw) == 0 || raw[0] != '{' || !decodeProjectMessage(raw, input) {
		writeErr(w, http.StatusBadRequest, errors.New("请提交单个格式正确且字段不重复的项目请求"))
		return false
	}
	return true
}

// decodeProjectMessage 接收 raw（协议原始字节）和 input（本地消息结构指针），返回能否无歧义解码，无异常。
// 请求和能力回执都可能重复声明目标或授权状态。保留允许新字段的协议兼容性，但重复字段不能靠最后一个值覆盖。
func decodeProjectMessage(raw []byte, input any) bool {
	return utf8.Valid(raw) && json.Unmarshal(raw, input) == nil && uniqueProjectFields(json.NewDecoder(bytes.NewReader(raw)), 0)
}

// uniqueProjectFields 接收 decoder（已通过 JSON 格式检查的令牌流）和 depth（当前嵌套层数），返回该值各层字段是否唯一。
// 结构解码会合并同名字段且忽略大小写，行号、确认及嵌套选材不能因键顺序获得不同含义。各对象独立计数，数组元素可重复使用同名键。
// 现有选择只需数层。限制递归以免未知扩展字段耗尽调用栈，读取失败拒绝整个请求。
func uniqueProjectFields(decoder *json.Decoder, depth int) bool {
	if depth > 16 {
		return false
	}
	token, err := decoder.Token()
	if err != nil {
		return false
	}
	delim, ok := token.(json.Delim)
	if !ok {
		return true
	}
	seen := make(map[string]bool)
	for decoder.More() {
		if delim == '{' {
			key, err := decoder.Token()
			name, ok := key.(string)
			name = strings.ToUpper(name)
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueProjectFields(decoder, depth+1) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil
}
