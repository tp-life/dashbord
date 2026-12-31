// Package delivery 定义部署实例的发布结果。一次执行的目标与核实后的生效版本可能不同。
package delivery

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Runtime 是执行结束后可写入实例的观测结果。未核实时保留上次确认版本，不把尝试的目录当作生效目录。
type Runtime struct {
	Version  string
	Status   string
	Message  string
	Deployed bool
}

// ValidReleaseVersion 接收 version（string，发布目录名），返回能否原样经过清单、确认与执行，无外部错误。
// 禁止修剪后再执行，否则用户确认的目录可能与实际切换的目录不同。无效编码经过 JSON 会被替换，也必须拒绝。
func ValidReleaseVersion(version string) bool {
	return version != "" && version != "." && version != ".." && utf8.ValidString(version) &&
		strings.TrimSpace(version) == version && !strings.ContainsAny(version, "/\\") && strings.IndexFunc(version, unicode.IsControl) < 0
}

// ValidateArtifact 核对项目和平台。参数均为 string，依次为实例所属项目、目标平台、包所属项目、包平台和目录前缀。
// 返回 nil 表示可继续校验包内容。跨项目、未知或不匹配的平台及不安全的目录名均返回错误。
func ValidateArtifact(project, platform, owner, arch, version string) error {
	if owner != project || project == "" {
		return errors.New("产物不属于当前部署项目")
	}
	if arch == "" || arch != "any" && arch != platform {
		return errors.New("产物平台与部署目标不匹配")
	}
	if !ValidReleaseVersion(version) {
		return errors.New("产物版本不能用作发布目录")
	}
	return nil
}

// Failure 将失败证据转换成发布状态及可选实例更新。prior 为上次确认版本，restored 为已恢复并复核的版本，
// uncertain 表示目标可能发生变化。返回状态字符串与 *Runtime，无需改动实例时返回 nil。纯函数无异常。
func Failure(prior, restored string, uncertain bool) (string, *Runtime) {
	if restored != "" {
		return "failed", &Runtime{Version: restored, Status: "running", Message: "发布失败，已恢复至 " + restored, Deployed: restored != prior}
	}
	if uncertain {
		return "unverified", &Runtime{Version: prior, Status: "unknown", Message: "发布结果待核实，请检查实际指向、配置和服务状态"}
	}
	return "failed", nil
}

// ExecutionStatus 接收 status（发布流水状态）、recorded（是否收到当前实例的流水）、failed（执行器是否返回错误）。
// 返回任务结论，无异常。流水创建前被拒绝属于明确失败；成功流水之后仍可能无法确认目标机收尾，此时禁止暗示可以重试。
func ExecutionStatus(status string, recorded, failed bool) string {
	if !recorded && failed {
		return "failed"
	}
	if recorded && status == "success" && !failed {
		return "success"
	}
	if recorded && status == "failed" && failed {
		return "failed"
	}
	return "unverified"
}
