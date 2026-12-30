// 显式共享文件覆盖与目录重置在目标侧执行。本机与远端共用相同的备份、路径校验和失败语义。
package deployer

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"dashbord/modules/hostkit/sshkit"
	"github.com/google/uuid"
)

// releaseGuard 接收 version（string，版本目录名）和 rel（string，规则相对路径）。
// 返回逐级校验发布目录的脚本或路径错误，防止候选文件经由既有父级链接落到运行目录之外。
func (c *configCheckpoint) releaseGuard(version, rel string) (string, error) {
	if version == "" || version == "." || version == ".." || strings.ContainsAny(version, "/\\\x00\r\n") ||
		rel == "" || strings.TrimPrefix(path.Clean("/"+rel), "/") != rel || strings.ContainsAny(rel, "\x00\r\n") {
		return "", errors.New("发布文件路径无效")
	}
	dir := path.Join(c.root, "releases")
	var script strings.Builder
	for i, part := range strings.Split(path.Join(version, rel), "/") {
		q := sshkit.ShellQuote(dir)
		// 新增的内联配置允许创建子目录，发布根和版本目录则必须事先存在。
		if i < 2 {
			fmt.Fprintf(&script, "[ -d %s ] || exit 1\n", q)
		}
		fmt.Fprintf(&script, "[ ! -L %s ] || exit 1\n", q)
		dir = path.Join(dir, part)
	}
	fmt.Fprintf(&script, "src=%s\n", sshkit.ShellQuote(dir))
	return script.String(), nil
}

// linkReleaseFile 接收 version（string，待激活版本）和 rel（string，共享文件相对路径）。
// 返回无法挂接或指向读回不符的错误。目录不能用作文件链接，否则 ln 可能在目录内另建链接并返回成功。
func (c *configCheckpoint) linkReleaseFile(version, rel string) error {
	guard, err := c.releaseGuard(version, rel)
	if err != nil {
		return err
	}
	script := "set -e\n" + c.guard(rel) + guard + `
[ -f "$dest" ]
[ ! -d "$src" ]
mkdir -p "$(dirname "$src")"
ln -sfn "$dest" "$src"
[ "$(readlink "$src")" = "$dest" ]
`
	if _, err := runDirScript(c.client, c.root, script); err != nil {
		return errors.New("发布配置链接未能建立或核实，已停止激活")
	}
	return nil
}

// replaceShared 接收 version（string，新版本）、rel（string，生效规则路径）、allowDir（bool，是否明确重置种子目录）。
// 返回来源、备份、替换或挂接错误。归档正文只在目标机内复制，任何错误都不回显私有路径或命令输出。
func (c *configCheckpoint) replaceShared(version, rel string, allowDir bool) error {
	if c.finished || c.attempted {
		return errors.New("配置现场已结束，禁止继续替换")
	}
	guard, err := c.releaseGuard(version, rel)
	if err != nil {
		return err
	}
	prefix := fmt.Sprintf("%s/%d", c.work, len(c.paths))
	// 不能把缺少归档来源解释为已经覆盖成功。先辨别类型，目录另走保留原件的流程。
	base := "set -e\n" + c.guard(rel) + guard + "base=" + sshkit.ShellQuote(prefix) + "\n"
	out, err := runDirScript(c.client, c.root, base+`
[ ! -L "$src" ]
if [ -f "$src" ]; then
  cp -p "$src" "$base.new"
  cmp -s "$src" "$base.new"
  printf 'file'
elif [ -d "$src" ]; then
  printf 'dir'
else
  exit 1
fi
`)
	if err != nil {
		return errors.New("无法核对或暂存归档中的共享内容，已停止替换")
	}
	switch strings.TrimSpace(out) {
	case "file":
		if err := c.install(rel, prefix, ""); err != nil {
			return err
		}
		return c.linkReleaseFile(version, rel)
	case "dir":
		if allowDir {
			return c.resetDirectory(base)
		}
	}
	return errors.New("归档内容与共享路径的操作类型不符")
}

// resetDirectory 接收 base（string，已转义的源目录和目标路径校验脚本），返回重置或链接失败错误。
// 拒绝目录中可能指向外部的链接和特殊文件，旧备份先移至独立位置。新目录先移到目标同一文件系统，最后两次改名之间失败时仅在原位空缺时放回原件。
// 切换后目录可能立即收到业务写入，后续激活失败不得以旧目录覆盖新数据，保留两份现场供人工核对。
func (c *configCheckpoint) resetDirectory(base string) error {
	c.directoryAttempted = true
	script := base + "prior=" + sshkit.ShellQuote(".bak-"+uuid.NewString()) + "\n" + `
[ -d "$src" ] && [ ! -L "$src" ] || exit 1
special=$(find "$src" ! -type d ! -type f -print)
[ -z "$special" ]
[ ! -L "$dest.bak" ]
if [ -e "$dest" ]; then
  [ -d "$dest" ]
  if [ -e "$dest.bak" ]; then
    [ -d "$dest.bak" ]
    [ ! -e "$dest$prior" ] && [ ! -L "$dest$prior" ] || exit 1
    mv "$dest.bak" "$dest$prior"
  fi
fi
mkdir -p "$(dirname "$dest")"
stage=$(mktemp -d "$dest.stage.XXXXXXXX")
mv "$src" "$stage/new"
had_old=0
if [ -d "$dest" ]; then
  mv "$dest" "$dest.bak"
  had_old=1
fi
if ! mv "$stage/new" "$dest"; then
  if [ "$had_old" = 1 ] && [ ! -e "$dest" ] && [ ! -L "$dest" ]; then
    mv "$dest.bak" "$dest"
  fi
  exit 1
fi
rmdir "$stage"
ln -s "$dest" "$src"
[ "$(readlink "$src")" = "$dest" ]
`
	if _, err := runDirScript(c.client, c.root, script); err != nil {
		return errors.New("共享目录重置未确认，请核对原目录、备份和暂存目录")
	}
	return nil
}
