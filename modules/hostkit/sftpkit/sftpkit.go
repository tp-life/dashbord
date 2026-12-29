// Package sftpkit 提供可复用的 SFTP 路径校验、目录浏览、文件读写、搜索、上传与安全删除能力，
// 供部署模块与远程访问模块共享，避免业务模块之间产生跨模块包引用。
package sftpkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/pkg/sftp"
)

const (
	// MaxReadBytes 为在线文本查看/编辑的默认文件大小上限（2 MiB）。
	MaxReadBytes = 2 * 1024 * 1024
	// MaxUploadBytes 为单次流式上传的大小上限（512 MiB）。
	MaxUploadBytes = 512 << 20
	// DefaultMaxSearchResults 为目录搜索的默认返回条数上限。
	DefaultMaxSearchResults = 200
	// DefaultMaxSearchDepth 为目录搜索的默认最大遍历深度。
	DefaultMaxSearchDepth = 6
)

// ErrVersionConflict 表示在线写入文件时远端文件已被其他操作修改（修改时间或大小不匹配）。
var ErrVersionConflict = errors.New("远端文件已被外部修改，请刷新后合并再保存")

// Entry 描述单个远端文件或目录条目。
type Entry struct {
	Name      string `json:"name"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Mode      string `json:"mode"`
	Perm      string `json:"perm"`
	ModTime   string `json:"mod_time"`
	IsDir     bool   `json:"is_dir"`
	IsSymlink bool   `json:"is_symlink"`
	Type      string `json:"type"` // dir | file | symlink
}

// ListResult 描述目录浏览结果。
type ListResult struct {
	Path    string  `json:"path"`
	Parent  string  `json:"parent"`
	Home    string  `json:"home"`
	Entries []Entry `json:"entries"`
}

// ReadResult 描述在线文本读取结果，包含用于冲突检测的 version（由修改时间与大小构成）。
type ReadResult struct {
	Path    string `json:"path"`
	Name    string `json:"name"`
	Size    int    `json:"size"`
	Mode    string `json:"mode"`
	Perm    string `json:"perm"`
	ModTime string `json:"mod_time"`
	Version string `json:"version"`
	Content string `json:"content"`
}

// WriteOptions 控制在线文本保存行为。
type WriteOptions struct {
	Path            string
	Content         string
	Backup          bool
	ExpectedVersion string // 非空时校验远端当前 version，不一致则返回 ErrVersionConflict
	MaxBytes        int
}

// WriteResult 描述在线文本写入结果。
type WriteResult struct {
	Path     string `json:"path"`
	Size     int    `json:"size"`
	Perm     string `json:"perm"`
	ModTime  string `json:"mod_time"`
	Version  string `json:"version"`
	BackedUp bool   `json:"backed_up"`
}

// UploadItem 描述单个成功上传的文件。
type UploadItem struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// OnlyReader 屏蔽底层 io.Reader 的 WriterTo 实现，使 pkg/sftp 走 64 并发管道写路径。
type OnlyReader struct {
	io.Reader
}

var protectedRoots = map[string]bool{
	"/":             true,
	"/bin":          true,
	"/boot":         true,
	"/dev":          true,
	"/etc":          true,
	"/home":         true,
	"/lib":          true,
	"/lib64":        true,
	"/opt":          true,
	"/proc":         true,
	"/root":         true,
	"/run":          true,
	"/sbin":         true,
	"/srv":          true,
	"/sys":          true,
	"/tmp":          true,
	"/usr":          true,
	"/var":          true,
	"/Users":        true,
	"/System":       true,
	"/Library":      true,
	"/Applications": true,
	"/private":      true,
}

// FileVersion 根据文件修改时间与字节大小生成轻量版本令牌，用于编辑冲突检测。
func FileVersion(info os.FileInfo) string {
	if info == nil {
		return ""
	}
	return fmt.Sprintf("%d:%d", info.ModTime().UTC().UnixNano(), info.Size())
}

// ResolvePath 将用户输入路径 raw 相对远端家目录 home 规范化为绝对 POSIX 路径。
// 参数 raw 可为空或以 ~/ 开头；路径包含 NUL 字符时返回错误。
func ResolvePath(raw, home string) (string, error) {
	if strings.ContainsRune(raw, 0) {
		return "", errors.New("路径包含非法字符")
	}
	h := strings.TrimSpace(home)
	if h == "" {
		h = "/"
	} else {
		h = path.Clean(h)
	}
	p := strings.TrimSpace(raw)
	if p == "" || p == "~" {
		return h, nil
	}
	if strings.HasPrefix(p, "~/") {
		p = path.Join(h, strings.TrimPrefix(p, "~/"))
	} else if !strings.HasPrefix(p, "/") {
		p = path.Join(h, p)
	}
	clean := path.Clean(p)
	if !strings.HasPrefix(clean, "/") {
		clean = "/" + clean
	}
	return clean, nil
}

// ValidateDeletePath 校验待删除或移动的目标路径，拒绝根目录、系统关键目录、用户家目录及其上级目录。
func ValidateDeletePath(target, home string) error {
	resolved, err := ResolvePath(target, home)
	if err != nil {
		return err
	}
	cleanHome := ""
	if strings.TrimSpace(home) != "" {
		cleanHome = path.Clean(strings.TrimSpace(home))
	}
	if protectedRoots[resolved] {
		return fmt.Errorf("禁止删除受保护的系统目录: %s", resolved)
	}
	if cleanHome != "" && resolved == cleanHome {
		return fmt.Errorf("禁止删除用户家目录: %s", resolved)
	}
	if cleanHome != "" && strings.HasPrefix(cleanHome, resolved+"/") {
		return fmt.Errorf("禁止删除家目录的上级路径: %s", resolved)
	}
	return nil
}

// IsLikelyBinary 检测字节切片是否可能为二进制内容，防止在线文本编辑器破坏非文本文件。
func IsLikelyBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	sample := data
	truncated := false
	if len(sample) > 8192 {
		sample = sample[:8192]
		truncated = true
	}
	if truncated {
		for i := 0; i < 3 && len(sample) > 0 && !utf8.Valid(sample); i++ {
			sample = sample[:len(sample)-1]
		}
	}
	controlCount := 0
	for _, b := range sample {
		if b == 0 {
			return true
		}
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' && b != '\f' && b != '\b' {
			controlCount++
		}
	}
	if !utf8.Valid(sample) {
		return true
	}
	return float64(controlCount)/float64(len(sample)) > 0.10
}

// ListDir 读取远端目录 rawPath（空则读取 home），按目录优先和名称不区分大小写排序。
func ListDir(sc *sftp.Client, rawPath, home string) (*ListResult, error) {
	dir, err := ResolvePath(rawPath, home)
	if err != nil {
		return nil, err
	}
	infos, err := sc.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取目录 %s 失败: %w", dir, err)
	}
	entries := make([]Entry, 0, len(infos))
	for _, info := range infos {
		entries = append(entries, entryFromInfo(sc, dir, info))
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].IsDir != entries[j].IsDir {
			return entries[i].IsDir
		}
		return strings.ToLower(entries[i].Name) < strings.ToLower(entries[j].Name)
	})
	parent := ""
	if dir != "/" {
		parent = path.Dir(dir)
	}
	return &ListResult{
		Path:    dir,
		Parent:  parent,
		Home:    home,
		Entries: entries,
	}, nil
}

func entryFromInfo(sc *sftp.Client, dir string, info os.FileInfo) Entry {
	name := info.Name()
	full := path.Join(dir, name)
	isSymlink := info.Mode()&os.ModeSymlink != 0
	isDir := info.IsDir()
	typ := "file"
	if isDir {
		typ = "dir"
	} else if isSymlink {
		typ = "symlink"
		if st, sErr := sc.Stat(full); sErr == nil && st.IsDir() {
			isDir = true
		}
	}
	return Entry{
		Name:      name,
		Path:      full,
		Size:      info.Size(),
		Mode:      info.Mode().String(),
		Perm:      fmt.Sprintf("%04o", info.Mode().Perm()),
		ModTime:   info.ModTime().UTC().Format(time.RFC3339),
		IsDir:     isDir,
		IsSymlink: isSymlink,
		Type:      typ,
	}
}

// ReadFile 读取远端文本文件并拒绝目录、超大文件与二进制文件。
func ReadFile(sc *sftp.Client, rawPath, home string, maxBytes int) (*ReadResult, error) {
	if maxBytes <= 0 {
		maxBytes = MaxReadBytes
	}
	target, err := ResolvePath(rawPath, home)
	if err != nil {
		return nil, err
	}
	st, err := sc.Stat(target)
	if err != nil {
		return nil, fmt.Errorf("读取文件信息失败: %w", err)
	}
	if st.IsDir() {
		return nil, errors.New("不能以文本方式打开目录")
	}
	if st.Size() > int64(maxBytes) {
		return nil, fmt.Errorf("文件过大（%.2f MB），在线文本查看/编辑上限为 %.1f MB，请使用下载",
			float64(st.Size())/(1024*1024), float64(maxBytes)/(1024*1024))
	}
	f, err := sc.Open(target)
	if err != nil {
		return nil, fmt.Errorf("打开文件失败: %w", err)
	}
	defer f.Close()

	data, err := io.ReadAll(io.LimitReader(f, int64(maxBytes)+1))
	if err != nil {
		return nil, fmt.Errorf("读取文件失败: %w", err)
	}
	if len(data) > maxBytes {
		return nil, errors.New("文件超过在线编辑大小上限，无法在线编辑")
	}
	if IsLikelyBinary(data) {
		return nil, errors.New("检测到二进制文件，拒绝在线文本编辑，请使用下载功能")
	}
	return &ReadResult{
		Path:    target,
		Name:    path.Base(target),
		Size:    len(data),
		Mode:    st.Mode().String(),
		Perm:    fmt.Sprintf("%04o", st.Mode().Perm()),
		ModTime: st.ModTime().UTC().Format(time.RFC3339),
		Version: FileVersion(st),
		Content: string(data),
	}, nil
}

// WriteFile 原子写入文本文件（优先写临时文件后 PosixRename），支持可选备份和版本冲突校验。
func WriteFile(sc *sftp.Client, home string, opts WriteOptions) (*WriteResult, error) {
	maxBytes := opts.MaxBytes
	if maxBytes <= 0 {
		maxBytes = MaxReadBytes
	}
	if len(opts.Content) > maxBytes {
		return nil, errors.New("文件内容超过在线编辑大小上限")
	}
	if strings.TrimSpace(opts.Path) == "" {
		return nil, errors.New("文件路径不能为空")
	}
	target, err := ResolvePath(opts.Path, home)
	if err != nil {
		return nil, err
	}

	origMode := os.FileMode(0o644)
	existed := false
	if st, statErr := sc.Stat(target); statErr == nil {
		if st.IsDir() {
			return nil, errors.New("目标路径是目录，不能覆盖写入")
		}
		if opts.ExpectedVersion != "" && FileVersion(st) != opts.ExpectedVersion {
			return nil, ErrVersionConflict
		}
		origMode = st.Mode().Perm()
		existed = true
	} else if opts.ExpectedVersion != "" {
		// 期望更新既有文件但目标已不存在，视为版本冲突避免静默覆盖。
		return nil, ErrVersionConflict
	}

	backedUp := false
	if opts.Backup && existed {
		if src, openErr := sc.Open(target); openErr == nil {
			origBytes, readErr := io.ReadAll(io.LimitReader(src, int64(maxBytes)+1))
			_ = src.Close()
			if readErr == nil && len(origBytes) <= maxBytes {
				bakPath := target + ".bak"
				if bak, createErr := sc.OpenFile(bakPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC); createErr == nil {
					_ = sc.Chmod(bakPath, origMode)
					_, bwErr := bak.Write(origBytes)
					bcErr := bak.Close()
					if bwErr == nil && bcErr == nil {
						backedUp = true
					}
				}
			}
		}
	}

	data := []byte(opts.Content)
	tmp := target + fmt.Sprintf(".dashbord-tmp-%d", time.Now().UnixNano())
	if f, err := sc.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC); err == nil {
		_ = sc.Chmod(tmp, origMode)
		_, wErr := f.Write(data)
		cErr := f.Close()
		if wErr != nil || cErr != nil {
			_ = sc.Remove(tmp)
			if wErr != nil {
				return nil, fmt.Errorf("写入文件失败: %w", wErr)
			}
			return nil, fmt.Errorf("关闭文件失败: %w", cErr)
		}
		if rErr := sc.PosixRename(tmp, target); rErr != nil {
			_ = sc.Remove(tmp)
			if err := writeDirect(sc, target, data, origMode, existed); err != nil {
				return nil, fmt.Errorf("保存文件失败: %w", err)
			}
		}
	} else {
		if err := writeDirect(sc, target, data, origMode, existed); err != nil {
			return nil, fmt.Errorf("保存文件失败: %w", err)
		}
	}

	modTime := time.Now().UTC().Format(time.RFC3339)
	ver := ""
	if st, err := sc.Stat(target); err == nil {
		modTime = st.ModTime().UTC().Format(time.RFC3339)
		ver = FileVersion(st)
	}
	return &WriteResult{
		Path:     target,
		Size:     len(data),
		Perm:     fmt.Sprintf("%04o", origMode),
		ModTime:  modTime,
		Version:  ver,
		BackedUp: backedUp,
	}, nil
}

func writeDirect(sc *sftp.Client, target string, data []byte, mode os.FileMode, existed bool) error {
	f, err := sc.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if !existed {
		_ = sc.Chmod(target, mode)
	}
	return nil
}

// Mkdir 在远端创建目录（支持传完整路径 rawPath，或传基准目录 dir 与目录名 name）。
func Mkdir(sc *sftp.Client, home, rawPath, dir, name string) (string, error) {
	rawTarget := strings.TrimSpace(rawPath)
	if rawTarget == "" {
		name = strings.TrimSpace(name)
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			return "", errors.New("目录名称不合法")
		}
		baseDir, err := ResolvePath(dir, home)
		if err != nil {
			return "", err
		}
		rawTarget = path.Join(baseDir, name)
	}
	target, err := ResolvePath(rawTarget, home)
	if err != nil {
		return "", err
	}
	if err := sc.MkdirAll(target); err != nil {
		return "", fmt.Errorf("创建目录 %s 失败: %w", target, err)
	}
	return target, nil
}

// Rename 移动或重命名远端文件/目录，拒绝移动受保护系统路径或家目录。
func Rename(sc *sftp.Client, home, rawFrom, rawTo string) (string, string, error) {
	if strings.TrimSpace(rawFrom) == "" || strings.TrimSpace(rawTo) == "" {
		return "", "", errors.New("源路径和目标路径不能为空")
	}
	from, err := ResolvePath(rawFrom, home)
	if err != nil {
		return "", "", err
	}
	to, err := ResolvePath(rawTo, home)
	if err != nil {
		return "", "", err
	}
	if err := ValidateDeletePath(from, home); err != nil {
		return "", "", fmt.Errorf("禁止移动受保护路径: %w", err)
	}
	if err := sc.PosixRename(from, to); err != nil {
		if err2 := sc.Rename(from, to); err2 != nil {
			return "", "", fmt.Errorf("重命名失败: %w", err2)
		}
	}
	return from, to, nil
}

// Delete 删除远端文件或目录；若为非空目录需显式开启 recursive，符号链接仅移除链接本身。
func Delete(sc *sftp.Client, home, rawPath string, recursive bool) (string, error) {
	if strings.TrimSpace(rawPath) == "" {
		return "", errors.New("删除路径不能为空")
	}
	target, err := ResolvePath(rawPath, home)
	if err != nil {
		return "", err
	}
	if err := ValidateDeletePath(target, home); err != nil {
		return "", err
	}
	st, err := sc.Lstat(target)
	if err != nil {
		return "", fmt.Errorf("路径不存在: %w", err)
	}
	if st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
		if recursive {
			if err := removeAll(sc, target, 0); err != nil {
				return "", fmt.Errorf("删除目录失败: %w", err)
			}
		} else {
			if err := sc.RemoveDirectory(target); err != nil {
				return "", fmt.Errorf("删除目录失败（如目录非空请开启递归删除）: %w", err)
			}
		}
	} else {
		if err := sc.Remove(target); err != nil {
			return "", fmt.Errorf("删除文件失败: %w", err)
		}
	}
	return target, nil
}

func removeAll(sc *sftp.Client, dir string, depth int) error {
	if depth > 32 {
		return errors.New("目录层级过深，已中止递归删除")
	}
	entries, err := sc.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		child := path.Join(dir, e.Name())
		if e.IsDir() && e.Mode()&os.ModeSymlink == 0 {
			if err := removeAll(sc, child, depth+1); err != nil {
				return err
			}
		} else {
			if err := sc.Remove(child); err != nil {
				return err
			}
		}
	}
	return sc.RemoveDirectory(dir)
}

// Search 在指定目录下按文件名子串（大小写不敏感）进行有界广度优先搜索。
// 遇到无权访问的子目录时跳过而不中断，遵循上下文取消与最大深度/条数限制。
func Search(ctx context.Context, sc *sftp.Client, rawDir, home, query string, maxDepth, maxResults int) ([]Entry, bool, error) {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return nil, false, errors.New("搜索关键词不能为空")
	}
	if maxDepth <= 0 {
		maxDepth = DefaultMaxSearchDepth
	}
	if maxResults <= 0 {
		maxResults = DefaultMaxSearchResults
	}
	root, err := ResolvePath(rawDir, home)
	if err != nil {
		return nil, false, err
	}
	type node struct {
		dir   string
		depth int
	}
	queue := []node{{dir: root, depth: 0}}
	visited := 0
	const maxDirs = 400
	results := make([]Entry, 0, 32)
	truncated := false

	for len(queue) > 0 {
		if ctx.Err() != nil {
			return results, true, ctx.Err()
		}
		cur := queue[0]
		queue = queue[1:]
		visited++
		if visited > maxDirs {
			truncated = true
			break
		}
		infos, err := sc.ReadDir(cur.dir)
		if err != nil {
			if cur.depth == 0 {
				return nil, false, fmt.Errorf("搜索目录 %s 失败: %w", cur.dir, err)
			}
			continue
		}
		for _, info := range infos {
			if ctx.Err() != nil {
				return results, true, ctx.Err()
			}
			name := info.Name()
			if strings.Contains(strings.ToLower(name), q) {
				results = append(results, entryFromInfo(sc, cur.dir, info))
				if len(results) >= maxResults {
					truncated = true
					return results, truncated, nil
				}
			}
			// 不跟随符号链接目录，防止循环软链导致无限遍历。
			if info.IsDir() && info.Mode()&os.ModeSymlink == 0 && cur.depth+1 < maxDepth {
				queue = append(queue, node{dir: path.Join(cur.dir, name), depth: cur.depth + 1})
			}
		}
	}
	return results, truncated, nil
}

// StreamUploadToTemp 将数据流写入远端临时文件并在成功完成后原子重命名为 dest；
// 传输取消或出错时自动清理临时文件，防止残留半截文件。
func StreamUploadToTemp(ctx context.Context, sc *sftp.Client, src io.Reader, dest string, onProgress func(written int64)) (int64, error) {
	tmp := dest + fmt.Sprintf(".dashbord-upload-%d", time.Now().UnixNano())
	dst, err := sc.Create(tmp)
	if err != nil {
		return 0, err
	}
	var written int64
	cr := &ctxProgressReader{ctx: ctx, r: src, n: &written, onProgress: onProgress}
	n, copyErr := dst.ReadFrom(OnlyReader{Reader: cr})
	closeErr := dst.Close()
	if copyErr != nil || closeErr != nil || ctx.Err() != nil {
		_ = sc.Remove(tmp)
		if ctx.Err() != nil {
			return written, ctx.Err()
		}
		if copyErr != nil {
			return written, copyErr
		}
		return written, closeErr
	}
	if err := sc.PosixRename(tmp, dest); err != nil {
		if err2 := sc.Rename(tmp, dest); err2 != nil {
			_ = sc.Remove(tmp)
			return n, err2
		}
	}
	return n, nil
}

type ctxProgressReader struct {
	ctx        context.Context
	r          io.Reader
	n          *int64
	onProgress func(int64)
}

func (c *ctxProgressReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := c.r.Read(p)
	if n > 0 {
		*c.n += int64(n)
		if c.onProgress != nil {
			c.onProgress(*c.n)
		}
	}
	return n, err
}
