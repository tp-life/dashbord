// 配置写入现场仅保存在目标的私有临时目录。历史草稿不能代表目标文件本来内容，恢复时不从本机数据库猜测。
package deployer

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"unicode"

	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"dashbord/modules/deploy/store"
	"dashbord/modules/hostkit/sshkit"
	"github.com/google/uuid"
)

// ReviewTarget 接收 ctx（context.Context，预检生命周期）、p（*records.Project，项目投影）、
// d（*deploymodel.Deployment，实例）、action（string，交付动作）及 opts（SharedSyncOptions，共享文件选择）。
// 返回生效规则数或脱敏的配置、授权及服务关联错误。只调用只读能力，预览期间不切换服务、不创建发布流水。
func (e *Engine) ReviewTarget(ctx context.Context, p *records.Project, d *deploymodel.Deployment, action string, opts SharedSyncOptions) (int, error) {
	rules, err := reviewConfiguration(p, d, action, opts)
	if err != nil {
		return 0, err
	}
	// 只读宿主可核对静态实例。受托进程必须能实际解析服务关联，不能在能力缺失时签发许可。
	if e == nil {
		if d.ProcessMode == "process" {
			return 0, errors.New("本机服务管理组件未启用")
		}
	} else if err := e.checkActivation(ctx, d); err != nil {
		return 0, errors.New("无法确认执行权限或本机服务关联，请核对后重新预览")
	}
	return len(rules), nil
}

// reviewConfiguration 接收 p（*records.Project，项目投影）、d（*deploymodel.Deployment，实例）、
// action（string，发布、同步或回滚）和 opts（SharedSyncOptions，本次共享文件选择）。
// 返回去重且按实例覆盖后的有效规则，或不可执行的路径冲突错误。纯内存运算，不读取任何文件正文。
func reviewConfiguration(p *records.Project, d *deploymodel.Deployment, action string, opts SharedSyncOptions) ([]deploymodel.SharedPathRule, error) {
	if p == nil || d == nil || d.ProjectID != p.ID {
		return nil, errors.New("无法确认实例所属项目")
	}
	rules := deploystore.EffectiveSharedPaths(p, d)
	// 只有实际解包时才能从新版本覆盖、补缺或重置。不能误把当前版本当作用户选中的新来源。
	selected := len(opts.OverrideConfigs) + len(opts.FillMissingPaths) + len(opts.ReinitPaths)
	if selected > 0 && (action == "rollback" || !UsesPackage(p, d, action)) {
		return nil, errors.New("当前操作不支持共享路径变更，请重新核对")
	}
	// 回滚不应用草稿，允许在当前草稿有问题时切回原版本。
	if action == "rollback" {
		return rules, nil
	}
	if err := validateConfigTargets(d.ConfigFiles, rules, opts); err != nil {
		return nil, err
	}
	return rules, nil
}

// validateSharedSelection 接收 rules（[]deploymodel.SharedPathRule，生效规则）与 opts（SharedSyncOptions，显式操作）。
// 返回未知路径、模式错配或重复选择错误。禁止把预览中的路径清洗成另一个目标，或让后一个操作覆盖前一个。
func validateSharedSelection(rules []deploymodel.SharedPathRule, opts SharedSyncOptions) error {
	modes := make(map[string]string, len(rules))
	for _, rule := range rules {
		modes[rule.Path] = rule.Mode
	}
	// 覆盖仅针对受保护文件，补缺只适用于首次初始化规则。重置也限首次初始化规则，不能绕过受保护文件的覆盖授权。
	for _, group := range []struct {
		paths []string
		mode  string
	}{
		{opts.OverrideConfigs, deploymodel.SharedModeProtectedConfig},
		{opts.FillMissingPaths, deploymodel.SharedModeSeedOnce},
		{opts.ReinitPaths, deploymodel.SharedModeSeedOnce},
	} {
		for _, name := range group.paths {
			if modes[name] != group.mode {
				return errors.New("共享路径已失效、重复或与所选操作不符，请刷新后重新选择")
			}
			delete(modes, name)
		}
	}
	return nil
}

// validateConfigTargets 接收 files（内联文件）、rules（生效的共享规则）及 opts（显式覆盖和初始化选择）。
// 返回重复写入或保护冲突错误。普通共享目录允许内联子文件，受保护内容和主动重置的目录只能由一种方式负责。
func validateConfigTargets(files []deploymodel.ConfigFile, rules []deploymodel.SharedPathRule, opts SharedSyncOptions) error {
	if err := validateSharedSelection(rules, opts); err != nil {
		return err
	}
	reinit := toCleanPathSet(opts.ReinitPaths)
	seen := map[string]bool{".env": true}
	// 显式操作还会写入同级备份。把它作为文件目标校验，避免备份覆盖其他规则、内联配置或其父目录。
	for _, selected := range [][]string{opts.OverrideConfigs, opts.ReinitPaths} {
		for _, rel := range selected {
			seen[rel+".bak"] = true
		}
	}
	for _, file := range files {
		// 在去除首尾空格之前核对原文。退格等控制符会让确认页看到的名称与目标文件不同，
		// 首尾换行或制表符也不能通过清洗变成另一个有效目标。普通相对路径前缀仍可使用。
		raw := strings.TrimSpace(file.Path)
		name := path.Clean(raw)
		if raw == "" || name == "." || name == ".." || strings.HasPrefix(name, "../") ||
			path.IsAbs(raw) || strings.Contains(raw, "\\") || strings.IndexFunc(file.Path, unicode.IsControl) >= 0 ||
			name == ".manifest.json" || strings.HasPrefix(name, ".manifest.json/") {
			return errors.New("内联配置必须指定有效的相对文件路径，不能使用归档清单")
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
	client                                  sshkit.Target
	root, work                              string
	paths                                   []string
	finished, attempted                     bool
	sharedFileAttempted, directoryAttempted bool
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
	return c.install(rel, prefix, mode)
}

// install 接收 rel（string，共享相对路径）、prefix（string，私有候选副本前缀）和 mode（string，托管权限或空值）。
// 返回备份或原子替换错误。空权限专用于来自归档的显式共享替换，沿用原文件权限并额外保留持久备份。
func (c *configCheckpoint) install(rel, prefix, mode string) error {
	if c.finished || c.attempted {
		return errors.New("配置现场已结束，禁止继续替换")
	}
	base := "set -e\n" + c.guard(rel) + "base=" + sshkit.ShellQuote(prefix) + "\n"
	if _, err := runDirScript(c.client, c.root, base+`
if [ -e "$dest" ]; then
  [ -f "$dest" ] || exit 1
  cp -p "$dest" "$base.old"
  cmp -s "$dest" "$base.old"
else
  touch "$base.absent"
fi
`); err != nil {
		return errors.New("原配置不可备份，拒绝覆盖")
	}
	c.paths = append(c.paths, rel)
	// 托管配置沿用原属主并使用固定权限。归档覆盖保留原文件的访问权限，首次创建时沿用归档权限。
	prepare := `
if [ -f "$base.old" ]; then
  cp -p "$base.old" "$tmp"
  chmod 0600 "$tmp"
fi
cat "$base.new" > "$tmp"
chmod ` + mode + ` "$tmp"
`
	if mode == "" {
		c.sharedFileAttempted = true
		// 最新备份和独立备份均须可读回。禁止跟随备份链接或向同名目录内写入。
		// 在同一目录创建副本并改名，避免磁盘满时截断原配置或上一次备份。
		prepare = `
if [ -f "$base.old" ]; then
  [ ! -L "$dest.bak" ]
  if [ -e "$dest.bak" ]; then [ -f "$dest.bak" ]; fi
  backup=$(mktemp "$dest.bak-XXXXXXXX")
  cp -p "$base.old" "$backup"
  cmp -s "$base.old" "$backup"
  cp -p "$backup" "$tmp"
  cmp -s "$base.old" "$tmp"
  mv -f "$tmp" "$dest.bak"
  cmp -s "$base.old" "$dest.bak"
  tmp=$(mktemp "$dest.dashbord.XXXXXXXX")
  cp -p "$base.old" "$tmp"
  cat "$base.new" > "$tmp"
else
  cp -p "$base.new" "$tmp"
fi
`
	}
	// 替换前复核原件和候选内容，目标漂移时保留现场，不用旧副本强行覆盖。
	script := base + `
mkdir -p "$(dirname "$dest")"
tmp=$(mktemp "$dest.dashbord.XXXXXXXX")
trap 'rm -f "$tmp"' EXIT
` + prepare + `
cmp -s "$base.new" "$tmp"
if [ -f "$base.old" ]; then
  cmp -s "$base.old" "$dest"
else
  [ ! -e "$dest" ] || exit 1
fi
mv -f "$tmp" "$dest"
cmp -s "$base.new" "$dest"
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
		// 备份失败且内容仍为原件时不改写目标。新旧正文相同时仍须恢复可能已改变的权限和属主。
		restore.WriteString(guard + `
if [ -f "$base.old" ]; then
  if ! cmp -s "$base.old" "$dest" || cmp -s "$base.old" "$base.new"; then
    tmp=$(mktemp "$dest.dashbord.XXXXXXXX")
    trap 'rm -f "$tmp"' EXIT
    cp -p "$base.old" "$tmp"
    mv -f "$tmp" "$dest"
  fi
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
