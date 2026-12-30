// 项目助手只在用户选择行范围后读取提交里的 README.md。工作树文件、远端回退和通用阅读缓存均不参与授权。
package projects

import (
	"context"
	"strconv"
	"strings"
	"time"

	"dashbord/modules/projects/domain/disclosure"
)

// readAssistantReadme 接收 ctx（限时上下文）、dir（绑定根目录）、head（完整提交）和 selection（用户指定行范围）。
// 返回该提交的文档摘录或统一来源错误。只按固定路径核实普通文件，随后按对象标识读取，避免跟随链接或打开其他文件。
func readAssistantReadme(ctx context.Context, dir, head string, selection disclosure.ReadmeRange) (assistantSource, error) {
	tree, err := readAIGit(ctx, dir, "--no-replace-objects", "ls-tree", "-z", head, "--", "README.md")
	meta, name, ok := strings.Cut(string(tree), "\t")
	fields := strings.Fields(meta)
	if err != nil || !ok || name != "README.md\x00" || len(fields) != 3 || (fields[0] != "100644" && fields[0] != "100755") || fields[1] != "blob" || !assistantObjectID(fields[2]) {
		return assistantSource{}, errAIContext
	}
	raw, err := readAIGit(ctx, dir, "--no-replace-objects", "cat-file", "blob", fields[2])
	if err != nil {
		return assistantSource{}, errAIContext
	}
	text, err := selection.Extract(raw)
	if err != nil {
		return assistantSource{}, errAIContext
	}
	// 提交时间只表示此次读取的文档版本所在快照。无需读取提交标题、作者、正文或任何工作树修改时间。
	stamp, err := readAIGit(ctx, dir, "--no-replace-objects", "log", "-1", "--format=%ct", "--no-notes", "--no-patch", head, "--")
	if err != nil {
		return assistantSource{}, errAIContext
	}
	seconds, err := strconv.ParseInt(strings.TrimSpace(string(stamp)), 10, 64)
	if err != nil || seconds < 0 || seconds > 253402300799 {
		return assistantSource{}, errAIContext
	}
	return assistantSource{Kind: "readme", ID: head, Text: text, Updated: time.Unix(seconds, 0).UTC()}, nil
}
