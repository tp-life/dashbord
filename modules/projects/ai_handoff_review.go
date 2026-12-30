// 交接回报的本机复核以起点到当前提交的净差异为准。只有用户逐项点击时才读补丁，不进入模型、持久化、同步或备份。
package projects

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"unicode/utf8"

	"dashbord/modules/hostkit/safetext"
	"dashbord/modules/projects/domain/disclosure"
)

// handoffChange 描述一条可显示的净变化。普通文件可以进一步核对，符号链接和子模块不能读取补丁。
type handoffChange struct {
	Path     string `json:"path"`
	Kind     string `json:"kind"`
	Reported bool   `json:"reported"`
	Readable bool   `json:"readable"`
	Outside  bool   `json:"outside,omitempty"`
}

// handoffReview 同时保留代理声明和本机证据。未匹配表示未在所示范围找到，不能据此推断文件从未被修改。
type handoffReview struct {
	Level       string                   `json:"level"`
	TreeVersion string                   `json:"tree_version"`
	Report      disclosure.HandoffResult `json:"report"`
	Head        string                   `json:"head"`
	Files       []string                 `json:"files"`
	Changes     []handoffChange          `json:"changes"`
	Unmatched   []string                 `json:"unmatched"`
	// 只标出可见净变化及未匹配的自报项。范围随复核版本一起绑定，但不能替用户判断变更是否合理。
	Directories   disclosure.HandoffDirectories `json:"directories,omitempty"`
	OutsideClaims []string                      `json:"outside_claims,omitempty"`
	Hidden        bool                          `json:"hidden"`
	Commits       []string                      `json:"commits"`
	Revision      string                        `json:"revision"`
}

// handoffChanges 接收 raw（Git 原始零分隔差异）及 report（已检查的回报），返回对照清单或格式错误。
// 关闭重命名推断后，每项严格对应一个路径。过滤或超限的路径既不返回，也不能被猜测后请求其补丁。
func handoffChanges(raw []byte, report disclosure.HandoffResult) (handoffReview, error) {
	view := handoffReview{Report: report, Files: []string{}, Changes: []handoffChange{}, Unmatched: []string{}}
	claimed := map[string]bool{}
	for _, file := range report.Files {
		claimed[file] = true
	}
	for len(raw) > 0 {
		header, rest, ok := bytes.Cut(raw, []byte{0})
		path, tail, complete := bytes.Cut(rest, []byte{0})
		fields := strings.Fields(string(header))
		if !ok || !complete || len(path) == 0 || len(fields) != 5 || !strings.HasPrefix(fields[0], ":") || len(fields[4]) != 1 || !strings.Contains("ADMT", fields[4]) {
			return handoffReview{}, errors.New("无法核对交接文件清单")
		}
		raw = tail
		name := string(path)
		if len(view.Files) >= 200 || !disclosure.AllowedPath(name) {
			view.Hidden = true
			continue
		}
		// 文件改成目录时 Git 路径匹配可能包括其子项，读取补丁时还会复核实际返回的文件数。
		readable := ordinaryGitSide(fields[0][1:]) && ordinaryGitSide(fields[1])
		view.Files = append(view.Files, name)
		view.Changes = append(view.Changes, handoffChange{Path: name, Kind: fields[4], Reported: claimed[name], Readable: readable})
		delete(claimed, name)
	}
	// 保留代理报告顺序，不暴露被本机路径过滤器排除的其他条目。
	for _, file := range report.Files {
		if claimed[file] {
			view.Unmatched = append(view.Unmatched, file)
		}
	}
	return view, nil
}

// ordinaryGitSide 接收 mode（Git 文件模式），返回是否为普通文件或增删时的缺失端，无异常。
func ordinaryGitSide(mode string) bool {
	return mode == "000000" || mode == "100644" || mode == "100755"
}

// 已获准的普通文件可能仍无可读文本。此错误只用于返回本机复核提示，不能扩大所选路径。
var errHandoffPatchUnavailable = errors.New("未能读取单个完整文本补丁，请在本机核对文件内容和权限")

// handoffPatch 接收 ctx（限时上下文）、tree（核实的工作树）、review（当前回报）和 file（单条已展示路径）。
// 返回过滤后的纯文本或拒绝原因。使用清单中的字面路径，禁用 Git 替换对象、外部程序与文本转换，禁止执行回报内容。
func handoffPatch(ctx context.Context, tree taskTree, review handoffReview, file string) (string, error) {
	for _, item := range review.Changes {
		if !item.Readable || item.Path != file {
			continue
		}
		raw, err := readAIGit(ctx, tree.Path, "--no-replace-objects", "--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-renames", "--no-color", "--ignore-submodules=none", "--unified=3", review.Report.Base, tree.Head, "--", item.Path)
		if err != nil || len(raw) > 128<<10 || !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 || !bytes.HasPrefix(raw, []byte("diff --git ")) || bytes.Contains(raw, []byte("\ndiff --git ")) {
			return "", errHandoffPatchUnavailable
		}
		// 只允许常规文本补丁。二进制、纯模式变化等无法形成正文时提示回仓库核实，不能展示为空变更。
		if !bytes.Contains(raw, []byte("\n@@ ")) {
			return "", errHandoffPatchUnavailable
		}
		// 保留增删标记，但不能让删除行开头的减号改变本机绝对路径的匹配边界。先整段排除密钥块，再按变更行复核。
		lines := strings.Split(safetext.Clean(string(raw)), "\n")
		for i, line := range lines {
			if len(line) > 0 && (line[0] == '-' || line[0] == '+' || line[0] == ' ') {
				lines[i] = line[:1] + safetext.Clean(line[1:])
			}
		}
		return strings.Join(lines, "\n"), nil
	}
	return "", errors.New("请选择清单中可核对的普通文件")
}
