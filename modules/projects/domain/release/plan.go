// Package release 定义不可变的版本计划。计划可跨端传递，本机回执及执行授权不能由计划推导。
package release

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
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
	if err := validateVersion(p.Version); err != nil {
		return err
	}
	if len(p.Notes) > 64<<10 || strings.ContainsRune(p.Notes, 0) || p.Notes != strings.TrimSpace(p.Notes) {
		return errors.New("更新说明过长或包含无效字符")
	}
	if p.Create && !p.Push || (p.Draft || p.Prerelease) && !p.Create {
		return errors.New("平台发布选项与推送计划不一致")
	}
	return nil
}

// validateVersion 接收 version（string，完整标签），返回版本语法或 Git 引用错误，合法时返回 nil。
// 生成升级建议与实际发布共享规则，避免界面推荐不能创建的标签。
func validateVersion(version string) error {
	if len(version) > 240 || !versionPattern.MatchString(version) || strings.HasSuffix(version, ".lock") {
		return errors.New("版本号格式应为 v1.2.3，可带 -beta.1 等后缀")
	}
	core, _, _ := strings.Cut(version, "+")
	_, pre, _ := strings.Cut(core, "-")
	for _, part := range strings.Split(pre, ".") {
		if len(part) > 1 && part[0] == '0' && strings.Trim(part, "0123456789") == "" {
			return errors.New("预发布数字标识不能有前导零")
		}
	}
	return nil
}

// NextVersion 根据 tag（string，最近可达标签）和 level（string，升级级别）返回建议版本。
// 没有历史时从 v0.0.0 起算。非版本标签、未知级别及超长结果返回空串，交由用户指定。
func NextVersion(tag, level string) string {
	if tag == "" {
		tag = "v0.0.0"
	}
	if validateVersion(tag) != nil {
		return ""
	}
	indices := map[string]int{"major": 0, "minor": 1, "patch": 2}
	index, ok := indices[level]
	if !ok {
		return ""
	}
	// 先去掉构建元数据，避免把构建名中的连字符当作预发布。已有候选版优先转为同号正式版。
	base, _, _ := strings.Cut(tag, "+")
	core, _, candidate := strings.Cut(base, "-")
	if candidate {
		return core
	}
	prefix := ""
	if strings.HasPrefix(core, "v") {
		prefix = "v"
	}
	parts := strings.Split(strings.TrimPrefix(core, prefix), ".")
	// 初始开发阶段按原约定提升次版本。合法数字可能超过机器字长，使用十进制任意精度进位。
	if index == 0 && parts[0] == "0" {
		index = 1
	}
	value, ok := new(big.Int).SetString(parts[index], 10)
	if !ok {
		return ""
	}
	parts[index] = value.Add(value, big.NewInt(1)).String()
	for i := index + 1; i < len(parts); i++ {
		parts[i] = "0"
	}
	next := prefix + strings.Join(parts, ".")
	if validateVersion(next) != nil {
		return ""
	}
	return next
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
