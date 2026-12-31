// 工作流预检仅解析项目模块拥有的定义。跨项目引用必须属于同一个仍然有效的组，不接触其他模块的存储。
package projects

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"dashbord/modules/projects/domain/script"
)

// workflowChoice 是组内可供编排的运行配置引用。同步只保存两个稳定标识，实际名称及版本在本机重新解析。
type workflowChoice struct {
	Project     string `json:"project"`
	ProjectName string `json:"project_name"`
	Profile     string `json:"profile"`
	Name        string `json:"name"`
	Version     string `json:"version"`
	Port        int    `json:"port"`
	Timeout     int    `json:"timeout"`
	Kind        string `json:"kind"`
}

// workflowChoices 按 owner（所属项目）列出可见组成员的唯一有效配置，返回可选项或读取错误。
// 单次只读查询同时获取归属和定义，不反序列化用户变量。组缺席、解散或配置存在分支时均不可跨项目使用。
func (s *Store) workflowChoices(owner string) ([]workflowChoice, error) {
	rows, err := s.db.Query(`SELECT p.id,p.name,v.id,v.payload FROM projects_live_items a
 JOIN projects_live_items p ON p.id=a.id OR (a.group_id<>'' AND p.group_id=a.group_id AND EXISTS(
 SELECT 1 FROM projects_groups g WHERE g.id=a.group_id AND g.recycle_pending_at IS NULL
 AND json_extract(NULLIF(g.lifecycle_json,''),'$.recycled_at') IS NULL))
 JOIN projects_run_profiles v ON v.project_id=p.id
 WHERE a.id=? ORDER BY p.id,v.profile_id,v.id`, owner)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	names := map[string]string{}
	var versions []script.Revision
	for rows.Next() {
		var id, name, key string
		var raw []byte
		if err := rows.Scan(&id, &name, &key, &raw); err != nil {
			return nil, err
		}
		v, err := decodeRunProfile("run_profile", key, raw)
		if err != nil || v.ProjectID != id {
			return nil, errScriptChanged
		}
		versions = append(versions, v)
		names[id] = name
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	options := []workflowChoice{}
	for len(versions) > 0 {
		n := 1
		for n < len(versions) && versions[n].ProjectID == versions[0].ProjectID && versions[n].ProfileID == versions[0].ProfileID {
			n++
		}
		heads := script.Heads(versions[:n])
		if len(heads) == 1 {
			for _, row := range versions[:n] {
				if row.ID() == heads[0] && row.Definition != nil {
					def := row.Definition
					options = append(options, workflowChoice{row.ProjectID, names[row.ProjectID], row.ProfileID, def.Name, row.ID(), def.Port, def.Timeout, def.Kind})
				}
			}
		}
		versions = versions[n:]
	}
	return options, nil
}

// resolveWorkflow 接收 owner（所属项目）、flow（便携流程），返回逐步骤配置及拓扑层次或失效引用、资源冲突错误。
// 保存时允许尚未绑定目录，预检时另按实际物理路径核对端口和输出冲突。
func (s *Store) resolveWorkflow(owner string, flow script.Workflow) (map[string]workflowChoice, [][]string, error) {
	if _, err := flow.Layers(nil); err != nil {
		return nil, nil, err
	}
	options, err := s.workflowChoices(owner)
	if err != nil {
		return nil, nil, err
	}
	choices := map[string]workflowChoice{}
	resources := map[string]script.Resource{}
	for _, step := range flow.Steps {
		project := step.Project
		if project == "" {
			project = owner
		}
		for _, choice := range options {
			if choice.Project != project || choice.Profile != step.Profile {
				continue
			}
			choices[step.Key] = choice
			resources[step.Key] = script.Resource{Profile: project + "/" + step.Profile, Port: choice.Port, Service: choice.Kind == "service"}
			break
		}
	}
	layers, err := flow.Layers(resources)
	return choices, layers, err
}

// workflowVersion 接收 owner（项目）、id（工作流）、version（用户看到的版本），返回唯一可用定义或冲突错误。
// 通过同一快照检查当前分支，禁止历史版本、未合并分支和删除记录取得执行权。
func (s *Store) workflowVersion(owner, id, version string) (script.Workflow, error) {
	if owner == "" || id == "" || version == "" {
		return script.Workflow{}, errScriptChanged
	}
	// 流程可能仅引用其他项目，逐步读取配置无法发现所属项目被归档。
	// 每次派发前独立只读查询，不持事务等待 Git 或外部命令，归档和回收都阻断后续步骤。
	var archived bool
	if err := s.db.QueryRow("SELECT archived FROM projects_live_items WHERE id=?", owner).Scan(&archived); err != nil || archived {
		return script.Workflow{}, errScriptChanged
	}
	rows, err := readRevisions(s.db, owner, id, "workflow")
	if err != nil {
		return script.Workflow{}, err
	}
	if slices.Equal(script.Heads(rows), []string{version}) {
		for _, v := range rows {
			if v.ID() == version && v.Flow != nil {
				return *v.Flow, nil
			}
		}
	}
	return script.Workflow{}, errors.New("工作流已变化或存在多个版本，请先核对")
}

// workflowOutputKeys 接收 dir（规范目录）和 files（已校验的相对产物名），返回路径和已有文件的设备身份键。
// 允许尚未创建的子目录，拒绝已有的链接或特殊文件。两个名字可能是同一文件的硬链接，单靠路径无法隔离并行写入。
func workflowOutputKeys(dir string, files []string) ([]string, error) {
	var keys []string
	for _, file := range files {
		path := filepath.Join(dir, file)
		keys = append(keys, path)
		// 从已知根逐级检查，不能跟随指向工作区外的父目录链接。未创建部分只能用路径参与冲突检测。
		current := dir
		for _, part := range strings.Split(filepath.FromSlash(file), string(filepath.Separator)) {
			current = filepath.Join(current, part)
			info, err := os.Lstat(current)
			if os.IsNotExist(err) {
				break
			}
			if err != nil || current != path && !info.IsDir() || current == path && !info.Mode().IsRegular() {
				return nil, errors.New("产物路径不可用、含链接或目标不是普通文件")
			}
			if current == path {
				id := workflowIdentity(info)
				if id == [2]uint64{} {
					return nil, errScriptChanged
				}
				keys = append(keys, fmt.Sprintf("inode:%d:%d", id[0], id[1]))
			}
		}
	}
	return keys, nil
}

// workflowArtifacts 接收 ctx（取消信号）、dir（物理目录）、files（声明的相对文件），返回内容摘要或检查错误。
// 只读取显式声明的普通文件，单项最多 64 MiB。链接、并发替换、大小或修改时间变化均不得产生可复用回执。
func workflowArtifacts(ctx context.Context, dir string, files []string) (string, error) {
	if len(files) == 0 {
		return "", nil
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", errors.New("无法打开步骤目录")
	}
	defer root.Close()
	var hashes []string
	for _, file := range files {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		digest, err := workflowFileHash(ctx, root, file)
		if err != nil {
			return "", fmt.Errorf("无法核对文件 %s，请检查类型、大小和读取权限", file)
		}
		hashes = append(hashes, file, digest)
	}
	return partialDigest(hashes)
}

// workflowFileHash 按 ctx（取消）、root（受限根）和 name（规范相对文件）返回单文件摘要或读取错误。
// 分块检查取消，使用不跟随链接的只读打开，不将文件内容、绝对路径或系统错误写入检查点。
func workflowFileHash(ctx context.Context, root *os.Root, name string) (string, error) {
	const maxBytes = 64 << 20
	path := filepath.Join(root.Name(), name)
	actual, err := filepath.EvalSymlinks(path)
	if err != nil || actual != path {
		return "", errScriptChanged
	}
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !before.Mode().IsRegular() || before.Size() > maxBytes {
		return "", errScriptChanged
	}
	hash := sha256.New()
	for remaining := before.Size(); remaining > 0; {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		n, err := io.CopyN(hash, f, min(remaining, 1<<20))
		if err != nil {
			return "", err
		}
		remaining -= n
	}
	after, err := root.Lstat(name)
	if err != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return "", errScriptChanged
	}
	return fmt.Sprintf("%x", hash.Sum(nil)), nil
}

// workflowPreview 是执行设备展示的完整范围，不返回设备变量值和文件摘要。
type workflowPreview struct {
	Differences []string                       `json:"differences,omitempty"`
	Token       string                         `json:"token,omitempty"`
	Definition  script.Workflow                `json:"definition"`
	Layers      [][]string                     `json:"layers"`
	Tasks       map[string]profilePreview      `json:"tasks"`
	Choices     map[string]workflowChoice      `json:"choices"`
	Reuse       map[string]bool                `json:"reuse"`
	Previous    string                         `json:"previous,omitempty"`
	Services    map[string]workflowServiceView `json:"services,omitempty"`
}

// workflowPlan 保存已冻结的输入。执行前重新解析命令，临时值只随本次调度保留，不进入检查点或浏览器预览。
type workflowPlan struct {
	generation uint64
	runtime    map[string]profileRuntime
	workflowPreview
	owner, id, version string
	inputs             map[string]string
	outputs            map[string]string
	services           map[string]workflowServiceRequest
}

// workflowIdentity 接收 info（文件或目录身份），返回所在设备和索引节点，无系统身份时返回空标识。
// 仅用于本机核对，避免将目录修改时间纳入摘要导致正常构建输出使后续步骤失效。
func workflowIdentity(info os.FileInfo) [2]uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return [2]uint64{uint64(st.Dev), uint64(st.Ino)}
	}
	return [2]uint64{}
}

// workflowTask 接收 ctx（时限）、choice（已解析配置）和 options（步骤级设备输入），返回项目、审核视图、配置描述、输入摘要及错误。
// 重新检查本机变量、目录、程序和已声明输入文件，任何变化都需要重新确认。
func (m *Module) workflowTask(ctx context.Context, choice workflowChoice, options profileRuntime) (*Project, profilePreview, Script, string, error) {
	p, err := m.st.GetProject(choice.Project)
	if err != nil {
		return nil, profilePreview{}, Script{}, "", errScriptChanged
	}
	view, permit, command, err := m.resolveProfile(ctx, p, choice.Profile, choice.Version, options, choice.Kind == "service")
	if err != nil {
		return nil, view, Script{}, "", err
	}
	if view.Definition.Kind != choice.Kind {
		return nil, view, Script{}, "", errScriptChanged
	}
	// 共享预检已核实前置内容及文件身份，避免同一阶段重复读取大文件。
	return p, view, command, permit.digest, nil
}

// prepareWorkflow 接收 ctx（时限）、owner（所属项目）和 req（工作流及可选上次运行），返回冻结计划或预检错误。
// 按拓扑顺序逐项确认上次成功结果；前驱需重跑时，依赖该前驱的成功项不得单独复用。
func (m *Module) prepareWorkflow(ctx context.Context, owner string, req workflowRequest) (workflowPlan, error) {
	plan := workflowPlan{owner: owner, id: req.ID, version: req.Version, inputs: map[string]string{}, outputs: map[string]string{}, services: map[string]workflowServiceRequest{}}
	// 在读取配置、文件和服务之前冻结本机启用周期，锁不跨越任何外部调用或数据库读取。
	m.workflows.mu.Lock()
	plan.generation = m.workflows.generation
	disabled := m.workflows.paused || m.workflows.closed
	m.workflows.mu.Unlock()
	if disabled {
		return plan, errors.New("工作流调度已停用")
	}
	flow, err := m.st.workflowVersion(owner, req.ID, req.Version)
	if err != nil {
		return plan, err
	}
	choices, _, err := m.st.resolveWorkflow(owner, flow)
	if err != nil {
		return plan, err
	}
	// 按步骤键绑定用户选择。拒绝残留步骤、服务私有配置和缺少编辑基线的输入，防止把临时值交给另一配置。
	for key, options := range req.Inputs {
		if choices[key].Kind != "task" || options.Root == "" || options.Base == "" {
			return plan, errors.New("工作流的本机输入已失效，请重新选择")
		}
	}
	plan.runtime = req.Inputs
	plan.workflowPreview = workflowPreview{Definition: flow, Choices: choices, Tasks: map[string]profilePreview{}, Reuse: map[string]bool{}, Previous: req.Previous, Services: map[string]workflowServiceView{}}
	resources := map[string]script.Resource{}
	steps := map[string]script.Step{}
	for _, step := range flow.Steps {
		choice := choices[step.Key]
		_, view, command, input, err := m.workflowTask(ctx, choice, req.Inputs[step.Key])
		if err != nil {
			return plan, fmt.Errorf("步骤 %s：%w", step.Key, err)
		}
		if choice.Kind == "service" {
			request, summary, err := m.inspectWorkflowService(ctx, choice, view, command)
			if err != nil {
				return plan, fmt.Errorf("步骤 %s：%w", step.Key, err)
			}
			plan.services[step.Key], plan.Services[step.Key] = request, summary
		}
		plan.Tasks[step.Key], plan.inputs[step.Key] = view, input
		steps[step.Key] = step
		resource := script.Resource{Profile: choice.Project + "/" + choice.Profile, Port: view.Port, Service: choice.Kind == "service"}
		resource.Outputs, err = workflowOutputKeys(view.Dir, step.Outputs)
		if err != nil {
			return plan, fmt.Errorf("步骤 %s：%w", step.Key, err)
		}
		resources[step.Key] = resource
	}
	plan.Layers, err = flow.Layers(resources)
	if err != nil || req.Previous == "" {
		return plan, err
	}
	prior, err := m.workflowHistory(owner, req.Previous)
	if err != nil || prior.Flow != req.ID || prior.Version != req.Version || prior.Active {
		return plan, errors.New("历史执行仍在进行或定义已变化，请重新选择")
	}
	for _, layer := range plan.Layers {
		for _, key := range layer {
			step := steps[key]
			old, ok := prior.Steps[key]
			if !ok || old.Project != plan.Choices[key].Project {
				return plan, errScriptChanged
			}
			// 服务始终从当前所有者重新取得回执。历史检查点不含停止权，续办也不能跳过健康核对。
			if step.ReadySeconds > 0 {
				continue
			}
			// 丢失启动回执时没有可供事后核对的身份。即使用户稍后重试，也不能把缺失信息解释为任务已退出。
			if old.missingProcessReceipt() {
				return plan, fmt.Errorf("步骤 %s 的进程状态无法确认，未保存启动回执，不能从此记录续办。请先核对本机进程和产物", key)
			}
			// 有进程号时只核对存活状态。进程组退出后可再次预检，任何历史记录都不能恢复停止权。
			if old.PID > 0 && workflowProcessPresent(old.PID) {
				return plan, fmt.Errorf("步骤 %s 的进程状态无法确认，请先核对", key)
			}
			eligible := (old.State == "success" || old.State == "reused") && old.Input == plan.inputs[key] && old.Output != "" && len(plan.Tasks[key].Definition.Files) > 0
			for _, parent := range step.Needs {
				eligible = eligible && plan.Reuse[parent]
			}
			if !eligible {
				continue
			}
			digest, err := workflowArtifacts(ctx, plan.Tasks[key].Dir, step.Outputs)
			if err == nil && digest == old.Output {
				plan.Reuse[key] = true
				plan.outputs[key] = digest
			}
		}
	}
	return plan, nil
}
