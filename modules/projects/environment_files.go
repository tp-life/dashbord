// 开发环境清单适配器只检查固定的项目文件。禁止扫描用户目录、读取 .env 或解释仓库中的安装脚本。
package projects

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"dashbord/modules/projects/domain/script"
	"github.com/BurntSushi/toml"
)

// environmentFile 只描述发现的相对路径和解析状态，清单原文不返回浏览器。
type environmentFile struct {
	Path      string `json:"path"`
	State     string `json:"state"`
	Suggested string `json:"suggested,omitempty"`
}

// environmentManifest 规定可识别的固定文件、依赖工具和是否需要读取版本字段。
type environmentManifest struct{ name, tool, kind string }

var environmentManifests = []environmentManifest{
	{".git", "git", "git"},
	{"go.mod", "go", "go"}, {"go.work", "go", "go"}, {"go.sum", "go", ""},
	{"package.json", "node", "node"}, {".nvmrc", "node", "pin"}, {".node-version", "node", "pin"},
	{"package-lock.json", "node", ""}, {"yarn.lock", "node", ""}, {"pnpm-lock.yaml", "node", ""}, {"bun.lock", "node", ""},
	{"pyproject.toml", "python3", "python"}, {"requirements.txt", "python3", ""}, {"Pipfile", "python3", ""}, {"uv.lock", "python3", ""}, {"poetry.lock", "python3", ""}, {".python-version", "python3", "pin"},
	{"Cargo.toml", "rustc", "cargo"}, {"Cargo.lock", "rustc", ""}, {"rust-toolchain.toml", "rustc", "rust"}, {"rust-toolchain", "rustc", "pin"},
	{"pom.xml", "java", "java"}, {"build.gradle", "java", ""}, {"build.gradle.kts", "java", ""}, {".java-version", "java", "pin"},
	{"Dockerfile", "docker", ""}, {"compose.yml", "docker", ""}, {"compose.yaml", "docker", ""}, {"docker-compose.yml", "docker", ""}, {"docker-compose.yaml", "docker", ""},
	{"Makefile", "", "review"}, {"justfile", "", "review"}, {"Justfile", "", "review"}, {"gradlew", "java", "review"}, {"mvnw", "java", "review"},
}

var environmentGoToolchain = regexp.MustCompile(`(?m)^[ \t]*toolchain[ \t]+go([0-9.]+)\b`)
var environmentGoVersion = regexp.MustCompile(`(?m)^[ \t]*go[ \t]+([0-9.]+)\b`)
var environmentJavaVersion = regexp.MustCompile(`<(?:java\.version|maven\.compiler\.release|maven\.compiler\.source)>\s*([0-9.]+)\s*<`)

// environmentDeclaration 接收 kind（清单类型）、data（受限原文），返回版本声明、是否含待审脚本和解析是否成功。
// 只反序列化所需字段，禁止展开引用、加载插件或回传可能带有令牌的解析错误。
func environmentDeclaration(kind string, data []byte) (string, bool, bool) {
	switch kind {
	case "pin":
		return strings.TrimSpace(string(data)), false, true
	case "go":
		if match := environmentGoVersion.FindSubmatch(data); match != nil {
			return ">=" + string(match[1]), false, true
		}
	case "java":
		if match := environmentJavaVersion.FindSubmatch(data); match != nil {
			return string(match[1]), false, true
		}
	case "node":
		var pkg struct {
			Engines struct{ Node string }
			Scripts map[string]json.RawMessage
		}
		if json.Unmarshal(data, &pkg) != nil {
			return "", false, false
		}
		return pkg.Engines.Node, len(pkg.Scripts) > 0, true
	case "python", "cargo", "rust":
		var manifest struct {
			Project struct {
				Python string `toml:"requires-python"`
			}
			Package struct {
				Rust string `toml:"rust-version"`
			}
			Toolchain struct{ Channel string }
		}
		if _, err := toml.Decode(string(data), &manifest); err != nil {
			return "", false, false
		}
		if kind == "python" {
			return manifest.Project.Python, false, true
		}
		if kind == "rust" {
			return manifest.Toolchain.Channel, false, true
		}
		if manifest.Package.Rust != "" {
			return ">=" + manifest.Package.Rust, false, true
		}
	}
	return "", false, true
}

// readEnvironmentFile 接收 root（受限目录句柄）、name（固定文件名）和 info（读取前元数据）。
// 返回最多 256 KiB 的内容或拒绝原因。链接、特殊文件和并发替换一律不解释，避免目录逃逸和阻塞读取。
func readEnvironmentFile(root *os.Root, name string, info os.FileInfo) ([]byte, error) {
	const limit = 256 << 10
	invalid := errors.New("清单过大或文件类型异常")
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, invalid
	}
	// 预读元数据后目标仍可能被切换成管道或链接，打开时再次拒绝跟随并禁止在管道上等待。
	f, err := root.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, invalid
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || !opened.Mode().IsRegular() {
		return nil, invalid
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || int64(len(data)) != info.Size() {
		return nil, invalid
	}
	return data, nil
}

// environmentFiles 以 ctx（请求时限）、root（项目根）和 tools（本机工具表）识别依赖，返回清单及状态。
// 仅遍历命令发现使用的已知子目录及常见后端目录，不递归跟随工作区链接。缺失与无权读取分开处理。
func environmentFiles(ctx context.Context, root *os.Root, tools []script.ToolCheck) []environmentFile {
	files := []environmentFile{}
	index := map[string]*script.ToolCheck{}
	for i := range tools {
		index[tools[i].Name] = &tools[i]
	}
	for _, sub := range []string{".", "web", "frontend", "ui", "client", "app", "backend", "server"} {
		if ctx.Err() != nil {
			break
		}
		if sub != "." {
			info, err := root.Lstat(sub)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || info.Mode()&os.ModeSymlink != 0 {
				files = append(files, environmentFile{Path: sub, State: "skipped"})
				continue
			}
			if !info.IsDir() {
				continue
			}
		}
		localDirs := map[string]bool{}
		for _, manifest := range environmentManifests {
			if ctx.Err() != nil {
				return files
			}
			if manifest.kind == "git" && sub != "." {
				continue
			}
			name := filepath.Join(sub, manifest.name)
			info, err := root.Lstat(name)
			if os.IsNotExist(err) {
				continue
			}
			if err != nil || !(info.Mode().IsRegular() || manifest.kind == "git" && info.IsDir()) {
				files = append(files, environmentFile{Path: name, State: "skipped"})
				continue
			}
			item := environmentFile{Path: name, State: "found"}
			constraint := ""
			switch manifest.kind {
			case "review":
				item.State = "review"
			case "git", "":
			default:
				data, err := readEnvironmentFile(root, name, info)
				if err != nil {
					item.State = "skipped"
				} else {
					var review, ok bool
					constraint, review, ok = environmentDeclaration(manifest.kind, data)
					if !ok {
						item.State = "invalid"
					} else if review {
						item.State = "review"
					}
					// toolchain 表示推荐工具链，不能当成 go 指令规定的最低版本来阻止运行。
					if manifest.kind == "go" {
						if match := environmentGoToolchain.FindSubmatch(data); match != nil {
							item.Suggested = "Go " + string(match[1])
						}
					}
				}
			}
			if tool := index[manifest.tool]; tool != nil {
				tool.Require(name, constraint)
			}
			files = append(files, item)
			// 依赖目录仅作为提示。外部虚拟环境和零安装方案可能没有这些目录，不能由此直接断定依赖损坏。
			switch manifest.name {
			case "package.json":
				localDirs["node_modules"] = true
			case "pyproject.toml", "requirements.txt", "Pipfile":
				localDirs[".venv"] = true
			}
		}
		for _, local := range []string{"node_modules", ".venv"} {
			if !localDirs[local] {
				continue
			}
			name := filepath.Join(sub, local)
			info, err := root.Lstat(name)
			state := "found"
			if os.IsNotExist(err) {
				state = "absent"
			} else if err != nil || !info.IsDir() {
				state = "skipped"
			} else if local == ".venv" {
				// 可能是曾经中断的创建，只有配置文件存在才按已有环境显示，不尝试自行修补。
				if cfg, err := root.Lstat(filepath.Join(name, "pyvenv.cfg")); err != nil || !cfg.Mode().IsRegular() {
					state = "invalid"
				}
			}
			files = append(files, environmentFile{Path: name, State: state})
		}
	}
	return files
}
