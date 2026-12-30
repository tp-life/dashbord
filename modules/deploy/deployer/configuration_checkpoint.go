// 配置写入现场仅保存在目标的私有临时目录。历史草稿不能代表目标文件本来内容，恢复时不从本机数据库猜测。
package deployer

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"dashbord/modules/deploy/model"
	"dashbord/modules/hostkit/sshkit"
	"github.com/google/uuid"
)

// validateConfigTargets 接收 files（内联文件）、rules（生效的共享规则）及 opts（显式覆盖和初始化选择）。
// 返回重复写入或保护冲突错误。普通共享目录允许内联子文件，受保护内容和主动重置的目录只能由一种方式负责。
func validateConfigTargets(files []deploymodel.ConfigFile, rules []deploymodel.SharedPathRule, opts SharedSyncOptions) error {
	reinit := toCleanPathSet(opts.ReinitPaths)
	seen := map[string]bool{".env": true}
	for _, file := range files {
		name := strings.TrimPrefix(path.Clean("/"+strings.TrimSpace(file.Path)), "/")
		if name == "" {
			continue
		}
		if seen[name] {
			return errors.New("内联配置路径重复或与托管环境文件冲突")
		}
		seen[name] = true
	}
	for name := range seen {
		for parent := path.Dir(name); parent != "."; parent = path.Dir(parent) {
			if seen[parent] {
				return errors.New("内联配置不能同时作为其他配置的父目录")
			}
		}
		for _, rule := range rules {
			if name == rule.Path || strings.HasPrefix(rule.Path, name+"/") ||
				(strings.HasPrefix(name, rule.Path+"/") && (rule.Mode == deploymodel.SharedModeProtectedConfig || reinit[rule.Path])) {
				return errors.New("配置与共享文件、受保护路径或重置目录冲突，请只保留一种写入方式")
			}
		}
	}
	return nil
}

// configCheckpoint 由一次持有实例锁的交付独占。只保存目标路径和文件序号，正文不回传、不写入日志或同步。
type configCheckpoint struct {
	client              sshkit.Target
	root, work          string
	paths               []string
	finished, attempted bool
}

// startConfigCheckpoint 接收 client（当前目标连接）、root（实例目录），返回私有工作目录或创建错误。
// 现场独立于发布目录，防止部署时递归改变属主、清理版本或切换链接时影响备份。
func startConfigCheckpoint(client sshkit.Target, root string) (*configCheckpoint, error) {
	c := &configCheckpoint{client: client, root: root, work: "/tmp/.dashbord-config-" + uuid.NewString()}
	if _, err := runDirScript(client, root, "mkdir -m 700 "+sshkit.ShellQuote(c.work)); err != nil {
		return nil, errors.New("无法保留原配置，已停止写入")
	}
	return c, nil
}

// guard 接收 rel（共享目录内的规范相对路径），返回目标路径与父级检查脚本，无错误。
// 拒绝经符号链接写入或恢复到未知位置。备份、首次替换与反向恢复分别执行检查，避免长时等待后沿用旧判断。
func (c *configCheckpoint) guard(rel string) string {
	dir := path.Join(c.root, "shared")
	var script strings.Builder
	fmt.Fprintf(&script, "[ -d %s ] && [ ! -L %s ] || exit 1\n", sshkit.ShellQuote(dir), sshkit.ShellQuote(dir))
	for _, part := range strings.Split(rel, "/") {
		dir = path.Join(dir, part)
		fmt.Fprintf(&script, "[ ! -L %s ] || exit 1\n", sshkit.ShellQuote(dir))
	}
	fmt.Fprintf(&script, "dest=%s\n", sshkit.ShellQuote(dir))
	return script.String()
}

// write 接收 rel（相对路径）、content（待写入正文）与 mode（受控权限），返回备份或替换错误。
// 使用独立副本核对候选值。首次生成和原有空文件分别记录，防止补偿时把已有空文件误删。
func (c *configCheckpoint) write(rel, content, mode string) error {
	if c.finished || rel == "" || strings.TrimPrefix(path.Clean("/"+rel), "/") != rel || strings.ContainsRune(rel, 0) || mode != "0600" && mode != "0644" {
		return errors.New("配置路径或写入状态无效")
	}
	for _, previous := range c.paths {
		if previous == rel {
			return errors.New("配置文件目标重复，请检查实例配置")
		}
	}
	prefix := fmt.Sprintf("%s/%d", c.work, len(c.paths))
	if err := c.client.WriteRemoteFileSudo(prefix+".new", content, "0600"); err != nil {
		return errors.New("无法暂存候选配置")
	}
	base := "set -e\n" + c.guard(rel) + "base=" + sshkit.ShellQuote(prefix) + "\n"
	if _, err := runDirScript(c.client, c.root, base+`
if [ -e "$dest" ]; then
  [ -f "$dest" ] || exit 1
  cp -p "$dest" "$base.old"
else
  touch "$base.absent"
fi
`); err != nil {
		return errors.New("原配置不可备份，拒绝覆盖")
	}
	c.paths = append(c.paths, rel)
	// 替换前核对旧值，并在目标同目录创建候选文件，避免跨文件系统改名时留下部分写入的正文。
	// 纯配置同步不会执行版本切换时的属主修正，因此对已有文件继承属主，确保运行用户仍能读取环境文件。
	script := base + `
mkdir -p "$(dirname "$dest")"
tmp=$(mktemp "$dest.dashbord.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
if [ -f "$base.old" ]; then
  cp -p "$base.old" "$tmp"
  chmod 0600 "$tmp"
fi
cat "$base.new" > "$tmp"
chmod ` + mode + ` "$tmp"
if [ -f "$base.old" ]; then
  cmp -s "$base.old" "$dest"
else
  [ ! -e "$dest" ] || exit 1
fi
mv -f "$tmp" "$dest"
`
	if _, err := runDirScript(c.client, c.root, script); err != nil {
		return errors.New("目标文件发生变化或写入失败，已中止配置替换")
	}
	return nil
}

// restore 无参数，返回补偿错误。先核实全部目标，再逐项复核和恢复，本次候选以外的内容一律保留。
// 一次现场只能尝试一次。失败或断线时保留目标副本，不能在重复请求中无条件覆盖后来写入的数据。
func (c *configCheckpoint) restore() error {
	if c.attempted {
		return errors.New("原配置已经尝试恢复，请人工核实")
	}
	c.attempted = true
	var checks, restore strings.Builder
	for index, rel := range c.paths {
		prefix := fmt.Sprintf("%s/%d", c.work, index)
		guard := c.guard(rel) + "base=" + sshkit.ShellQuote(prefix) + "\n" + `
[ -f "$base.new" ] || exit 1
if [ -f "$base.old" ]; then
  [ ! -e "$base.absent" ] || exit 1
else
  [ -f "$base.absent" ] || exit 1
fi
if [ -e "$dest" ]; then
  [ -f "$dest" ] || exit 1
  cmp -s "$base.new" "$dest" || cmp -s "$base.old" "$dest" || exit 1
else
  [ -f "$base.absent" ] || exit 1
fi
`
		checks.WriteString(guard)
		restore.WriteString(guard + `
if [ -f "$base.old" ]; then
  tmp=$(mktemp "$dest.dashbord.XXXXXXXX")
  trap 'rm -f "$tmp"' EXIT
  cp -p "$base.old" "$tmp"
  mv -f "$tmp" "$dest"
  cmp -s "$base.old" "$dest"
elif [ -f "$base.absent" ]; then
  rm -f "$dest"
else
  exit 1
fi
`)
	}
	if _, err := runDirScript(c.client, c.root, "set -e\n"+checks.String()+restore.String()); err != nil {
		return errors.New("恢复共享路径失败，原文件与候选不一致或目标不可写")
	}
	c.finished = true
	return nil
}

// cleanup 无参数，返回清理错误。仅删除本次工作目录中的快照文件，其他内容留给人工核实。
func (c *configCheckpoint) cleanup() error {
	_, err := runDirScript(c.client, c.root, "set -e\nwork="+sshkit.ShellQuote(c.work)+`
[ -d "$work" ] && [ ! -L "$work" ] || exit 1
rm -f "$work"/*.new "$work"/*.old "$work"/*.absent
rmdir "$work"
`)
	return err
}
