// 工作流领域规则只依赖便携步骤与调用方提供的运行事实。文件、进程和同步均由适配器处理。
package script

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Workflow 保存用户确认的任务图。引用稳定配置身份，执行时再冻结实际版本，避免同步权限随定义传播。
type Workflow struct {
	Name     string `json:"name"`
	Parallel int    `json:"parallel"`
	Failure  string `json:"failure"`
	Steps    []Step `json:"steps"`
}

// Step 的超时和成功退出码继承运行配置。空项目表示当前项目，其他项目须属于同一个有效项目组。
// 重试只适用于明确声明幂等并以临时故障码退出的任务，永远不自动删除用户文件。
type Step struct {
	Key        string   `json:"key"`
	Project    string   `json:"project,omitempty"`
	Profile    string   `json:"profile"`
	Needs      []string `json:"needs,omitempty"`
	Outputs    []string `json:"outputs,omitempty"`
	Idempotent bool     `json:"idempotent,omitempty"`
	Retries    int      `json:"retries,omitempty"`
	Stop       bool     `json:"stop,omitempty"`
	// 非零等待时间明确声明这是受托服务。配置类型被其他设备修改后不得静默切换执行方式。
	ReadySeconds int  `json:"ready_seconds,omitempty"`
	Cleanup      bool `json:"cleanup,omitempty"`
}

// Resource 是提交前解析的本机独占资源。适配器将产物映射为路径及已有文件的身份键，领域层只比较相等性。
type Resource struct {
	Profile string
	Port    int
	Outputs []string
	Service bool
}

var stepKey = regexp.MustCompile(`^[\p{L}0-9_][\p{L}0-9_.-]{0,47}$`)

// Layers 接收 resources（按步骤解析的本机资源，纯定义检查时可空），返回依赖层或首个错误。
// 使用拓扑排序与传递前驱集合。不同层仍可能并行，只允许有明确先后关系的步骤复用同一资源。
func (w Workflow) Layers(resources map[string]Resource) ([][]string, error) {
	if strings.TrimSpace(w.Name) == "" || !portableText(w.Name, 128) || len(w.Steps) < 1 || len(w.Steps) > 32 || w.Parallel < 1 || w.Parallel > 8 || (w.Failure != "continue" && w.Failure != "stop") {
		return nil, errors.New("请指定流程名称、1 到 32 个步骤、1 到 8 路并发及失败策略")
	}
	known := map[string]bool{}
	for _, step := range w.Steps {
		if !stepKey.MatchString(step.Key) || known[step.Key] || step.Key == "__proto__" || step.Key == "constructor" || step.Key == "prototype" {
			return nil, errors.New("步骤名称无效或重复")
		}
		if !profileKey.MatchString(step.Profile) || len(step.Project) > 256 || !portableText(step.Project, 256) || len(step.Needs) > 31 || len(step.Outputs) > 16 {
			return nil, fmt.Errorf("步骤 %s 的引用或输出无效", step.Key)
		}
		if step.ReadySeconds < 0 || step.ReadySeconds > 300 || step.ReadySeconds == 0 && step.Cleanup || step.ReadySeconds > 0 && (step.Idempotent || step.Retries != 0 || len(step.Outputs) > 0) {
			return nil, fmt.Errorf("步骤 %s 的服务就绪等待必须为 1 到 300 秒，服务不支持产物或自动重试", step.Key)
		}
		if step.Retries < 0 || step.Retries > 3 || step.Retries > 0 && !step.Idempotent {
			return nil, fmt.Errorf("步骤 %s 需声明幂等且最多重试三次", step.Key)
		}
		seen := map[string]bool{}
		for _, file := range step.Outputs {
			if file == "." || !portableRelative(file) || seen[file] {
				return nil, fmt.Errorf("步骤 %s 的输出文件无效或重复", step.Key)
			}
			seen[file] = true
		}
		known[step.Key] = true
	}
	ancestors := map[string]map[string]bool{}
	var layers [][]string
	for len(ancestors) < len(known) {
		var keys []string
		for _, step := range w.Steps {
			if ancestors[step.Key] != nil {
				continue
			}
			ready := true
			seen := map[string]bool{}
			for _, parent := range step.Needs {
				if !known[parent] || seen[parent] || parent == step.Key {
					return nil, fmt.Errorf("步骤 %s 引用了不存在、重复或自身的依赖", step.Key)
				}
				seen[parent] = true
				if ancestors[parent] == nil {
					ready = false
				}
			}
			if ready {
				keys = append(keys, step.Key)
			}
		}
		if len(keys) == 0 {
			return nil, errors.New("流程存在环形依赖，无法执行")
		}
		layers = append(layers, keys)
		for _, step := range w.Steps {
			if !slices.Contains(keys, step.Key) {
				continue
			}
			chain := map[string]bool{}
			for _, parent := range step.Needs {
				chain[parent] = true
				for key := range ancestors[parent] {
					chain[key] = true
				}
			}
			ancestors[step.Key] = chain
		}
	}
	if resources == nil {
		return layers, nil
	}
	for i, step := range w.Steps {
		a, ok := resources[step.Key]
		if !ok || a.Profile == "" {
			return nil, fmt.Errorf("步骤 %s 的配置不可用", step.Key)
		}
		if a.Service != (step.ReadySeconds > 0) || a.Service && (a.Port < 1024 || a.Port > 65535) {
			return nil, fmt.Errorf("步骤 %s 的运行方式已变化或服务未设置端口，请重新选择配置", step.Key)
		}
		for _, other := range w.Steps[:i] {
			// 服务健康后仍会持续占用资源。只有短任务结束才能把资源交给明确的后继。
			if ancestors[step.Key][other.Key] && !resources[other.Key].Service || ancestors[other.Key][step.Key] && !a.Service {
				continue
			}
			b := resources[other.Key]
			conflict := a.Profile == b.Profile || a.Port != 0 && a.Port == b.Port
			for _, file := range a.Outputs {
				conflict = conflict || slices.Contains(b.Outputs, file)
			}
			if conflict {
				return nil, fmt.Errorf("步骤 %s 和 %s 争用同一配置、端口或输出，请调整资源或短任务先后关系", other.Key, step.Key)
			}
		}
	}
	return layers, nil
}

// Next 接收 states（本次步骤状态）和 cancelled（已请求中断），返回可启动及应跳过的步骤。
// 先计算是否全局停止，再沿依赖传播失败。并发上限包含仍在退避及等待进程退出的步骤，已成功项不回滚。
func (w Workflow) Next(states map[string]string, cancelled bool) (ready, skip []string) {
	available := w.Parallel
	halt := cancelled
	for _, step := range w.Steps {
		switch states[step.Key] {
		case "running":
			available--
		case "error", "cancelled", "unknown":
			halt = halt || w.Failure == "stop" || step.Stop
		}
	}
	for _, step := range w.Steps {
		if states[step.Key] != "pending" {
			continue
		}
		blocked, waiting := halt, false
		for _, parent := range step.Needs {
			switch states[parent] {
			case "success", "reused":
			case "running", "pending":
				waiting = true
			default:
				blocked = true
			}
		}
		if blocked {
			skip = append(skip, step.Key)
		} else if !waiting && available > 0 {
			ready = append(ready, step.Key)
			available--
		}
	}
	return ready, skip
}

// StopOwnedService 接收 ready（本次服务已就绪）、aborted（作业取消或被强制终止），返回是否停止本次拥有的实例，无错误。
// 复用服务永远没有停止权，调用者只能对已确认为本次启动的实例应用此策略。独立短任务失败时保留其他成功项。
func (s Step) StopOwnedService(ready, aborted bool) bool {
	return s.ReadySeconds > 0 && (!ready || aborted || s.Cleanup)
}

// Retry 接收 attempt（刚完成的轮次，从一开始）、code（退出码）、status（进程状态）及 timeout（超时）。
// 返回是否可以有限重试，不产生错误。只认明确的 EX_TEMPFAIL，未知结果、信号、取消和超时均须人工核对。
func (s Step) Retry(attempt, code int, status string, timeout bool) bool {
	return s.Idempotent && attempt >= 1 && attempt <= s.Retries && code == 75 && status == "error" && !timeout
}
