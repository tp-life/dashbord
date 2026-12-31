// 从本机工作树读取 CI 定义。列表、模板与单文件编辑共用目录及文件校验，避免不同入口对链接处理不一致。
package projects

import (
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Workflows are read from the working tree: what exists, its triggers, jobs and manual-run inputs
// need no GitHub access. Only run history, status and logs come from the API.

// DispatchInput is one workflow_dispatch input.
type DispatchInput struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Default     string   `json:"default,omitempty"`
	Type        string   `json:"type"` // string | boolean | choice | number | environment
	Options     []string `json:"options,omitempty"`
}

// LocalWorkflow is a workflow file in the working tree.
type LocalWorkflow struct {
	Path         string          `json:"path"` // .github/workflows/go.yml
	File         string          `json:"file"` // go.yml (also accepted by the API as a workflow id)
	Name         string          `json:"name"`
	Triggers     []string        `json:"triggers"`
	Branches     []string        `json:"branches,omitempty"` // push branch filters
	Tags         []string        `json:"tags,omitempty"`     // push tag filters (release workflows)
	Schedules    []string        `json:"schedules,omitempty"`
	Jobs         []string        `json:"jobs"`
	Dispatchable bool            `json:"dispatchable"`
	Inputs       []DispatchInput `json:"inputs,omitempty"`
	Error        string          `json:"error,omitempty"` // YAML that does not parse
}

// localWorkflows 接收 dir（string，工作树路径），返回按路径排序的本地工作流。
// 目录不可用时返回空列表，跳过无法完整读取的文件，避免在项目概览泄露本机路径。
func localWorkflows(dir string) []LocalWorkflow {
	out := []LocalWorkflow{}
	if strings.TrimSpace(dir) == "" {
		return out
	}
	root, err := openCIDirectory(dir, nil)
	if err != nil {
		return out
	}
	defer root.Close()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return out
	}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !(strings.HasSuffix(n, ".yml") || strings.HasSuffix(n, ".yaml")) {
			continue
		}
		raw, err := readCIFile(root, n)
		if err != nil {
			continue
		}
		out = append(out, parseWorkflow(n, raw))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

func parseWorkflow(file string, raw []byte) LocalWorkflow {
	lw := LocalWorkflow{Path: workflowsDir + "/" + file, File: file, Name: file, Triggers: []string{}, Jobs: []string{}}
	var doc struct {
		Name string               `yaml:"name"`
		On   yaml.Node            `yaml:"on"`
		Jobs map[string]yaml.Node `yaml:"jobs"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		lw.Error = "YAML 解析失败：" + err.Error()
		return lw
	}
	if doc.Name != "" {
		lw.Name = doc.Name
	}
	for id, j := range doc.Jobs {
		var job struct {
			Name string `yaml:"name"`
		}
		_ = j.Decode(&job)
		if job.Name != "" && job.Name != id {
			id += "（" + job.Name + "）"
		}
		lw.Jobs = append(lw.Jobs, id)
	}
	sort.Strings(lw.Jobs)

	on := doc.On
	switch on.Kind {
	case yaml.ScalarNode: // on: push
		lw.Triggers = append(lw.Triggers, on.Value)
	case yaml.SequenceNode: // on: [push, pull_request]
		for _, n := range on.Content {
			lw.Triggers = append(lw.Triggers, n.Value)
		}
	case yaml.MappingNode:
		for i := 0; i+1 < len(on.Content); i += 2 {
			key, val := on.Content[i].Value, on.Content[i+1]
			lw.Triggers = append(lw.Triggers, key)
			switch key {
			case "push":
				var f struct {
					Branches []string `yaml:"branches"`
					Tags     []string `yaml:"tags"`
				}
				_ = val.Decode(&f)
				lw.Branches, lw.Tags = f.Branches, f.Tags
			case "schedule":
				var cron []struct {
					Cron string `yaml:"cron"`
				}
				_ = val.Decode(&cron)
				for _, c := range cron {
					lw.Schedules = append(lw.Schedules, c.Cron)
				}
			case "workflow_dispatch":
				lw.Inputs = dispatchInputs(val)
			}
		}
	}
	for _, t := range lw.Triggers {
		if t == "workflow_dispatch" {
			lw.Dispatchable = true
		}
	}
	if lw.Error == "" && len(doc.Jobs) == 0 {
		lw.Error = "没有定义 jobs"
	}
	return lw
}

func dispatchInputs(n *yaml.Node) []DispatchInput {
	var wd struct {
		Inputs yaml.Node `yaml:"inputs"`
	}
	if n.Kind != yaml.MappingNode || n.Decode(&wd) != nil || wd.Inputs.Kind != yaml.MappingNode {
		return nil
	}
	var out []DispatchInput
	c := wd.Inputs.Content
	for i := 0; i+1 < len(c); i += 2 { // keep the file's order
		var in struct {
			Description string    `yaml:"description"`
			Required    bool      `yaml:"required"`
			Default     yaml.Node `yaml:"default"`
			Type        string    `yaml:"type"`
			Options     []string  `yaml:"options"`
		}
		_ = c[i+1].Decode(&in)
		if in.Type == "" {
			in.Type = "string"
		}
		out = append(out, DispatchInput{Name: c[i].Value, Description: in.Description, Required: in.Required, Default: in.Default.Value, Type: in.Type, Options: in.Options})
	}
	return out
}

// validWorkflowFile checks a file name for .github/workflows/.
func validWorkflowFile(name string) error {
	if name == "" || strings.ContainsAny(name, `/\`) || strings.HasPrefix(name, ".") || !(strings.HasSuffix(name, ".yml") || strings.HasSuffix(name, ".yaml")) {
		return fmt.Errorf("文件名无效：%q（例如 ci.yml）", name)
	}
	return nil
}

// checkWorkflowYAML rejects content that would not parse as a workflow.
func checkWorkflowYAML(content string) error {
	lw := parseWorkflow("x.yml", []byte(content))
	if lw.Error != "" {
		return fmt.Errorf("%s", lw.Error)
	}
	if len(lw.Triggers) == 0 {
		return fmt.Errorf("缺少 on: 触发条件")
	}
	return nil
}
