// 实验室本机容器适配器。仅使用预先安装的本地镜像和 Unix 套接字，永不回退到宿主编译、远程服务或自动拉取。
package infrastructure

import (
	"archive/tar"
	"bytes"
	"context"
	"dashbord/modules/practice/domain"
	"errors"
	"github.com/google/uuid"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LabEnvironment 是可展示的本机环境探测结果，不含套接字地址、命令行和本机账号。
type LabEnvironment struct {
	Language string `json:"language"`
	Image    string `json:"image"`
	Version  string `json:"version,omitempty"`
	Reason   string `json:"reason,omitempty"`
	// 镜像标识只供本机启动，避免通过拆分展示版本字符串决定运行对象。
	imageDigest string
}

// labEngine 只保存此次探测使用的客户端路径和本机端口。禁止继承 Docker context、认证配置或宿主项目目录。
type labEngine struct{ client, socket string }

// LabBox 表示一份限时的临时文件系统，调用方须在取得后立即安排 Close，任何失败均不得把源码写入主机。
type LabBox struct {
	engine   labEngine
	name     string
	language string
	Version  string
	once     sync.Once
}

// LabOutput 分离标准输出与诊断，状态由进程和资源上限给出，不能由提交代码自报。
type LabOutput struct {
	Out, Err string
	Status   string
	Millis   int64
}

// 同时至多两份临时容器。通道只保护本机资源，不承担用户权限校验。
var labSlots = make(chan struct{}, 2)
var imageID = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)

// labImage 接收语言，返回固定本机标签，无匹配返回空。客户端不得提供启动镜像、参数或挂载目录。
func labImage(language string) string {
	tool, _ := findToolchain(language)
	return tool.image
}

// localEngine 无参数，返回仅可连接本机的客户端或缺环境错误。只认常用 Unix 套接字，不读取远程上下文和登录文件。
func localEngine() (labEngine, error) {
	path, err := exec.LookPath("docker")
	if err != nil || !filepath.IsAbs(path) {
		return labEngine{}, errors.New("未安装本机 Docker 命令行")
	}
	sockets := []string{"/var/run/docker.sock"}
	if home, err := os.UserHomeDir(); err == nil {
		sockets = append(sockets, filepath.Join(home, ".docker/run/docker.sock"), filepath.Join(home, ".colima/default/docker.sock"))
	}
	for _, socket := range sockets {
		if st, err := os.Stat(socket); err == nil && st.Mode()&os.ModeSocket != 0 {
			return labEngine{path, "unix://" + socket}, nil
		}
	}
	return labEngine{}, errors.New("未检测到本机 Docker 服务，仍可编辑、保存和人工评阅")
}

// labBuffer 在超限时立即取消客户端，并由上层销毁容器。每条流独占一个缓冲区，无并发写入。
type labBuffer struct {
	bytes.Buffer
	cancel context.CancelFunc
	full   bool
}

// Write 接收一段进程输出，返回消费字节数与错误。超过限制只保留前缀，防止长输出持续占用宿主内存。
func (b *labBuffer) Write(p []byte) (int, error) {
	left := (64 << 10) - b.Len()
	if len(p) > left {
		b.Buffer.Write(p[:left])
		b.full = true
		b.cancel()
		return len(p), nil
	}
	return b.Buffer.Write(p)
}

// command 接收请求上下文、超时、标准输入和固定参数，返回有限输出与状态。进程只继承必要路径，绝不继承宿主凭据。
// 输出流使用独立写入器，避免嵌入的缓冲区 ReadFrom 绕过 Write 上限。取消、超时或输出超限均禁止继续复用容器。
func (e labEngine) command(ctx context.Context, limit time.Duration, input []byte, args ...string) LabOutput {
	start := time.Now()
	run, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	cmd := exec.CommandContext(run, e.client, append([]string{"--host", e.socket, "--config", "/nonexistent/dashbord-docker-config"}, args...)...)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/local/bin", "HOME=/nonexistent"}
	cmd.Dir = "/"
	cmd.WaitDelay = time.Second
	cmd.Stdin = bytes.NewReader(input)
	out, diag := &labBuffer{cancel: cancel}, &labBuffer{cancel: cancel}
	cmd.Stdout, cmd.Stderr = labWriter{out}, labWriter{diag}
	err := cmd.Run()
	result := LabOutput{Out: out.String(), Err: diag.String(), Millis: time.Since(start).Milliseconds()}
	switch {
	case out.full || diag.full:
		result.Status = "limit"
		result.Err = "输出超过单流 64 KiB 上限"
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		result.Status = "limit"
		result.Err = "超过运行总时限"
	case ctx.Err() != nil:
		result.Status = "stopped"
		result.Err = "请求已停止"
	case run.Err() != nil:
		result.Status = "limit"
		result.Err = "超过单步时限"
	case err != nil:
		result.Status = "runtime"
		if cmd.ProcessState != nil && cmd.ProcessState.ExitCode() == 137 {
			result.Status = "limit"
			result.Err = "进程被终止，请检查内存与时间上限"
		}
		if result.Err == "" {
			result.Err = "进程未正常结束"
		}
	}
	return result
}

// labWriter 只暴露有界写方法，避免外部进程复制数据时直接使用内部缓冲区。
type labWriter struct{ sink *labBuffer }

// Write 接收字节切片并转交受限缓冲，返回已消费长度或写入错误，不自行分配副本。
func (w labWriter) Write(p []byte) (int, error) { return w.sink.Write(p) }

// inspect 接收上下文与语言，返回可用的本地镜像标识或缺失原因。逐次复核镜像，运行按不可变镜像号锁定。
func (e labEngine) inspect(ctx context.Context, language string) LabEnvironment {
	env := LabEnvironment{Language: language, Image: labImage(language)}
	if env.Image == "" {
		env.Reason = "此语言暂无运行器"
		return env
	}
	// 新版 Docker 在没有声明挂载卷时会省略 Volumes 键，点访问会使模板求值失败。
	// 用 index 区分缺省键与非空声明。只有没有隐式写入卷的镜像才能返回编号，其他错误继续拒绝执行。
	const inspectID = `{{if not (index .Config "Volumes")}}{{.Id}}{{end}}`
	result := e.command(ctx, 3*time.Second, nil, "image", "inspect", "--format", inspectID, env.Image)
	id := strings.TrimSpace(result.Out)
	if result.Status != "" || !imageID.MatchString(id) {
		env.Reason = "本机缺少可用镜像 " + env.Image + "，或没有访问权限"
		return env
	}
	// 调整构建或测试协议时递增对应版本，旧成绩可回看，但不得转用于新工具链。
	tool, _ := findToolchain(language)
	env.imageDigest = id
	env.Version = tool.version + "/" + language + "/" + id
	return env
}

// LabEnvironments 接收请求上下文及宿主限制说明，返回全部语言的探测状态。不可用原因随各项返回，不启动容器。
func LabEnvironments(ctx context.Context, disabled string) []LabEnvironment {
	return AvailableLabEnvironments(ctx, disabled, nil)
}

// AvailableLabEnvironments 接收上下文 ctx、宿主限制 disabled（string）及可选语言判定 allow（func(string) bool）。
// 返回包括已停用语言在内的编辑器目录。拒绝时不检查该镜像、不签发运行版本，探测错误显示在对应语言下。
func AvailableLabEnvironments(ctx context.Context, disabled string, allow func(string) bool) []LabEnvironment {
	var out []LabEnvironment
	e, err := localEngine()
	if disabled == "" && err != nil {
		disabled = err.Error()
	}
	// 按登记顺序展示。相同镜像只检查一次，避免多种语言共享镜像时显示不一致的身份。
	versions := map[string]LabEnvironment{}
	for _, tool := range labToolchains {
		lang := tool.language
		if allow != nil && !allow(lang) {
			out = append(out, LabEnvironment{Language: lang, Reason: "本机已停用此运行器，可以继续编辑和保存代码。"})
			continue
		}
		if disabled != "" {
			out = append(out, LabEnvironment{Language: lang, Image: labImage(lang), Reason: disabled})
			continue
		}
		env, known := versions[tool.image]
		if !known {
			env = e.inspect(ctx, lang)
			versions[tool.image] = env
		} else {
			env.Language = lang
			if env.Version != "" {
				env.Version = tool.version + "/" + lang + "/" + env.imageDigest
			}
		}
		out = append(out, env)
	}
	return out
}

// Close 无参数，无返回值。无论浏览器断开还是主动停止，都用独立短上下文删除整个工作负载，失败重试一次。
// 主进程另有固定生存期和自动移除，宿主异常退出也不会无限期占用资源。
func (b *LabBox) Close() {
	b.once.Do(func() {
		defer func() { <-labSlots }()
		for i := 0; i < 2; i++ {
			if b.engine.command(context.Background(), 3*time.Second, nil, "rm", "--force", "--volumes", b.name).Status == "" {
				break
			}
		}
	})
}

// OpenLabBox 接收请求上下文与语言，返回已核验的临时容器或降级原因。无本机隔离、资源限制或进程权限时拒绝装入源码。
func OpenLabBox(ctx context.Context, language string) (*LabBox, error) {
	e, err := localEngine()
	if err != nil {
		return nil, err
	}
	env := e.inspect(ctx, language)
	if env.Reason != "" {
		return nil, errors.New(env.Reason)
	}
	select {
	case labSlots <- struct{}{}:
	default:
		return nil, errors.New("已有两项编程任务运行中，请稍后再试")
	}
	box := &LabBox{engine: e, language: language, name: "practice-" + uuid.NewString(), Version: env.Version}
	// 禁止宿主挂载、联网和提权。根目录只读，仅允许写入有总量上限的内存盘，进程及整个容器均有硬限制。
	id := env.imageDigest
	result := e.command(ctx, 8*time.Second, nil, "run", "--pull=never", "--detach", "--rm", "--name", box.name, "--network=none", "--read-only", "--cap-drop=ALL", "--security-opt=no-new-privileges", "--user=65534:65534", "--pids-limit=64", "--memory=512m", "--memory-swap=512m", "--cpus=1", "--ulimit", "nofile=256:256", "--ulimit", "fsize=33554432:33554432", "--tmpfs", "/tmp:rw,nosuid,nodev,exec,size=192m,mode=1777", "--log-driver=none", "--no-healthcheck", "--entrypoint=/bin/sleep", id, "100")
	if result.Status != "" {
		box.Close()
		return nil, errors.New("无法建立受限容器，请核对本机 Linux 容器服务和资源限制")
	}
	// 引擎可能接受参数却忽略部分限制。使用固定脚本从容器内部读取有效边界，核验通过后才接收不受信任的输入。
	check := `set -eu
test "$(id -u)" = 65534
grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
grep -Eq '^Seccomp:[[:space:]]+2$' /proc/self/status
grep -Eq '^CapEff:[[:space:]]+0+$' /proc/self/status
test "$(cat /sys/fs/cgroup/memory.max)" = 536870912
test "$(cat /sys/fs/cgroup/memory.swap.max)" = 0
test "$(cat /sys/fs/cgroup/pids.max)" = 64
set -- $(cat /sys/fs/cgroup/cpu.max)
test "$1" = "$2"
test -r /sys/fs/cgroup/memory.peak
test "$(ls /sys/class/net)" = lo
grep -Eq '^[^ ]+ / [^ ]+ ro,' /proc/mounts
mkdir /tmp/work
command -v tar >/dev/null
`
	tool, ok := findToolchain(language)
	if !ok || tool.probe == "" {
		box.Close()
		return nil, errors.New("运行器没有可用的环境检测")
	}
	check += tool.probe
	if checked := box.Execute(ctx, 4*time.Second, nil, "/bin/sh", "-c", check); checked.Status != "" {
		box.Close()
		return nil, errors.New("未通过容器身份、网络、只读文件系统、工具链或 cgroup v2 限制核验")
	}
	return box, nil
}

// Execute 接收上下文、单步时限、标准输入和服务端固定参数，返回进程输出与计时。清空镜像环境，依赖只能来自镜像或当前文件集。
func (b *LabBox) Execute(ctx context.Context, timeout time.Duration, input []byte, args ...string) LabOutput {
	// 仅向需要额外工具目录的语言提供其镜像内固定路径。保留首批工具链原有搜索路径和版本含义。
	basePath := "/usr/local/bin:/usr/bin:/bin"
	path := "/usr/local/go/bin:" + basePath
	prefix := []string{"exec", "-i", "--workdir=/tmp", b.name, "/usr/bin/env", "-i"}
	switch b.language {
	case "rust":
		path = "/usr/local/cargo/bin:" + basePath
		prefix = append(prefix, "RUSTUP_HOME=/usr/local/rustup", "CARGO_HOME=/usr/local/cargo")
	case "java":
		path = "/opt/java/openjdk/bin:" + basePath
	}
	prefix = append(prefix, "PATH="+path, "HOME=/tmp", "GOCACHE=/tmp/cache", "GOENV=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GO111MODULE=off", "CGO_ENABLED=0", "GOMAXPROCS=2", "LANG=C.UTF-8", "PYTHONDONTWRITEBYTECODE=1")
	return b.engine.command(ctx, timeout, input, append(prefix, args...)...)
}

// Upload 接收上下文与仅含源文件的清单，返回传输错误。使用内存归档和标准输入，不创建宿主临时目录或绑定挂载。
func (b *LabBox) Upload(ctx context.Context, files []domain.LabFile) error {
	var raw bytes.Buffer
	w := tar.NewWriter(&raw)
	for _, f := range files {
		if filepath.Base(f.Name) != f.Name || strings.ContainsAny(f.Name, "/\\") || f.Name == "." || f.Name == ".." {
			return errors.New("非法源文件名")
		}
		if err := w.WriteHeader(&tar.Header{Name: f.Name, Size: int64(len(f.Text)), Mode: 0600, Typeflag: tar.TypeReg}); err != nil {
			return err
		}
		if _, err := w.Write([]byte(f.Text)); err != nil {
			return err
		}
	}
	if err := w.Close(); err != nil {
		return err
	}
	if r := b.Execute(ctx, 5*time.Second, raw.Bytes(), "tar", "-xf", "-", "-C", "/tmp/work"); r.Status != "" {
		return errors.New("无法传入临时工作区")
	}
	return nil
}

// Work 接收上下文、时限、输入及固定参数，返回工作区内执行结果。用户文件名只经位置参数传递，绝不拼接到脚本。
func (b *LabBox) Work(ctx context.Context, timeout time.Duration, input []byte, args ...string) LabOutput {
	return b.Execute(ctx, timeout, input, append([]string{"/bin/sh", "-c", `cd /tmp/work && exec "$@"`, "work"}, args...)...)
}

// Peak 接收上下文，返回整个容器从构建以来的峰值内存，单位 KiB，失败返回零并在页面显示缺测。
func (b *LabBox) Peak(ctx context.Context) int64 {
	r := b.Execute(ctx, 2*time.Second, nil, "cat", "/sys/fs/cgroup/memory.peak")
	n, err := strconv.ParseInt(strings.TrimSpace(r.Out), 10, 64)
	if err != nil || r.Status != "" {
		return 0
	}
	return n / 1024
}

// LabEnvironmentFor 接收请求上下文及语言，返回单一工具链的可用版本或不可用原因。提交验证无需检查其他语言镜像。
func LabEnvironmentFor(ctx context.Context, language string) LabEnvironment {
	e, err := localEngine()
	if err != nil {
		return LabEnvironment{Language: language, Image: labImage(language), Reason: err.Error()}
	}
	return e.inspect(ctx, language)
}
