// 历史操作规则仅依赖仓库快照，不访问当前设备的 Git、数据库或网络。
package repository

import (
	"errors"
	"strings"
)

// HistoryIntent 描述一次动作。重置与找回只接受明确的完整提交号，不能在执行时再解析可能漂移的分支名。
type HistoryIntent struct {
	Action  string `json:"action"`
	Target  string `json:"target,omitempty"`
	Branch  string `json:"branch,omitempty"`
	Message string `json:"message,omitempty"`
}

// HistoryState 由适配器读取。空 Head 仅在第一次提交前成立，游离提交不能被当成本地分支重写。
type HistoryState struct {
	Head                                string
	Detached, Dirty, Staged, Conflicted bool
}

// HistoryEffect 向执行端和界面给出同一份保护要求，避免界面承诺保存索引而执行端只保留提交。
type HistoryEffect struct {
	Description string `json:"description"`
	SaveHead    bool   `json:"save_head"`
	SaveIndex   bool   `json:"save_index"`
}

// Plan 接收 state（当前工作树事实），返回影响说明和需要保存的对象，参数混用、风险无法排除时返回错误。
func (in HistoryIntent) Plan(state HistoryState) (HistoryEffect, error) {
	var effect HistoryEffect
	if in.Action == "recover" || in.Action == "soft" || in.Action == "mixed" || in.Action == "hard" {
		if (len(in.Target) != 40 && len(in.Target) != 64) || strings.Trim(in.Target, "0123456789abcdef") != "" || in.Message != "" {
			return effect, errors.New("请指定完整的小写提交号")
		}
		if in.Action == "recover" {
			if strings.TrimSpace(in.Branch) == "" {
				return effect, errors.New("请指定新的本地分支名")
			}
			effect.Description = "只创建指向所选提交的本地分支。当前分支、暂存区和工作区保持原样。"
			return effect, nil
		}
		if in.Target == state.Head {
			return effect, errors.New("目标是当前提交，请选择不同的提交")
		}
	} else if in.Action == "commit" || in.Action == "amend" {
		if in.Target != "" || strings.TrimSpace(in.Message) == "" || strings.ContainsRune(in.Message, 0) {
			return effect, errors.New("请核对提交说明和目标")
		}
	} else {
		return effect, errors.New("不支持的历史操作")
	}
	if in.Branch != "" || state.Conflicted {
		return effect, errors.New("请先核对当前分支并解决所有冲突")
	}
	if in.Action == "commit" {
		if !state.Staged {
			return effect, errors.New("暂存区没有要提交的改动")
		}
		effect.Description = "只提交当前暂存区。未暂存和未跟踪的内容保留在工作区。"
		return effect, nil
	}
	if state.Head == "" || state.Detached {
		return effect, errors.New("重写前需要已提交的本地分支，请先建立分支")
	}
	effect.SaveHead = true
	switch in.Action {
	case "amend":
		effect.Description = "用当前暂存区和新说明替换上次提交，保留原父提交和未暂存改动。"
	case "soft":
		effect.Description = "仅移动分支。暂存区和工作区都保留，原提交与目标的差异将体现在暂存区。"
	case "mixed":
		// 暂存区可能包含从未写入工作树的单独版本，只有旧提交号不能恢复这部分内容。
		effect.SaveIndex = state.Staged
		effect.Description = "移动分支并用目标提交重建暂存区，工作区文件保留。原暂存改动将取消暂存。"
	case "hard":
		if state.Dirty {
			return HistoryEffect{}, errors.New("同步工作区到目标前请先提交或储藏所有改动，包括未跟踪文件")
		}
		effect.Description = "分支、暂存区和工作区一同回到目标提交，目标中不存在的已跟踪文件会被移除。仅支持干净工作树。"
	}
	return effect, nil
}
