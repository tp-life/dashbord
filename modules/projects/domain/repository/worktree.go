// 工作树的清理规则只消费本机适配器核实的事实，领域层不读取文件、不启动进程。
package repository

// TreeRemoval 包含移除附属工作树所需的证据。安全条件采用肯定值，缺省证据不能放行。
type TreeRemoval struct {
	Main, Bound, Locked, Nested, Linked               bool
	Identified, Clean, Integrated, Idle, MetadataSafe bool
}

// Blockers 无参数，按固定顺序返回所有阻断原因，无错误。保留分支也不能代替未合并、忽略文件和恢复副本检查。
func (r TreeRemoval) Blockers() []string {
	reasons := []string{}
	if r.Main {
		reasons = append(reasons, "主工作树不可移除")
	}
	if r.Bound {
		reasons = append(reasons, "有项目绑定在此目录或子目录，请先调整绑定")
	}
	if r.Locked {
		reasons = append(reasons, "工作树已被 Git 锁定")
	}
	if r.Nested {
		reasons = append(reasons, "包含其他工作树或仓库公共目录")
	}
	if r.Linked {
		reasons = append(reasons, "请先在关联任务中解除分支关联并保存")
	}
	if !r.Identified {
		reasons = append(reasons, "无法核实工作树身份")
	}
	if !r.Clean {
		reasons = append(reasons, "请先保存修改并移走未跟踪、忽略文件，核对特殊索引项")
	}
	if !r.Integrated {
		reasons = append(reasons, "无法确认所有提交已合入目标分支")
	}
	if !r.Idle {
		reasons = append(reasons, "请核对本机进程并释放端口，无法确认空闲时禁止移除")
	}
	if !r.MetadataSafe {
		reasons = append(reasons, "请检查正在进行的 Git 操作、锁和本机恢复副本")
	}
	return reasons
}
