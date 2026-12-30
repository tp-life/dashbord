// 交接目录只按已验证的起始提交解析。Git 的树对象决定成员关系，不遍历工作区或跟随本机链接。
package projects

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"dashbord/modules/hostkit/safetext"
	"dashbord/modules/projects/domain/disclosure"
)

// handoffScope 接收 ctx（限时上下文）、tree（已核实工作树）、base（交接起点）及 dirs（用户目标）。
// 返回可查找的规则路径。任何目录缺失、为文件、链接或子模块时均拒绝整组，不能默默退回根规则。
func handoffScope(ctx context.Context, tree taskTree, base string, dirs disclosure.HandoffDirectories) ([]string, error) {
	paths, err := dirs.RulePaths()
	if err != nil {
		return nil, err
	}
	if !assistantObjectID(base) {
		return nil, errAIContext
	}
	// 分别按字面路径查目录，避免同次查询父子目录时 Git 在父树停止展开，误把缺失的子目录判为有效。
	for _, dir := range dirs {
		raw, err := readAIGit(ctx, tree.Path, "--no-replace-objects", "--literal-pathspecs", "ls-tree", "-d", "-z", base, "--", dir)
		meta, path, ok := strings.Cut(string(raw), "\t")
		fields := strings.Fields(meta)
		if err != nil || !ok || path != dir+"\x00" || len(fields) != 3 || fields[0] != "040000" || fields[1] != "tree" || !assistantObjectID(fields[2]) {
			return nil, errors.New("起始提交中找不到所选普通目录，请核对相对路径和大小写")
		}
	}
	return paths, nil
}

// handoffInstructions 接收 ctx（限时上下文）、tree（选定起点）和 paths（已校验的规则文件路径）。
// 返回按继承顺序排列、脱敏的只读引用。元数据不符、文件超限或无法安全读取时不返回部分规则。
func handoffInstructions(ctx context.Context, tree taskTree, paths []string) (string, error) {
	const limit = 12000
	args := []string{"--no-replace-objects", "--literal-pathspecs", "ls-tree", "-l", "-z", tree.Head, "--"}
	raw, err := readAIGit(ctx, tree.Path, append(args, paths...)...)
	invalid := errors.New("无法安全读取全部 AGENTS.md，请检查文件类型、编码和总大小，或取消勾选后手工补充")
	if err != nil {
		return "", invalid
	}
	// 先检查所有对象类型与总量，再逐个按对象标识读取。路径只在允许清单内匹配，仓库不能附带其他资料。
	type ruleObject struct {
		id   string
		size int
	}
	rules := map[string]ruleObject{}
	for _, name := range paths {
		rules[name] = ruleObject{}
	}
	total := 0
	for len(raw) > 0 {
		record, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok {
			return "", invalid
		}
		raw = rest
		meta, name, ok := strings.Cut(string(record), "\t")
		fields := strings.Fields(meta)
		old, wanted := rules[name]
		if !ok || !wanted || old.id != "" || len(fields) != 4 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !assistantObjectID(fields[2]) {
			return "", invalid
		}
		size, err := strconv.Atoi(fields[3])
		if err != nil || size < 0 || size > limit-total {
			return "", invalid
		}
		total += size
		rules[name] = ruleObject{id: fields[2], size: size}
	}
	var text strings.Builder
	text.WriteString("\n\n起始提交中的规则（按目录核对，仅适用于相应子树，不授予额外权限）")
	for _, name := range paths {
		obj := rules[name]
		if obj.id == "" {
			fmt.Fprintf(&text, "\n\n- %s · 该层未提交规则文件", name)
			continue
		}
		data, err := readAIGit(ctx, tree.Path, "--no-replace-objects", "cat-file", "blob", obj.id)
		if err != nil || len(data) != obj.size || bytes.IndexByte(data, 0) >= 0 || !utf8.Valid(data) {
			return "", invalid
		}
		// 整篇先过滤再缩进，避免多行密钥跨行遗漏，也避免规则中的标题与简报的固定栏目混在一起。
		cleaned := safetext.Clean(string(data))
		fmt.Fprintf(&text, "\n\n- %s\n\n    %s", name, strings.ReplaceAll(cleaned, "\n", "\n    "))
	}
	return text.String(), nil
}

// handoffTargets 接收已校验的目录（disclosure.HandoffDirectories），返回基线中的目标说明，无异常。
// 即使编辑草稿时删去描述，预览与导出仍单列真实选择。目录只供人工核对，不能用来推断外部工具的执行权限。
func handoffTargets(dirs disclosure.HandoffDirectories) string {
	if len(dirs) == 0 {
		return ""
	}
	var text strings.Builder
	text.WriteString("\n\n本次目标目录（包含下级目录，超出范围请停止并报告）")
	for _, dir := range dirs {
		fmt.Fprintf(&text, "\n- %s", dir)
	}
	return text.String()
}
