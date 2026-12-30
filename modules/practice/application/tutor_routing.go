// 将预算中的逻辑用途与宿主本次配置绑定。发送、排队、结果交付和后台恢复均使用相同解析规则。
package application

import (
	"dashbord/modules/practice/domain"
	"errors"
	"net"
	"net/url"
)

// DirectLocal 无参数，返回路由是否直连字面回环 IP。代理、域名和不可解析站点均按非本机处理，无网络访问或错误。
func (r TutorRoute) DirectLocal() bool {
	u, err := url.Parse(r.Site)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.User == nil && !r.Proxy && net.ParseIP(u.Hostname()).IsLoopback()
}

// HostRoute 无参数，返回当前路由对应的原始宿主配置，无异常。仅还原模型名，保留私有指纹，
// 让适配器在构造请求及实际发送前分别核对原站点、模型、密钥、代理及服务路径是否改变。
func (r TutorRoute) HostRoute() TutorRoute {
	if r.BaseModel != "" {
		r.Model, r.BaseModel = r.BaseModel, ""
	}
	return r
}

// ForInput 接收已生效的预算 rule 和本轮用途 in，返回当前服务内的实际路由或授权不匹配错误。
// 同一服务的不同模型分别核价，未定价的用途不能借用默认模型单价，也不得在失败时改走默认模型。
func (r TutorRoute) ForInput(rule domain.BudgetRule, in domain.TutorInput) (TutorRoute, error) {
	if rule.LocalOnly && !r.DirectLocal() {
		return TutorRoute{}, errors.New("导师仅允许本机直连，请检查模型地址与代理设置，或继续手动学习")
	}
	name := rule.ModelFor(in)
	if name == "" {
		return r, nil
	}
	if r.PriceKey() != rule.PriceRoute {
		return TutorRoute{}, errors.New("宿主模型或站点已变化，请在导师预算中重新确认用途模型")
	}
	if name != r.Model {
		r.BaseModel, r.Model = r.Model, name
	}
	return r, nil
}

// tutorDestination 接收预算读取端口、宿主模型及本轮输入，返回重新核对的路由。任一依赖不可用时终止本次请求。
func tutorDestination(repo TutorRepository, model TutorModel, in domain.TutorInput) (TutorRoute, error) {
	route, err := model.Destination()
	if err != nil {
		return TutorRoute{}, err
	}
	rule, err := repo.CurrentBudget()
	if err != nil {
		return TutorRoute{}, err
	}
	return route.ForInput(rule, in)
}
