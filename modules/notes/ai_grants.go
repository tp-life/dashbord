// 知识库的授权、模型快照和工作台协议适配器均只驻留本机。授权、撤销票据和对话不进入同步与备份。
package notes

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/ai"
	"github.com/tp-life/workbench/broker"
)

const searchCapabilityID = "search.query.v1"

// evidenceSearch 为笔记侧只读端口，只接受工作台公开的检索结果和导航指针，不允许进一步读取来源模块。
type evidenceSearch interface {
	Search(context.Context, string) ([]AIEvidenceItem, error)
}

type brokerEvidenceSearch struct{ b *broker.Broker }
type aiSourceLink struct {
	Module string `json:"module"`
	Tab    string `json:"tab,omitempty"`
	Ref    string `json:"ref,omitempty"`
}
type evidenceQuery struct {
	Query string `json:"query"`
	Limit int    `json:"limit"`
}
type evidenceMatches struct {
	Hits []struct {
		Entity          struct{ Module, Type, ID string } `json:"entity"`
		Title, Subtitle string
		Locked          bool
		UpdatedAt       string `json:"updated_at"`
		Link            aiSourceLink
	} `json:"hits"`
}

// Search 以 ctx（context.Context）及 q（检索词字符串）请求宿主的 AI 可见结果。返回证据片段，能力缺失、拒绝或超时时报错。
func (a brokerEvidenceSearch) Search(ctx context.Context, q string) ([]AIEvidenceItem, error) {
	result, err := broker.Cap[evidenceQuery, evidenceMatches](searchCapabilityID).Invoke(ctx, a.b, "notes", evidenceQuery{q, 40})
	if err != nil {
		return nil, errors.New("工作台检索不可用，请检查权限或改选笔记范围")
	}
	items := []AIEvidenceItem{}
	for _, h := range result.Hits {
		// 自身资料必须通过笔记的继承核权和版本化段落定位，不允许宿主摘要绕过本地规则。
		if h.Locked || h.Entity.Module == "" || h.Entity.Module == "notes" || h.Entity.ID == "" || h.Link.Module != h.Entity.Module || strings.TrimSpace(h.Title) == "" {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, h.UpdatedAt)
		items = append(items, AIEvidenceItem{Link: &h.Link, SourceID: h.Entity.Type + ":" + h.Entity.ID, NoteUpdatedAt: at, NoteTitle: truncateRunes(h.Title, 180), Snippet: truncateRunes(h.Subtitle, 600)})
	}
	return items, nil
}

// frozenAI 对本次请求固定目的地，避免核权后、发包前切换供应商。密钥只存在于本次调用栈中。
type frozenAI struct{ config ai.Settings }

// GetAISettings 无参数，返回已核验的模型配置副本，读取内存不会出错。
func (f frozenAI) GetAISettings() (ai.Settings, error) { return f.config, nil }

// SaveAISettings 接收配置和清密钥标记，始终拒绝写入并返回错误，避免快照被复用为可变配置。
func (f frozenAI) SaveAISettings(ai.Settings, bool) (ai.Settings, error) {
	return ai.Settings{}, errors.New("模型快照只读")
}

// aiDestination 无参数，返回固定模型、面向用户的提供方与供服务端比较的配置摘要，未配置时仅允许本地预览。
func (m *Module) aiDestination() (DiagramLLM, string, string) {
	if m.AI == nil || !m.AI.Configured() {
		return nil, "未配置模型", ""
	}
	a, ok := m.AI.(kernelLLM)
	if !ok {
		return m.AI, "宿主注入的模型", fmt.Sprintf("%T", m.AI)
	}
	c, err := a.svc.Settings()
	if err != nil || c.APIKey == "" {
		return nil, "未配置模型", ""
	}
	svc := ai.New(frozenAI{c})
	svc.ProxyResolver = a.svc.ProxyResolver
	svc.Providers = a.svc.Providers
	// 显示域名而不返回路径中的凭据及查询参数，完整地址仍参与授权比对。
	host := ""
	if u, err := url.Parse(c.BaseURL); err == nil {
		host = u.Host
	}
	return kernelLLM{svc}, strings.TrimSpace(c.Provider + " · " + c.Model + " " + host), aiDigest(c.Provider, c.BaseURL, c.Model, c.ViaProxy, c.APIKey)
}

type aiGrant struct {
	digest  string
	expires time.Time
	cancel  context.CancelFunc
}
type aiGrants struct {
	mu      sync.Mutex
	records map[string]aiGrant
}

// aiDigest 对内部 JSON 值列表生成不可逆校验字符串，不保留原始正文；不支持序列化的值不能获权。
func aiDigest(values ...any) string {
	b, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

// issue 接收用途绑定摘要字符串，返回仅本次运行有效的随机凭据。互斥保护并发回收，超限淘汰最旧记录。
func (g *aiGrants) issue(digest string) string {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.records == nil {
		g.records = make(map[string]aiGrant)
	}
	now := time.Now()
	oldest := ""
	for k, v := range g.records {
		if v.expires.Before(now) {
			if v.cancel != nil {
				v.cancel()
			}
			delete(g.records, k)
			continue
		}
		if oldest == "" || v.expires.Before(g.records[oldest].expires) {
			oldest = k
		}
	}
	if len(g.records) >= 512 {
		g.revokeLocked(oldest)
	}
	id := uuid.NewString()
	g.records[id] = aiGrant{digest: digest, expires: now.Add(30 * time.Minute)}
	return id
}

// check 将 id 和摘要字符串与未过期记录比较，返回是否匹配；可选 cancel（context.CancelFunc）原子占用发送权，拒绝重放。
func (g *aiGrants) check(id, digest string, cancel context.CancelFunc) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	v, ok := g.records[id]
	if !ok || digest == "" || v.digest != digest || v.cancel != nil || time.Now().After(v.expires) {
		return false
	}
	if cancel != nil {
		v.cancel = cancel
		g.records[id] = v
	}
	return true
}

// revokeLocked 在持锁时撤销字符串凭据并取消待发请求。无返回值，缺失记录也视为成功。
func (g *aiGrants) revokeLocked(id string) {
	if v := g.records[id]; v.cancel != nil {
		v.cancel()
	}
	delete(g.records, id)
}

// revoke 接收本机凭据字符串，串行化撤权与发起操作。无返回值，重复撤销不会报错。
func (g *aiGrants) revoke(id string) { g.mu.Lock(); defer g.mu.Unlock(); g.revokeLocked(id) }

// consume 接收凭据与期望摘要字符串，在同一临界区比较并删除，返回是否成功。失配不产生业务写入，无异常。
func (g *aiGrants) consume(id, digest string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	v, ok := g.records[id]
	if !ok || digest == "" || v.digest != digest || v.cancel != nil || time.Now().After(v.expires) {
		return false
	}
	delete(g.records, id)
	return true
}
