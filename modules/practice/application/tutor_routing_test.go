// 验证本机限制、用途模型与核价边界。测试使用纯值路由，不查询网络或读取真实服务配置。
package application

import (
	"dashbord/modules/practice/domain"
	"testing"
)

// TestTutorRoleRoutes 接收测试上下文 t，无返回值。路由扩大到外站、代理或误套用默认定价时失败。
func TestTutorRoleRoutes(t *testing.T) {
	host := TutorRoute{Provider: "openai", Site: "http://[::1]:8800", Model: "base"}
	rule := domain.BudgetRule{TutorLimits: domain.TutorLimits{Mode: "limited", LocalOnly: true, LightModel: "fast", CodeModel: "code", ReasonModel: "logic", InputRate: 1, OutputRate: 2}, PriceRoute: host.PriceKey()}
	for _, c := range []struct{ purpose, mode, want string }{
		{"coach", "socratic", "base"}, {"route", "", "logic"}, {"cause", "", "logic"}, {"coach", "principles", "logic"}, {"coach", "source", "code"}, {"caption_translation", "", "fast"}, {"speech", "", "base"}, {"code_review", "", "code"},
	} {
		actual, err := host.ForInput(rule, domain.TutorInput{Purpose: c.purpose, Mode: c.mode})
		if err != nil || actual.HostRoute() != host || actual.Model != c.want || (rule.Estimate(1000, 500, actual.PriceKey()) > 0) != (actual.Model == "base") {
			t.Fatal(c, actual, err)
		}
	}
	for _, site := range []string{"http://localhost", "https://127.0.0.1.example.invalid", "http://10.2.3.4", "http://127.0.0.1@outside.invalid", host.Site} {
		other := host
		other.Site, other.Proxy = site, site == host.Site
		if _, err := other.ForInput(rule, domain.TutorInput{Purpose: "speech"}); err == nil {
			t.Fatal("仅本机被绕过", site)
		}
	}
	host.Model = "other"
	if _, err := host.ForInput(rule, domain.TutorInput{Purpose: "route"}); err == nil {
		t.Fatal("宿主更换模型后复用了旧绑定")
	}
}
