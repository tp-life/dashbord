// Package portfolio 是独立的真实投资账本入口。只在面板会话内展示，不提供通用搜索、模型、插件或自动化的资产读取能力。
package portfolio

import (
	"dashbord/modules/portfolio/application"
	"dashbord/modules/portfolio/domain"
	"dashbord/modules/portfolio/infrastructure"
	"encoding/json"
	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/httpx"
	"github.com/tp-life/workbench/module"
	"github.com/tp-life/workbench/store"
	"github.com/tp-life/workbench/syncer"
	"io"
	"net/http"
	"regexp"
	"time"
)

// Module 只持有本模块仓储以及已授权内核服务。
type Module struct {
	repo    *infrastructure.Store
	bus     *events.Bus
	broker  *broker.Broker
	Enabled func() bool
}

// New 输入宿主存储，返回未访问数据库的独立模块。注册之前不得提前建表。
func New(wb *store.Store) *Module {
	m := &Module{repo: &infrastructure.Store{WB: wb}}
	m.repo.AllowSync = m.allowed
	return m
}

// allowed 无参数，实时检查总开关和资产开关，读取配置失败拒绝同步。
func (m *Module) allowed() bool {
	cfg, err := m.repo.WB.GetSyncSettings()
	return err == nil && cfg.Enabled && cfg.Modules[m.ID()] && (m.Enabled == nil || m.Enabled())
}

// ID 无参数，返回稳定的模块标识，无错误。
func (*Module) ID() string { return "portfolio" }

// Close 无参数，仓储生命周期归宿主，无后台进程，返回空错误。
func (*Module) Close() error { return nil }

// Migrations 无参数，返回独占表的首版迁移，迁移失败由内核回滚。
func (*Module) Migrations() []module.Migration {
	return []module.Migration{{Version: 1, UpSQL: infrastructure.Schema}}
}

// Manifest 无参数，返回可选读权限声明，未安装行情仍可完整手动记账。
func (m *Module) Manifest() module.Manifest {
	return module.Manifest{ID: m.ID(), ManifestVersion: 2, Kind: module.KindBuiltin, Title: "投资组合", Enabled: true, State: "ok", Description: "账户、持仓、流水与收益分析", Consumes: []module.ConsumedCapability{{ID: "market-v2.quotes.v1", Optional: true, Degradation: "仅使用手动确认的估值"}}, Emits: []module.EventSpec{{Type: "portfolio.changed", Title: "账本已更新"}}}
}

// SyncAdapter 无参数，返回同一仓储的同步实现，无错误。
func (m *Module) SyncAdapter() syncer.Adapter { return m.repo }

// SyncMeta 无参数，返回独立目录说明。真实账本默认关闭，无自动外发。
func (*Module) SyncMeta() syncer.ModuleMeta {
	return syncer.ModuleMeta{Title: "投资组合", DefaultEnabled: false}
}

// SyncRefreshEvents 无参数，返回无资产明细的刷新声明，无错误。
func (*Module) SyncRefreshEvents() []syncer.RefreshEvent {
	return []syncer.RefreshEvent{{Type: "portfolio.changed", Summary: "同步更新投资组合"}}
}

// Register 输入宿主上下文，装配事件和受权读取端口，不依赖任何可选模块，返回空错误。
func (m *Module) Register(h host.Context) error { m.bus = h.Bus(); m.broker = h.Broker(); return nil }

// Mount 输入会话保护的路由，声明受控页面读写与授权行情入口，路由冲突由宿主报告。
func (m *Module) Mount(r chi.Router) { r.Get("/portfolio", m.serve); r.Post("/portfolio", m.serve) }

// request 是资产页面的互斥操作，查询不会隐式改变备份许可。
type request struct {
	From, To, Zone string
	Import         *infrastructure.ImportRequest
	Command        *application.Command
	Backup         *bool
	Refs           []string
	Base           string
	Accounts       []string
}

// response 只用于禁止缓存的受控页面，不写入事件摘要。
type response struct {
	application.View
	Money        domain.MoneyReturn
	Backup, Sync bool
	Series       []domain.Valuation
	Risk         domain.Risk
}

// serve 输入写入器和已鉴权请求，返回受控投影。记录错误回到表单，任何写入之前校验设备状态和版本。
func (m *Module) serve(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.Enabled != nil && !m.Enabled() {
		http.Error(w, "投资组合未启用", 403)
		return
	}
	var req request
	if r.Method == "POST" {
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 3<<20))
		d.DisallowUnknownFields()
		if d.Decode(&req) != nil || d.Decode(new(any)) != io.EOF {
			http.Error(w, "请求字段或时间格式无效", 400)
			return
		}
	}
	// 变更与过滤查询分离。先拒绝不合法的参数组合，避免入账成功后才返回查询错误，诱发重复提交。
	if (req.Command != nil || req.Backup != nil) && (req.From != "" || req.To != "" || req.Zone != "") || req.Base != "" && req.Base != "CNY" && req.Base != "USD" || (req.Command != nil || req.Backup != nil) && (len(req.Accounts) > 0 || req.Import != nil || req.Refs != nil) {
		http.Error(w, "请分开提交账本变更与范围查询", 400)
		return
	}
	if req.Import != nil {
		result, err := infrastructure.ParseImport(*req.Import)
		if err != nil {
			httpx.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		httpx.WriteJSON(w, 200, result)
		return
	}
	if req.Refs != nil {
		m.quotes(w, r, req.Refs)
		return
	}
	if req.Backup != nil {
		if req.Command != nil || m.repo.SetBackup(*req.Backup) != nil {
			http.Error(w, "更新备份授权失败", 400)
			return
		}
	}
	cfg, err := m.repo.WB.GetSyncSettings()
	if err != nil {
		http.Error(w, "本机身份不可用", 503)
		return
	}
	v, err := (application.Service{Repo: m.repo}).Run(r.Context(), req.Command, cfg.DeviceID)
	if err != nil {
		httpx.WriteJSON(w, 409, map[string]string{"error": err.Error()})
		return
	}
	if req.Command != nil && !req.Command.Preview && !v.Duplicate && m.bus != nil {
		m.bus.Publish(events.Event{Type: "portfolio.changed", Source: m.ID(), Summary: "账本已更新", Severity: events.SeverityInfo})
	}
	res := response{View: v, Sync: m.allowed()}
	res.Pending = m.repo.Flush() != nil
	res.Backup, err = m.repo.Backup()
	if err != nil {
		http.Error(w, "无法读取备份授权", 503)
		return
	}
	if req.Base == "" {
		req.Base = "CNY"
	}
	if v.Ledger != nil {
		points, rangeErr := v.Ledger.Range(req.Base, req.Zone, req.From, req.To)
		if rangeErr != nil {
			httpx.WriteJSON(w, 400, map[string]string{"error": rangeErr.Error()})
			return
		}
		res.Series, err = v.Ledger.Analyze(points, req.Accounts, req.Base)
		if err != nil {
			httpx.WriteJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		res.Risk = domain.DailyRisk(res.Series)
		res.Money = domain.MoneyWeighted(res.Series)
	}
	httpx.WriteJSON(w, 200, res)
}

// quoteRef 是消费方允许对外发送的最小行情协议。手工账户别名、钱包地址、自由文本不能作为外发标识。
var quoteRef = regexp.MustCompile(`^(cn:(sh|sz|bj)[0-9]{6}|hk:([0-9]{5}|[A-Z][A-Z0-9]{1,14})|us:[.]?[A-Z][A-Z0-9.]{0,13}|(bn|okx):(spot|perp):[A-Z0-9-]{2,30})$`)

// quotes 输入写入器、请求和用户明确授权的标的列表，仅发送标识。缺失来源、时效、身份或授权时不提供可写入的价格。
func (m *Module) quotes(w http.ResponseWriter, r *http.Request, refs []string) {
	if len(refs) == 0 || len(refs) > 200 || m.broker == nil {
		http.Error(w, "未选择标的或行情不可用", 400)
		return
	}
	for _, id := range refs {
		if !quoteRef.MatchString(id) {
			http.Error(w, "仅允许公开证券或交易对标识，其他资产请手动估值", 400)
			return
		}
	}
	raw, _ := json.Marshal(map[string]any{"refs": refs})
	out, err := m.broker.Call(r.Context(), broker.BuiltinCaller(m.ID()), "market-v2.quotes.v1", raw)
	if err != nil {
		http.Error(w, "行情未安装、未授权或暂不可用，请手动输入", 503)
		return
	}
	// quote 仅保留可核对的原始报价，不能将其他来源的参考价格写入真实账本。
	type quote struct {
		Ref, Actual, Price, Source, Basis, Failure string
		At                                         time.Time
	}
	var payload struct {
		Quotes   map[string]quote
		Problems map[string]string
	}
	data, err := json.Marshal(out)
	if err != nil || json.Unmarshal(data, &payload) != nil {
		http.Error(w, "报价响应无效", 502)
		return
	}
	result := map[string]quote{}
	for _, id := range refs {
		q := payload.Quotes[id]
		problem, ok := payload.Problems[id]
		age := time.Since(q.At)
		price, parseErr := domain.Parse(q.Price)
		if parseErr == nil && price.String() != "0" && price.String()[0] != '-' && ok && problem == "" && q.Ref == id && q.Actual == id && q.Source != "" && q.Failure == "" && q.Basis == "raw" && age >= -time.Second*3 && age <= 45*time.Second {
			result[id] = q
		}
	}
	httpx.WriteJSON(w, 200, result)
}
