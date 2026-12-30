// 开发环境领域规则只比较需求和设备观测，不读取文件、不启动进程，也不将缺失项转成执行授权。
package script

import (
	"regexp"
	"strconv"
	"strings"
)

// Requirement 是单个清单声明的工具需求。仅携带相对文件名和版本范围，不能包含脚本或环境变量。
type Requirement struct {
	File  string `json:"file"`
	Range string `json:"range,omitempty"`
	Match string `json:"match,omitempty"`
}

// ToolCheck 区分项目需要的工具和本机可选工具。未知版本和不支持的范围不能当成兼容。
type ToolCheck struct {
	Name    string        `json:"name"`
	Label   string        `json:"label"`
	Version string        `json:"version,omitempty"`
	State   string        `json:"state"`
	Reason  string        `json:"reason,omitempty"`
	Needs   []Requirement `json:"needs"`
	Source  string        `json:"source"`
}

// EnvironmentTools 无参数，返回独立的工具清单和官方获取入口，无错误。外部仓库不能更改工具名或下载地址。
func EnvironmentTools() []ToolCheck {
	return []ToolCheck{
		{Name: "git", Label: "Git", Source: "https://git-scm.com/downloads"},
		{Name: "go", Label: "Go", Source: "https://go.dev/dl/"},
		{Name: "node", Label: "Node.js", Source: "https://nodejs.org/en/download"},
		{Name: "python3", Label: "Python", Source: "https://www.python.org/downloads/"},
		{Name: "rustc", Label: "Rust", Source: "https://www.rust-lang.org/tools/install"},
		{Name: "java", Label: "Java", Source: "https://jdk.java.net/"},
		{Name: "docker", Label: "Docker", Source: "https://docs.docker.com/get-docker/"},
	}
}

var versionRequirement = regexp.MustCompile(`^(>=|<=|>|<|==|=|\^|~)?[vV]?([0-9]{1,5}(?:\.[0-9]{1,5}){0,2})$`)
var spacedOperator = regexp.MustCompile(`([><=~^]+) +([vV]?[0-9])`)
var safeRange = regexp.MustCompile(`^[0-9vVxX.*^~|<>=, -]{1,80}$`)

// Require 接收 file（相对清单路径）、constraint（版本约束），记录需求，无返回值。
// 未识别的文本可能包含私有地址或凭据，只保留“需人工核对”标记，不回显原文。
func (t *ToolCheck) Require(file, constraint string) {
	constraint = strings.TrimSpace(constraint)
	if constraint != "" && (!safeRange.MatchString(constraint) || !strings.ContainsAny(constraint, "0123456789")) {
		constraint = "需人工核对"
	}
	t.Needs = append(t.Needs, Requirement{File: file, Range: constraint})
}

// versionParts 将 text（已校验的数字版本）补齐到三段，返回可排序的整数及实际段数，不会抛错。
func versionParts(text string) (int64, int) {
	parts := strings.Split(text, ".")
	var n int64
	for i := 0; i < 3; i++ {
		n *= 100000
		if i < len(parts) {
			part, _ := strconv.ParseInt(parts[i], 10, 64)
			n += part
		}
	}
	return n, len(parts)
}

// compareConstraint 接收 actual（设备版本）和 expr（单个约束），返回兼容、不兼容或未知。
// 裸主版本匹配整个主版本系列。比较式缺失的末段按零处理，复杂表达式不猜测。
func compareConstraint(actual, expr string) string {
	a, b := versionRequirement.FindStringSubmatch(actual), versionRequirement.FindStringSubmatch(expr)
	if a == nil || b == nil || a[1] != "" {
		return "unknown"
	}
	got, _ := versionParts(a[2])
	want, parts := versionParts(b[2])
	unit := int64(1)
	if parts == 1 {
		unit = 10000000000
	} else if parts == 2 {
		unit = 100000
	}
	match := false
	switch b[1] {
	case ">=":
		match = got >= want
	case "<=":
		match = got <= want
	case ">":
		match = got > want
	case "<":
		match = got < want
	case "~":
		match = got >= want && got/max(unit, 100000) == want/max(unit, 100000)
	case "^":
		// 主版本为零时，只有首个非零段及其左侧相同才可接受。
		upper := int64(10000000000)
		if want < upper && parts > 1 {
			upper = 100000
		}
		if want < 100000 && parts > 2 {
			upper = 1
		}
		match = got >= want && got/upper == want/upper
	default:
		match = got/unit == want/unit
	}
	if match {
		return "match"
	}
	return "mismatch"
}

// Evaluate 接收 state（本机探测状态）和 version（规范化版本），就地计算每个清单的匹配结果，无返回值。
// 多端项目可能有不同前后端要求，任一确定冲突优先展示。未知项不掩盖已发现的冲突。
func (t *ToolCheck) Evaluate(state, version string) {
	t.State, t.Version, t.Reason = state, version, ""
	for i, r := range t.Needs {
		t.Needs[i].Match = ""
		if state != "ready" {
			continue
		}
		if r.Range == "" {
			continue
		}
		outcome := "match"
		normalized := spacedOperator.ReplaceAllString(r.Range, "${1}${2}")
		clauses := strings.Fields(strings.ReplaceAll(normalized, ",", " "))
		// 先确认整个表达式属于支持的交集语法，不能把区间、或表达式及不完整符号误判成冲突。
		for _, clause := range clauses {
			if !versionRequirement.MatchString(clause) {
				outcome = "unknown"
				break
			}
		}
		if len(clauses) == 0 {
			outcome = "unknown"
		}
		for _, clause := range clauses {
			if outcome == "unknown" {
				break
			}
			result := compareConstraint(version, clause)
			if result == "mismatch" {
				outcome = result
				break
			}
			if result == "unknown" {
				outcome = result
			}
		}
		t.Needs[i].Match = outcome
		if outcome == "mismatch" || outcome == "unknown" && t.State != "mismatch" {
			t.State = outcome
		}
	}
}
