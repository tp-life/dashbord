// 运行配置的本机输入和授权比较。所有摘要均由宿主计算，浏览器只能看到变更类别和遮蔽后的来源。
package projects

import (
	"os"
	"slices"
	"strconv"

	"dashbord/modules/projects/domain/script"
)

// resolveProfileVariables 接收 p（项目）、def（便携配置）、local（设备及工作树）、temporary（临时值）、port（树端口）与 required（是否准备执行）。
// 返回确定顺序的进程环境、遮蔽来源和输入错误。编辑阶段允许缺项，执行阶段必须全部解析成功。
func resolveProfileVariables(p *Project, def script.Profile, local profileLocalValues, temporary map[string]string, port int, required bool) ([]string, []script.VariableSource, error) {
	layers := script.VariableLayers{System: map[string]string{}, Project: map[string]string{}, Device: local.Device.Values, Tree: local.Tree.Values, Temporary: temporary}
	for _, key := range def.Env {
		for _, name := range []string{key, def.Refs[key]} {
			if name != "" {
				if value, ok := os.LookupEnv(name); ok {
					layers.System[name] = value
				}
			}
		}
	}
	for _, pair := range p.DefaultEnvVars {
		layers.Project[pair.Key] = pair.Value
	}
	values, rows, err := def.Variables(layers)
	if err != nil {
		return nil, nil, err
	}
	if required {
		if err := script.RequireVariables(rows); err != nil {
			return nil, nil, err
		}
	}
	// 基础环境仅按白名单透传。已声明名称不能因引用缺失而悄悄回退到系统中的原值。
	for _, key := range []string{"PATH", "HOME", "USER", "LANG", "TMPDIR", "SHELL"} {
		if value, ok := os.LookupEnv(key); ok && !slices.Contains(def.Env, key) {
			values[key] = value
		}
	}
	// 仅显式指定端口的短任务接受树覆盖。普通 PORT 变量仍视为敏感文本，不能进入端口展示或日志。
	if def.Port > 0 {
		row := script.VariableSource{Key: "PORT", Fixed: true, Present: true, Source: "运行配置"}
		values["PORT"] = strconv.Itoa(def.Port)
		if def.Kind == "task" && port > 0 {
			row.Source = "工作树"
			row.Overridden = []string{"运行配置"}
			values["PORT"] = strconv.Itoa(port)
		}
		rows = append(rows, row)
	}
	env := make([]string, 0, len(values))
	for key, value := range values {
		env = append(env, key+"="+value)
	}
	slices.Sort(env)
	return env, rows, nil
}

// profileReview 保存上次确认的分项摘要，不保存可执行授权、路径或输入原值。重启后按首次确认展示。
type profileReview map[string]string

// reviewProfile 接收 p（项目）、id（配置）、view（实际范围）、permit（设备文件身份）、env（最终环境）、base（本机版本）、files（前置摘要）。
// 返回总体批准事实或摘要错误。分组有意独立，参数变动不应掩盖同时发生的变量或目录替换。
func reviewProfile(p *Project, id string, view profilePreview, permit *profilePermit, env []string, base, files string) error {
	permit.key = p.ID + "/" + id
	permit.review = profileReview{}
	groups := map[string][]any{
		"工作树或目录":    {view.Root, view.Dir, view.Branch, view.Head, permit.binding.digest, workflowIdentity(permit.root), workflowIdentity(permit.dir)},
		"程序":        {view.Executable, workflowIdentity(permit.executable), permit.executable.Size(), permit.executable.ModTime()},
		"参数":        {view.Definition.Args},
		"变量来源、值或端口": {view.Variables, view.Definition.Refs, env, view.Port, base},
		"前置文件":      {view.Definition.Files, files},
		"版本或执行策略":   {view.Version, view.Definition.Kind, view.Definition.Timeout, view.Definition.Success, view.Definition.Pattern},
	}
	for label, values := range groups {
		digest, err := partialDigest(values...)
		if err != nil {
			return err
		}
		permit.review[label] = digest
	}
	var err error
	permit.digest, err = partialDigest(permit.key, p.LocalDir, p.UpdatedAt, view, permit.review)
	return err
}

// differences 接收 next（本次重算的授权范围），返回与上次明确批准的差异标签，无错误。
// 只读取进程内状态，不能据此跳过确认。差异不进入工作流计划摘要，以免另一个窗口确认时干扰排队步骤。
func (a *profilePermits) differences(next profilePermit) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	old := a.last[next.key]
	if old == nil {
		return []string{"本机本次启动后首次确认"}
	}
	var changes []string
	for field, value := range next.review {
		if old[field] != value {
			changes = append(changes, field)
		}
	}
	slices.Sort(changes)
	return changes
}
