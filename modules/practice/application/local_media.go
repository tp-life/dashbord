// 自动媒体处理只支持用户确认不计费的本机服务。不同用途或配置获得不同核对值，不能借用上一次的目的地。
package application

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"dashbord/modules/practice/domain"
	"encoding/hex"
	"net"
	"net/url"
)

// 本机随机盐只存在于当前进程。重启不会恢复旧批次，客户端也拿不到含凭据的配置摘要。
var mediaSalt = make([]byte, 32)

// init 无参数，初始化本进程的授权隔离材料，无返回值。系统随机源失效时由标准库终止，禁止用固定值代替。
func init() { rand.Read(mediaSalt) }

// MediaBinding 接收路由 r（TutorRoute）、身份和用途（string）及当前规则（BudgetRule），返回临时核对值。
// 仅允许字面回环地址，禁止域名、代理、已定价文本模型和未绑定记账服务的模式。不能确认时返回空串。
func (r TutorRoute) MediaBinding(owner, purpose string, rule domain.BudgetRule) string {
	u, err := url.Parse(r.Site)
	if err != nil || r.Proxy || !net.ParseIP(u.Hostname()).IsLoopback() || rule.Mode != "limited" || rule.Service == "" || owner == "" ||
		purpose != "speech" && purpose != "caption_translation" || purpose == "caption_translation" && rule.InputRate != 0 {
		return ""
	}
	mac := hmac.New(sha256.New, mediaSalt)
	mac.Write(r.Fingerprint[:])
	mac.Write([]byte(owner + "\x00" + purpose + "\x00" + rule.ID))
	return hex.EncodeToString(mac.Sum(nil))
}
