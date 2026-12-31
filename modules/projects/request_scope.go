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
	window := m.confirmationFor(r)
	if !window.current(m.st) {
		return ""
	}
	return window.reader
}

// confirmationWindow 只在本机请求内使用。显式传入原代次，便于取得写窗口后发现同名数据已被整批恢复。
type confirmationWindow struct {
	reader string
	epoch  uint64
}

// confirmationFor 接收 r（已授权的 HTTP 请求），返回预览或提交所属窗口。身份缺失时返回空窗口。恢复期间只允许展示清理阻断原因，签发确认前必须检查 current。
// 进入数据库事务前完成宿主身份解析，避免解析器占用项目事务正在使用的连接。
func (m *Module) confirmationFor(r *http.Request) confirmationWindow {
	epoch := m.st.restoreEpoch.Load()
	return confirmationForOwner(m.requestIdentity(r), epoch)
}

// confirmationForOwner 接收 owner（宿主已解析的身份字符串）和 epoch（解析前读取的恢复代次）。
// 返回本机确认窗口，身份缺失时返回空窗口。工作树和模板共用同一次身份读取，避免为旧会话附上新用户的范围。
func confirmationForOwner(owner string, epoch uint64) confirmationWindow {
	if owner == "" {
		return confirmationWindow{}
	}
	return confirmationWindow{reader: projectWindowScope("reader/v1", "", owner, strconv.FormatUint(epoch, 10)), epoch: epoch}
}

// current 接收 s（项目存储），返回本次确认是否仍属于读取时的数据集，无异常。
// 预览结束和取得写入资格后均须核对，即使快照还原了完全相同的行版本也不能继续旧确认。
func (window confirmationWindow) current(s *Store) bool {
	return window.reader != "" && !s.restoring.Load() && window.epoch == s.restoreEpoch.Load()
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
	return utf8.Valid(raw) && json.Unmarshal(raw, input) == nil && uniqueProjectFields(json.NewDecoder(bytes.NewReader(raw)), 0, requestFields)
}

// validOptionMessage 接收 raw（原始 JSON 字节）和 input（偏好命令或同步选项指针），返回是否严格匹配协议，无异常。
// 预设和快捷键仅允许固定字段。额外检查重复键，避免两份不同的版本基线或覆盖值被解码器合成一份新选择。
// 仅用于固定枚举的选项，不能将大小写折叠用于允许大小写敏感键名的用户数据。
func validOptionMessage(raw []byte, input any) bool {
	return utf8.Valid(raw) && decodePortable(raw, input) == nil && uniqueProjectFields(json.NewDecoder(bytes.NewReader(raw)), 0, requestFields)
}

// projectFieldMode 区分请求字段、便携结构字段和标识映射。标识映射的键属于用户数据，不能把不同大小写的标识合并。
type projectFieldMode uint8

const (
	requestFields projectFieldMode = iota
	portableFields
	portableKeys
)

// uniqueProjectFields 接收 decoder（*json.Decoder，令牌流）、depth（int，当前层数）和 mode（projectFieldMode，当前对象的键规则）。
// 返回各层是否没有重名字段。解码失败返回假，不向调用者传播正文。
// 结构解码会合并同名字段且忽略大小写，行号、确认及嵌套选材不能因键顺序获得不同含义。各对象独立计数，数组元素可重复使用同名键。
// 现有选择只需数层。限制递归以免未知扩展字段耗尽调用栈，读取失败拒绝整个请求。
func uniqueProjectFields(decoder *json.Decoder, depth int, mode projectFieldMode) bool {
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
		// 映射中的值仍按结构解码，例如两个不同任务可以都有 title，同一任务不能同时给出 title 和 Title。
		child := mode
		if mode == portableKeys {
			child = portableFields
		}
		if delim == '{' {
			key, err := decoder.Token()
			name, ok := key.(string)
			if mode != portableKeys {
				name = strings.ToUpper(name)
			}
			if mode == portableFields && portableKeyCollection(name) {
				child = portableKeys
			}
			if err != nil || !ok || seen[name] {
				return false
			}
			seen[name] = true
		}
		if !uniqueProjectFields(decoder, depth+1, child) {
			return false
		}
	}
	_, err = decoder.Token()
	return err == nil
}
