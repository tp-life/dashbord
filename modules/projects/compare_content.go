// 文件比较只使用经清单核对的对象。内容被限制在内存或本机私有临时目录中，渲染结果不能作为暂存或写入补丁。
package projects

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"

	"dashbord/modules/projects/domain/repository"
	_ "golang.org/x/image/webp"
)

const (
	sourceMaximum     = 4 << 20
	comparePatchLimit = 1 << 20
	compareLineLimit  = 12000
)

// compareObject 属于左侧或右侧的单份文件。不存在和零字节文件必须区分，只有普通文件允许提取内容。
type compareObject struct {
	fileID   [2]uint64
	Mode     string       `json:"mode"`
	Object   string       `json:"object,omitempty"`
	Modified int64        `json:"modified,omitempty"`
	Size     int64        `json:"size"`
	Kind     string       `json:"kind,omitempty"`
	Digest   string       `json:"digest,omitempty"`
	Image    *sourceImage `json:"image,omitempty"`
}

// sourceImage 仅交付可识别的栅格图片，浏览器不直接访问路径，也不把仓库中的 SVG 或 HTML 当网页展示。
type sourceImage struct {
	Width  int    `json:"width"`
	Height int    `json:"height"`
	Format string `json:"format"`
	Data   string `json:"data"`
}

// compareDetail 的补丁只提供只读显示，超限时另行标识，不生成任何可写的操作授权。
type compareDetail struct {
	compareItem
	Patch     string `json:"patch,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
	Deferred  bool   `json:"deferred,omitempty"`
	Reason    string `json:"reason,omitempty"`
}

// regular 无参数，返回 Git 模式是否表示可读的普通文件，无副作用或错误。
func (o compareObject) regular() bool { return o.Mode == "100644" || o.Mode == "100755" }

// compareStat 输入 root（规范化根目录）、name（仓库相对路径），返回文件状态或越界错误。
// 检查每一层，避免把提交内名称映射到链接目标、设备文件或工作树外部。真正读取时再次使用受限根目录。
func compareStat(root, name string) (os.FileInfo, error) {
	if name == "" || repository.CheckSourcePath(name) != nil || !filepath.IsLocal(filepath.FromSlash(name)) {
		return nil, errCompareChanged
	}
	path := root
	var info os.FileInfo
	var err error
	for _, part := range strings.Split(name, "/") {
		path = filepath.Join(path, part)
		info, err = os.Lstat(path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, errCompareChanged
		}
	}
	if info == nil || !info.Mode().IsRegular() {
		return nil, errCompareChanged
	}
	return info, nil
}

// readCompareWorktree 接收 root 和 name（项目内文件）、size 和 modified（清单字节数和修改时刻）。
// 返回受限的本机内容，读取前后任一状态变化、路径替换、链接或超限均拒绝。只读磁盘，不依赖数据库锁。
func readCompareWorktree(root, name string, size, modified int64) ([]byte, error) {
	return readComparedFile(root, name, size, modified, [2]uint64{})
}

// readComparedFile 接收 root、name（string，根目录和相对文件）、size、modified（int64，文件长度和纳秒时间）
// 及 expected（设备号与文件号，零值表示没有跨请求基线），返回文件字节或漂移错误。用同一文件句柄核对打开前后的身份。
func readComparedFile(root, name string, size, modified int64, expected [2]uint64) ([]byte, error) {
	before, err := compareStat(root, name)
	if err != nil || expected != [2]uint64{} && workflowIdentity(before) != expected || size < 0 || size > sourceMaximum || before.Size() != size || before.ModTime().UnixNano() != modified {
		return nil, errCompareChanged
	}
	f, err := os.OpenInRoot(root, filepath.FromSlash(name))
	if err != nil {
		return nil, errCompareChanged
	}
	defer f.Close()
	current, err := f.Stat()
	if err != nil || !current.Mode().IsRegular() || !os.SameFile(before, current) {
		return nil, errCompareChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, size+1))
	if err != nil || int64(len(data)) != size {
		return nil, errCompareChanged
	}
	after, err := compareStat(root, name)
	if err != nil || !os.SameFile(before, after) || after.Size() != size || after.ModTime() != before.ModTime() {
		return nil, errCompareChanged
	}
	return data, nil
}

// inspectImage 输入 raw（受限原始文件），返回栅格图预览，无法识别、尺寸不合理或非白名单格式时返回空值。
// 先读文件头，再限制像素总数，避免后端为大图解码全部像素。媒体类型由内容决定，不能由扩展名覆盖。
func inspectImage(raw []byte) *sourceImage {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > 16384 || cfg.Height > 16384 || cfg.Width*cfg.Height > 16000000 {
		return nil
	}
	switch format {
	case "png", "jpeg", "gif", "webp":
	default:
		return nil
	}
	return &sourceImage{Width: cfg.Width, Height: cfg.Height, Format: format, Data: "data:image/" + format + ";base64," + base64.StdEncoding.EncodeToString(raw)}
}

// compareDigest 输入 raw（文件完整字节），返回本机编辑器定位校验值，无异常。不把摘要视为读取权限或写入授权。
func compareDigest(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// measure 输入 ctx（限时上下文）、root（根目录），返回元数据错误。大文件在用户确认加载前只读取大小和类型。
func (o *compareObject) measure(ctx context.Context, root string) error {
	switch {
	case o.Mode == "000000":
		o.Kind = "missing"
		o.Object = ""
	case !o.regular():
		o.Kind = "special"
	case o.Object != "":
		raw, err := sourceGit(ctx, root, "cat-file", "-s", o.Object)
		if err != nil {
			return err
		}
		size, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		if err != nil || size < 0 {
			return errCompareChanged
		}
		o.Size = size
	}
	return nil
}

// content 接收 ctx（请求上下文）、root（根目录）和 path（清单路径），返回一侧的完整文件字节或漂移错误。
// 比较按实际字节进行，不执行外部转换。文本行定位使用完整内容摘要，不能依据行号猜测当前磁盘版本。
func (o *compareObject) content(ctx context.Context, root, path string) ([]byte, error) {
	if o.Kind == "missing" {
		return nil, nil
	}
	if !o.regular() || o.Size > sourceMaximum {
		return nil, errCompareChanged
	}
	var raw []byte
	var err error
	if o.Object == "" {
		raw, err = readComparedFile(root, path, o.Size, o.Modified, o.fileID)
	} else {
		raw, err = sourceGit(ctx, root, "cat-file", "blob", o.Object)
	}
	if err != nil || int64(len(raw)) != o.Size {
		return nil, errCompareChanged
	}
	o.Digest = compareDigest(raw)
	if img := inspectImage(raw); img != nil {
		o.Kind = "image"
		o.Image = img
	} else if !utf8.Valid(raw) || bytes.IndexByte(raw, 0) >= 0 {
		o.Kind = "binary"
	} else {
		o.Kind = "text"
	}
	return raw, nil
}

// readCompareDetail 接收 ctx（请求上下文）、root（项目根）、item（已核对路径）及 large（是否主动加载大文件），返回显式只读的差异或读取错误。
// 两侧均已量取后才决定是否读取正文，确保大文件不会因另一侧较小而自动展开。非文本不参与行级补丁。
func readCompareDetail(ctx context.Context, root string, item compareItem, large bool) (*compareDetail, error) {
	d := &compareDetail{compareItem: item}
	if d.Status == "U" {
		d.Reason = "索引尚有冲突，请在变更页核对各方内容"
		return d, nil
	}
	for _, side := range []*compareObject{&d.Left, &d.Right} {
		if err := side.measure(ctx, root); err != nil {
			return nil, err
		}
	}
	size := max(d.Left.Size, d.Right.Size)
	switch {
	case d.Left.Kind == "special" || d.Right.Kind == "special":
		d.Reason = "链接、子模块或特殊类型仅显示对象和模式"
		return d, nil
	case size > sourceMaximum:
		d.Reason = "文件超过按需加载上限，请在本机查看"
		return d, nil
	case size > sourceLimit && !large:
		d.Deferred = true
		return d, nil
	}
	a, err := d.Left.content(ctx, root, d.Path)
	if err != nil {
		return nil, err
	}
	b, err := d.Right.content(ctx, root, d.Path)
	if err != nil {
		return nil, err
	}
	if d.Left.Image != nil || d.Right.Image != nil {
		return d, nil
	}
	if d.Left.Kind == "binary" || d.Right.Kind == "binary" {
		d.Reason = "二进制或非 UTF-8 文件，仅显示元数据"
		return d, nil
	}
	if bytes.Equal(a, b) {
		d.Reason = "正文相同，请核对文件存在状态与权限模式"
		return d, nil
	}
	d.Patch, d.Truncated, err = compareText(ctx, a, b)
	return d, err
}

// compareText 接收 ctx（限时上下文）和 a、b（完整文本快照），返回统一差异、截断标识和错误。
// 私有临时目录仅保存已读快照，固定文件名避免路径解释。独立 Git 比较不再读取工作树，不应用项目过滤器、外部差异工具或用户配置。
// 进程退出码 1 表示存在差异。超出任一输出上限时只保留完整行，始终释放管道和临时目录。
func compareText(ctx context.Context, a, b []byte) (string, bool, error) {
	dir, err := os.MkdirTemp("", "dashbord-compare-")
	if err != nil {
		return "", false, errors.New("无法准备临时比较目录")
	}
	defer os.RemoveAll(dir)
	for name, content := range map[string][]byte{"base": a, "target": b} {
		if err = os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			return "", false, errors.New("无法准备只读比较快照")
		}
	}
	cmd := exec.CommandContext(ctx, "git", "diff", "--no-index", "--no-color", "--no-ext-diff", "--no-textconv", "--text", "-U3", "--", "base", "target")
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CEILING_DIRECTORIES=" + filepath.Dir(dir)}
	// 用户取消或输出越界时，辅助进程也必须释放管道，否则主进程退出后读取仍可能阻塞。
	isolateCheckProcess(cmd)
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return "", false, err
	}
	if err = cmd.Start(); err != nil {
		return "", false, err
	}
	data, readErr := io.ReadAll(io.LimitReader(pipe, comparePatchLimit+1))
	cut := len(data) > comparePatchLimit
	if cut || readErr != nil {
		_ = pipe.Close()
		_ = cmd.Cancel()
	}
	waitErr := cmd.Wait()
	var exit *exec.ExitError
	if readErr != nil || ctx.Err() != nil || !cut && waitErr != nil && (!errors.As(waitErr, &exit) || exit.ExitCode() != 1) {
		return "", false, errors.New("生成差异失败或超时，请在本机查看")
	}
	if cut {
		data = data[:bytes.LastIndexByte(data, '\n')+1]
	}
	if i := bytes.Index(data, []byte("\n@@ ")); i >= 0 {
		data = data[i+1:]
	} else {
		return "", cut, nil
	}
	lines := 0
	for i, ch := range data {
		if ch == '\n' {
			lines++
			if lines == compareLineLimit && i+1 < len(data) {
				return string(data[:i+1]), true, nil
			}
		}
	}
	return string(data), cut, nil
}
