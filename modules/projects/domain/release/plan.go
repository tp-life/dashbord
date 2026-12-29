// Package release 定义不可变的版本计划。计划可跨端传递，本机回执及执行授权不能由计划推导。
package release

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Plan 保存已确认的版本输入。目标只携带仓库摘要，设备路径、凭据及一次性确认均不在协议内。
type Plan struct {
	ProjectID  string `json:"project_id"`
	Target     string `json:"target"`
	SHA        string `json:"sha"`
	Version    string `json:"version"`
	Notes      string `json:"notes"`
	Push       bool   `json:"push"`
	Create     bool   `json:"create_release"`
	Draft      bool   `json:"draft"`
	Prerelease bool   `json:"prerelease"`
}

var (
	versionPattern = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?(\+[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$`)
	fullSHA        = regexp.MustCompile(`^([0-9a-f]{40}|[0-9a-f]{64})$`)
)

// Validate 校验接收者 Plan，无参数。返回版本、完整提交、目标或发布选项错误，合法时为 nil。
// 不接受分支或短提交，避免重试时相同输入实际指向另一提交。
func (p Plan) Validate() error {
	if p.ProjectID == "" || !fullSHA.MatchString(p.SHA) || len(p.Target) != 64 || !fullSHA.MatchString(p.Target) {
		return errors.New("缺少项目、目标仓库或完整提交")
	}
	if len(p.Version) > 240 || !versionPattern.MatchString(p.Version) || strings.HasSuffix(p.Version, ".lock") {
		return errors.New("版本号格式应为 v1.2.3，可带 -beta.1 等后缀")
	}
	core, _, _ := strings.Cut(p.Version, "+")
	_, pre, _ := strings.Cut(core, "-")
	for _, part := range strings.Split(pre, ".") {
		if len(part) > 1 && part[0] == '0' && strings.Trim(part, "0123456789") == "" {
			return errors.New("预发布数字标识不能有前导零")
		}
	}
	if len(p.Notes) > 64<<10 || strings.ContainsRune(p.Notes, 0) || p.Notes != strings.TrimSpace(p.Notes) {
		return errors.New("更新说明过长或包含无效字符")
	}
	if p.Create && !p.Push || (p.Draft || p.Prerelease) && !p.Create {
		return errors.New("平台发布选项与推送计划不一致")
	}
	return nil
}

// ID 无参数，返回计划内容的确定性标识（string）。字段仅有字符串和布尔值，编码不会失败。
// 修改说明、提交或目标即形成独立计划，两端同时确认完全相同的内容则合并为同一个版本。
func (p Plan) ID() string {
	data, _ := json.Marshal(p)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte("projects.release_plan.v1\x00"), data...)))
}

// CheckTag 用 actual（string，标签解引用后的完整提交）、location（string，位置）和 recorded（bool，已有成功回执）
// 判定是否可复用，返回是否已存在与冲突错误。已核实的标签后来消失，不能擅自重建。
func (p Plan) CheckTag(actual, location string, recorded bool) (bool, error) {
	if actual == "" {
		if recorded {
			return false, fmt.Errorf("%s标签 %s 已消失，请人工核对", location, p.Version)
		}
		return false, nil
	}
	if actual != p.SHA {
		return false, fmt.Errorf("%s标签 %s 指向 %s，目标为 %s，已停止", location, p.Version, actual, p.SHA)
	}
	return true, nil
}
