// 外部只读能力的组合根。当前连接器宿主只投影界面贡献，服务端消费者需经 Broker 与受信代理连接。
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/tp-life/workbench/broker"
	"github.com/tp-life/workbench/events"
	"github.com/tp-life/workbench/extensions/connectors"
	"github.com/tp-life/workbench/host"
	"github.com/tp-life/workbench/module"
)

// externalReads 只装配发行版明确支持的版本化读协议。调用时再核验运行实例，不允许动态清单覆盖其他提供者。
type externalReads struct {
	mu    sync.Mutex
	stop  context.CancelFunc
	done  chan struct{}
	bus   *events.Bus
	spec  module.Manifest
	proxy http.Handler
}

// marketConnectorReads 接收内核连接器管理器 m，返回行情外部协议的注册适配器，无网络或数据库错误。
// 复用内核的受信代理，凭据、设备信任与网络许可由同一入口判定，宿主不维护第二套连接地址。
func marketConnectorReads(m *connectors.Module) *externalReads {
	router := chi.NewRouter()
	m.Mount(router)
	return &externalReads{proxy: router, spec: module.Manifest{
		// 壳层把每份启用的 connector 清单都渲染成图标。此处只有协议代理，
		// 页面及图标只能由本机安装的外部连接器通过 contributes.page 提供。
		ManifestVersion: 2, ID: "market-v2", Kind: module.KindSystem, Title: "行情能力代理", Enabled: true,
		ContributesExtensions: []module.ExtensionContribution{{PointID: "schedule.calendar_items.v1", Description: "外部连接器提供的公司日历", Optional: true}},
		Emits:                 []module.EventSpec{{Type: "market.changed", Title: "外部行情数据变更"}, {Type: "market.alert", Title: "外部行情提醒"}, {Type: "market.source.v1", Title: "行情监控中断与恢复"}},
		Capabilities: []module.CapabilitySpec{
			{ID: "market-v2.briefing.v1", Title: "读取获准的晨报计数", Effect: "read", Visibility: "public"},
			{ID: "market-v2.calendar.v1", Title: "读取公司日历", Effect: "read", Visibility: "public"},
			{ID: "market-v2.references.v1", Title: "读取笔记关联标识", Effect: "read", Visibility: "public"},
			{ID: "market-v2.activity.v1", Title: "读取区间触发次数", Effect: "read", Visibility: "public"},
			{ID: "market-v2.history.v1", Title: "读取行情走势", Effect: "read", Visibility: "public"},
			{ID: "market-v2.dataset.v1", Title: "读取本地历史数据集、公司事件与动态成分池", Effect: "read", Visibility: "public"},
			{ID: "market-v2.note_snapshot.v1", Title: "读取单标的行情快照", Effect: "read", Visibility: "public"},
			{ID: "market-v2.watchlist.v1", Title: "读取跨市场自选与分组", Effect: "read", Visibility: "public"},
			{ID: "market-v2.quotes.v1", Title: "批量读取自选报价与质量", Effect: "read", Visibility: "public"},
		},
		Consumes: []module.ConsumedCapability{
			{ID: "collect.search.v1", Optional: true, Degradation: "省略关联资料或停用写入"},
			{ID: "collect.get_card.v1", Optional: true, Degradation: "省略关联资料或停用写入"},
			{ID: "schedule.list_todos.v1", Optional: true, Degradation: "省略关联资料或停用写入"},
			{ID: "schedule.create_todo.v1", Optional: true, Degradation: "省略关联资料或停用写入"},
			{ID: "notes.append_daily.v1", Optional: true, Degradation: "省略关联资料或停用写入"},

			{ID: "market.migration_export.v1", Optional: true, Degradation: "不能导入旧行情存档"},
			{ID: "notes.search.v1", Optional: true, Degradation: "不能查找已有笔记"},
			{ID: "notes.open.v1", Optional: true, Degradation: "不能打开关联笔记"},
			{ID: "rss.list_articles.v1", Optional: true, Degradation: "无法查看订阅资讯"},
			{ID: "notes.pick_and_append.v1", Optional: true, Degradation: "不能从行情页写入所选笔记"},
		},
	}}
}

// ID 无参数，返回协议命名空间字符串，无外部错误。
func (a *externalReads) ID() string { return a.spec.ID }

// Manifest 无参数，返回宿主允许装配的读能力和可选依赖，无外部错误。
func (a *externalReads) Manifest() module.Manifest { return a.spec }

// Mount 输入宿主路由，无返回值。该适配器仅参与能力注册，不新增对外 HTTP 路由。
func (*externalReads) Mount(chi.Router) {}

// Close 无参数，停止投递任务并返回 nil。进程生命周期仍归外部连接器管理器。
func (a *externalReads) Close() error { a.Stop(); return nil }

// Register 输入宿主上下文 h，返回能力命名或注册错误。使用标准 Broker 保留调用方声明、授权与循环检查。
func (a *externalReads) Register(h host.Context) error {
	a.bus = h.Bus()
	for _, spec := range a.spec.Capabilities {
		if err := h.Broker().Provide(a.ID(), spec, a.handler(spec.ID)); err != nil {
			return err
		}
	}
	// 外部程序只能贡献自身的只读条目，不能通过日历响应指定其他模块的链接或代宿主设置提醒。
	return h.Broker().ContributeExtension(a.ID(), "schedule.calendar_items.v1", a.calendarItems)
}

// calendarItems 输入请求上下文 ctx、已鉴权的日程调用者 caller 和日期区间 raw。
// 返回日历插槽允许的字段。代理或解码失败时返回错误，单条记录缺少身份或时间无效时忽略该条。
func (a *externalReads) calendarItems(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
	reply, err := a.handler("market-v2.calendar.v1")(ctx, caller, raw)
	if err != nil {
		return nil, err
	}
	data, ok := reply.(json.RawMessage)
	if !ok {
		return nil, broker.ErrCapabilityUnavailable
	}
	// 本地只声明消费的消息字段，丢弃提供者附带的私有属性及跨模块引用。
	var result struct {
		Items []struct {
			ID      string    `json:"id"`
			Ref     string    `json:"ref"`
			Title   string    `json:"title"`
			StartAt time.Time `json:"start_at"`
			EndAt   time.Time `json:"end_at"`
			AllDay  bool      `json:"all_day"`
		} `json:"items"`
	}
	if err := json.Unmarshal(data, &result); err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(result.Items))
	for _, item := range result.Items {
		if item.ID == "" || item.Ref == "" || item.StartAt.IsZero() || !item.EndAt.After(item.StartAt) {
			continue
		}
		items = append(items, map[string]any{
			"id": item.ID, "ref": item.Ref, "title": item.Title, "start_at": item.StartAt, "end_at": item.EndAt, "all_day": item.AllDay,
			"source": "market", "remind_minutes": -1, "link": map[string]string{"module": a.ID(), "tab": "detail-" + item.Ref},
		})
	}
	return map[string]any{"items": items}, nil
}

// registerArchiveExport 输入宿主总线 b 和只读导出函数 export，返回注册错误。旧命名空间保留受信只读别名与授权迁移协议。
// 外部连接器调用由内核校验清单授权，额外限定调用方类型和安装标识，拒绝同名网页或其他扩展读取旧备注。
func (a *externalReads) registerArchiveExport(b *broker.Broker, export func(context.Context) (json.RawMessage, error)) error {
	// 旧笔记、第三方调用者仍持有原始能力授权。只登记固定只读别名，复用同一实例信任检查和外部声明校验，不提供旧库在线查询。
	for _, name := range []string{"note_snapshot.v1", "watchlist.v1"} {
		legacy := module.CapabilitySpec{ID: "market." + name, Title: "行情兼容读取", Effect: "read", Visibility: "public"}
		if err := b.Provide("market", legacy, a.handler("market-v2."+name)); err != nil {
			return err
		}
	}
	spec := module.CapabilitySpec{ID: "market.migration_export.v1", Title: "导出旧版行情存档", PermissionLabel: "读取旧自选、提醒备注、笔记关联和显示偏好", Effect: "read", Visibility: "public"}
	// 输入请求上下文 ctx、经内核核验的调用者 caller 和空消息，返回只读快照或权限、存储错误。
	return b.Provide("market", spec, func(ctx context.Context, caller broker.Caller, _ json.RawMessage) (any, error) {
		if caller.Kind != module.KindConnector || caller.ID != a.ID() || caller.Internal {
			return nil, broker.ErrCapabilityDenied
		}
		return export(ctx)
	})
}

// enabled 给 Broker 的可用性检查使用，无参数，返回本机是否启用且已确认指定实例。
// 只查询内核的本机安装清单，缺失、未信任和读取失败均按不可用处理，不发起外部探活。
func (a *externalReads) enabled() bool {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	// 校验已确认的原始清单身份，避免别名恰好同名的其他连接器收到历史笔记中的标识。
	var listing struct {
		Connectors []struct {
			ID       string `json:"id"`
			Expected string `json:"expected_manifest_id"`
			Local    string `json:"local_state"`
			Manifest *struct {
				ID string `json:"id"`
			} `json:"manifest"`
		} `json:"connectors"`
	}
	if err := a.request(ctx, "GET", "/connectors/dynamic", nil, &listing); err != nil {
		return false
	}
	for _, entry := range listing.Connectors {
		if entry.ID != a.ID() || entry.Expected != a.ID() || entry.Local != "enabled" || entry.Manifest == nil || entry.Manifest.ID != a.ID() {
			continue
		}

		return true
	}
	return false
}

// handler 输入固定能力名 id，返回 Broker 处理器。路径只来自组合根清单，不使用调用者提供的路由。
func (a *externalReads) handler(id string) broker.HandlerFunc {
	// 输入请求上下文 ctx、已授权调用方和消息 raw。返回提供者的 JSON 或不可用错误，不透传代理故障细节。
	return func(ctx context.Context, caller broker.Caller, raw json.RawMessage) (any, error) {
		// 用户只授权宿主晨报消费本期统计。相同名称的扩展或其他已获普通报价权限的调用方均不得复用这项授权。
		if id == "market-v2.briefing.v1" && (caller.ID != "briefing" || caller.Kind != broker.BuiltinCaller("briefing").Kind) {
			return nil, broker.ErrCapabilityDenied
		}
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		// 每次请求仍由内核代理复核启用状态。限制入站大小，避免向行情端转发无关的大载荷。
		if len(raw) > 64<<10 {
			return nil, errors.New("外部能力请求过大")
		}
		// 旧版内核不保留 provides，因此发送业务输入前还需核对连接器主动提供的版本和只读声明。
		base := "/x/" + a.ID() + "/capabilities"
		var declarations struct {
			ID       string `json:"id"`
			Provides struct {
				Capabilities []module.CapabilitySpec `json:"capabilities"`
			} `json:"provides"`
		}
		if err := a.request(ctx, "GET", base, nil, &declarations); err != nil {
			return nil, err
		}
		for _, capability := range declarations.Provides.Capabilities {
			if declarations.ID == a.ID() && capability.ID == id && capability.Effect == "read" && capability.Visibility == "public" {
				var out json.RawMessage
				if len(raw) == 0 {
					raw = json.RawMessage("{}")
				}
				if err := a.request(ctx, "POST", base+"/"+id, raw, &out); err != nil {
					return nil, err
				}
				return out, nil
			}
		}
		return nil, broker.ErrCapabilityUnavailable
	}
}

// proxyReply 是受限的进程内响应缓冲，避免外部程序的错误大响应占满宿主内存。
type proxyReply struct {
	header   http.Header
	status   int
	buf      bytes.Buffer
	overflow bool
}

// Header 无参数，返回本次代理请求的独立响应头，不产生错误。
func (w *proxyReply) Header() http.Header { return w.header }

// WriteHeader 输入 HTTP 状态码 status，无返回值，仅保留首次响应状态。
func (w *proxyReply) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

// Write 接收分块数据 p，返回已写字节数和错误。超出上限拒绝整个结果，不能把截断内容当作完整快照。
func (w *proxyReply) Write(p []byte) (int, error) {
	if w.buf.Len()+len(p) > 4<<20 {
		w.overflow = true
		return 0, errors.New("外部能力响应过大")
	}
	w.WriteHeader(200)
	return w.buf.Write(p)
}

// request 输入上下文 ctx、固定方法 method、路径 path、消息 body 与接收指针 out。
// 返回代理或解码错误。保留取消信号，隔离外层路由参数，避免内部代理重用调用方的路由身份。
func (a *externalReads) request(ctx context.Context, method, path string, body []byte, out any) error {
	req, err := http.NewRequestWithContext(context.WithValue(ctx, chi.RouteCtxKey, (*chi.Context)(nil)), method, path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	reply := &proxyReply{header: make(http.Header)}
	a.proxy.ServeHTTP(reply, req)
	if reply.status != 200 || reply.overflow || json.Unmarshal(reply.buf.Bytes(), out) != nil {
		return broker.ErrCapabilityUnavailable
	}
	return nil
}
