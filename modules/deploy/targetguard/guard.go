// 目标机通过原子建目录串行受理同一实例的远端写入。名册只属于该目标，不随部署元数据同步或恢复。
package targetguard

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"

	"dashbord/modules/hostkit/sshkit"
)

// requestKey 只在后台任务内部传播原始请求号，跨批次复用同一请求时仍按实例隔离。
type requestKey struct{}

// WithRequest 接收 ctx（任务上下文）和 id（已通过本机受理校验的请求号），返回派生上下文，无错误。
func WithRequest(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestKey{}, id)
}

// Claim 保存当前连接、不可逆的实例目录键、本次随机所有者标识与串行步骤状态。禁止在重连后重建或接管旧占用。
type Claim struct {
	client               sshkit.Target
	base, owner, receipt string
	// 同一占用由一个交付协程串行推进。应答不明时只允许写入待核实终态，不重做业务动作。
	step                  Step
	interrupted, restored bool
}

// location 接收 client（目标连接）与 id（稳定实例标识），返回系统目录内的独立路径，无错误。
// 路径只含固定前缀和十六进制摘要，用户填写的部署目录、账号及请求参数不能被拼进特权脚本。
func location(client sshkit.Target, id string) string {
	root := "/var/lib/dashbord-delivery-v1"
	if client.Host().IsDarwin() {
		root = "/var/db/dashbord-delivery-v1"
	}
	return fmt.Sprintf("%s/%x", root, sha256.Sum256([]byte(id)))
}

// openRegistry 接收 base（string，由系统根和实例摘要生成的目录），返回只读定位脚本，无错误。
// 每次连接往返都重新检查根与实例目录，避免占用后路径被替换为指向其他实例的符号链接。
func openRegistry(base string) string {
	root := base[:strings.LastIndexByte(base, '/')]
	return fmt.Sprintf(`set -eu
umask 077
test ! -L %s
test ! -L %s
cd %s
`, root, base, base)
}

// ownerScript 无参数，返回本次操作写入前复核脚本，无错误。只有本次随机持有者才能推进未结束的请求。
// 两个目录分别证明当前实例占用和原任务归属。受理记录被移走或换成其他任务时不得补写或自动解锁。
func (c *Claim) ownerScript() string {
	script := openRegistry(c.base) + fmt.Sprintf(`test ! -L active
test ! -L active/%s
test -d active/%s
`, c.owner, c.owner)
	if c.receipt != "" {
		script += fmt.Sprintf(`test ! -L %s
test ! -L %s/steps-v1
test ! -L %s/steps-v1/%s
test -d %s/steps-v1/%s
for state in success failed unverified; do
  test ! -L "%s/$state"
  test ! -e "%s/$state"
done
`, c.receipt, c.receipt, c.receipt, c.owner, c.receipt, c.owner, c.receipt, c.receipt)
	}
	return script
}

// acquireScript 无参数，返回占用脚本，无错误。先独占实例再登记请求，重复请求只释放自己刚获得的空占用。
// 失败中断留下的占用不得按时间抢走，断线后远端可能仍在执行。脚本只对固定路径执行非递归操作。
func (c *Claim) acquireScript() string {
	root := c.base[:strings.LastIndexByte(c.base, '/')]
	script := fmt.Sprintf(`set -eu
umask 077
for dir in %s %s; do
  test ! -L "$dir"
  mkdir "$dir" 2>/dev/null || test -d "$dir"
done
cd %s
mkdir active
mkdir active/%s
`, root, c.base, c.base, c.owner)
	if c.receipt != "" {
		script += fmt.Sprintf(`if ! mkdir %s 2>/dev/null; then
  rmdir active/%s
  rmdir active
  exit 1
fi
mkdir %s/steps-v1
mkdir %s/steps-v1/%s
`, c.receipt, c.owner, c.receipt, c.receipt, c.owner)
	}
	return script + "echo " + c.owner + "\n"
}

// Acquire 接收 ctx（执行上下文）、client（已授权连接）、id（实例标识）、delivery（是否登记持久交付请求）。
// 返回占用凭据或统一的待核实错误。虚拟本机沿用本机受理，远端恢复只占用实例，交付还需永久拒绝相同请求号。
func Acquire(ctx context.Context, client sshkit.Target, id string, delivery bool) (*Claim, error) {
	if id == "" || ctx.Err() != nil {
		return nil, errors.New("执行已取消或缺少实例标识")
	}
	if client.IsLocal() {
		return &Claim{}, nil
	}
	c := &Claim{client: client, base: location(client, id), owner: uuid.NewString()}
	if delivery {
		request, _ := ctx.Value(requestKey{}).(string)
		if !ValidRequest(request) {
			return nil, errors.New("远端交付缺少已确认的任务号")
		}
		c.receipt = "request-" + request
	}
	limit, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// 远端必须明确回传本次随机标识。仅有退出码时无法确认脚本是否完整运行。
	if out, err := client.RunSudoStream(limit, c.acquireScript(), nil); err != nil || strings.TrimSpace(out) != c.owner {
		return nil, errors.New("无法确认目标机独占受理，可能已执行、仍占用或无写入权限。请按原任务号核实，勿重复提交")
	}
	return c, nil
}

// ValidRequest 接收 id（任务号字符串），返回是否为标准非空 UUID，无错误。拒绝任意路径和非规范别名。
func ValidRequest(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed != uuid.Nil && parsed.String() == id
}

// finishScript 接收 state（交付终态），返回收尾脚本，无错误。只允许持有当前随机标识的连接写终态、释放自己的空目录。
// 即使调用方传入未知终态也只能写入待核实，不接受可执行内容。
func (c *Claim) finishScript(state string) string {
	script := c.ownerScript()
	if c.receipt != "" {
		if state != "success" && state != "failed" {
			state = "unverified"
		}
		// 只有本机提交成功才能确认最后一步，先写步骤回执再写终态。恢复任务不能把原交付标成成功。
		if state == "success" && c.step == Record {
			script += "test ! -L " + c.receipt + "/step-record\nmkdir " + c.receipt + "/step-record/done\n"
		}
		script += "mkdir " + c.receipt + "/" + state + "\n"
	}
	return script + "rmdir active/" + c.owner + "\nrmdir active\necho " + c.owner + "\n"
}

// Finish 接收 state（本机已核实终态），返回目标回执或释放错误。用户取消时仍尝试一次限时收尾，禁止重新连接或重发业务指令。
func (c *Claim) Finish(state string) error {
	if c.client == nil {
		return nil
	}
	// 老版本无步骤的成功回执仍可查询，新交付却必须经过保存记录阶段。单纯的维护占用没有交付终态。
	unknown := c.interrupted || c.receipt != "" && state == "success" && (c.restored || c.step != Record)
	if unknown {
		state = "unverified"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if out, err := c.client.RunSudoStream(ctx, c.finishScript(state), nil); err != nil || strings.TrimSpace(out) != c.owner {
		return errors.New("目标机回执或占用释放待核实，请核对目标现场，勿重复提交")
	}
	if unknown {
		return ErrStepUnknown
	}
	return nil
}

// Lookup 接收 ctx（查询上下文）、client（当前授权目标）、id（实例标识）、request（原任务号）。
// 返回目标端本次实例的受理或终态。仅允许固定响应，缺失不等于从未执行，拒绝把脚本错误或连接提示返回客户端。
func Lookup(ctx context.Context, client sshkit.Target, id, request string) (string, error) {
	receipt, err := ReadReceipt(ctx, client, id, request)
	return receipt.Status, err
}
