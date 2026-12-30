// CI 证据约束选包和定时核对。单次指定运行不能独立授权自动交付，也不能代表分支保护要求或整个仓库的结果。
package delivery

import (
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"
	"unicode"
)

var ErrRunEvidence = errors.New("无法核实指定 CI 运行，请检查项目账号、运行号、成功状态和归档完整提交")

// CheckRun 描述一个项目的单次成功运行。Revision 只在受理前的内存中比较，不能回传浏览器和写入历史。
type CheckRun struct {
	Provider   string    `json:"provider"`
	Run        int64     `json:"run,string"`
	Workflow   int64     `json:"workflow,string"`
	Attempt    int       `json:"attempt"`
	Branch     string    `json:"branch"`
	Commit     string    `json:"commit"`
	Updated    time.Time `json:"updated"`
	BranchHead bool      `json:"branch_head"`
	Matched    bool      `json:"matched"`
	Revision   string    `json:"-"`
}

// fullHex 接收 value（string，提交或摘要），返回是否为非零的小写十六进制数，无错误。长度由调用方按用途限制。
func fullHex(value string) bool {
	if strings.Trim(value, "0") == "" || value != strings.ToLower(value) {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil
}

// RunNumber 接收 run、commit、digest（运行号、归档提交与内容摘要字符串），返回正整数编号或不完整证据错误。
// 浏览器传十进制字符串保留平台长编号的精度，不能接受前导零、符号、短提交或缺少摘要的历史包。
func RunNumber(run, commit, digest string) (int64, error) {
	id, err := strconv.ParseInt(run, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != run || (len(commit) != 40 && len(commit) != 64) || len(digest) != 64 || !fullHex(commit) || !fullHex(digest) {
		return 0, ErrRunEvidence
	}
	return id, nil
}

// Validate 接收 id（int64，用户指定的运行）与 commit（string，归档登记的完整提交），返回绑定或平台语义错误。
// GitLab 没有尝试序号或运行级同包证据。GitHub 重试后不能将同一运行内不同尝试产生的归档混作本次产物。
func (r CheckRun) Validate(id int64, commit string) error {
	if r.BranchHead && !r.Matched || id <= 0 || id != r.Run || r.Commit != commit || r.Updated.IsZero() || len(r.Revision) != 64 || !fullHex(r.Revision) ||
		r.Branch == "" || len(r.Branch) > 255 {
		return ErrRunEvidence
	}
	for _, ch := range r.Branch {
		if !unicode.IsPrint(ch) || unicode.IsSpace(ch) {
			return ErrRunEvidence
		}
	}
	switch r.Provider {
	case "github":
		if r.Workflow <= 0 || r.Attempt <= 0 || r.Matched && r.Attempt != 1 {
			return ErrRunEvidence
		}
	case "gitlab":
		if r.Workflow != 0 || r.Attempt != 0 || r.Matched {
			return ErrRunEvidence
		}
	default:
		return ErrRunEvidence
	}
	return nil
}
