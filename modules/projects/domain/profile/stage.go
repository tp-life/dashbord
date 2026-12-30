// 项目阶段只表达用户的研发意图。工作区、任务、发布、运行健康度和闲置时间都不能推动阶段变化。
package profile

import (
	"errors"
	"strings"
)

var ErrStage = errors.New("项目阶段无效，暂停后请先恢复原阶段再切换")

// ActiveStage 接收 value（字符串阶段标识），返回是否为用户可主动选择的阶段，无异常。
func ActiveStage(value string) bool {
	switch value {
	case "idea", "planning", "development", "maintenance":
		return true
	}
	return false
}

// ValidStage 接收 value（存储或同步的阶段），返回是否合法，无异常。空串代表尚未选择，
// 暂停与原阶段必须整体传递，避免离线合并时将暂停标记与另一台设备的阶段拼接。
func ValidStage(value string) bool {
	previous, _ := strings.CutPrefix(value, "paused:")
	return value == "" || ActiveStage(previous)
}

// ChangeStage 接收 current（原阶段）、action（阶段标识或暂停、恢复命令）和 archived（归档标志）。
// 返回新阶段或非法转换错误。归档不改底层阶段，取消归档后仍可从暂停恢复原值。
func ChangeStage(current, action string, archived bool) (string, error) {
	if archived || !ValidStage(current) {
		return "", ErrStage
	}
	if previous, paused := strings.CutPrefix(current, "paused:"); paused {
		if action == "resume" {
			return previous, nil
		}
		return "", ErrStage
	}
	if action == "pause" && ActiveStage(current) {
		return "paused:" + current, nil
	}
	if ActiveStage(action) && action != current {
		return action, nil
	}
	return "", ErrStage
}
