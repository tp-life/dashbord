// 全域检索测试仅使用本地协议样本，不依赖其他模块的表、仓储或测试工具。
package search

import (
	"context"
	"testing"
	"time"

	"github.com/tp-life/workbench/module"
)

// TestParseQuery 接收 t（*testing.T），无返回值。别名解析和标签过滤错误时失败。
func TestParseQuery(t *testing.T) {
	q := ParseQuery("@proj @warn #backend deploy bug", nil, nil, 20)
	if q.Term != "deploy bug" {
		t.Fatalf("term = %q, want %q", q.Term, "deploy bug")
	}
	if len(q.Modules) != 2 || q.Modules[0] != "projects" || q.Modules[1] != "warnings" {
		t.Fatalf("modules = %v", q.Modules)
	}
	if len(q.Tags) != 1 || q.Tags[0] != "backend" {
		t.Fatalf("tags = %v", q.Tags)
	}
}

// TestTimeoutCircuitBreaker 接收 t（*testing.T），无返回值。迟到结果泄漏或影响快速来源时失败。
func TestTimeoutCircuitBreaker(t *testing.T) {
	fast := funcProvider{
		id: "fast",
		fn: func(_ context.Context, _ SearchQuery) ([]SearchHit, error) {
			return []SearchHit{{Entity: EntityRef{Module: "fast", Type: "item", ID: "1"}, Title: "hello", Score: 90}}, nil
		},
	}
	slow := funcProvider{
		id: "slow",
		fn: func(ctx context.Context, _ SearchQuery) ([]SearchHit, error) {
			select {
			case <-time.After(300 * time.Millisecond):
				return []SearchHit{{Entity: EntityRef{Module: "slow", Type: "item", ID: "2"}, Title: "late", Score: 100}}, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
	}
	m := New(fast, slow)
	m.ProviderTimeout = 60 * time.Millisecond

	start := time.Now()
	res := m.Search(context.Background(), ParseQuery("hello", nil, nil, 20))
	if time.Since(start) > 220*time.Millisecond {
		t.Fatalf("search took too long: %v", time.Since(start))
	}
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "fast" {
		t.Fatalf("unexpected hits: %+v", res.Hits)
	}
	if len(res.TimedOutModules) != 1 || res.TimedOutModules[0] != "slow" {
		t.Fatalf("expected slow in timedOut, got %v", res.TimedOutModules)
	}
}

// indexFixture 仅描述检索协议的独立输入输出，不复制来源实现。
type indexFixture struct {
	module.Module
	owner, match, reply string
}

// ID 无参数，返回测试来源标识，无错误。
func (f indexFixture) ID() string { return f.owner }

// SearchIndexV1 接收上下文、关键词、标签、上限和授权标志，按关键词返回固定 JSON 样本，无错误。
func (f indexFixture) SearchIndexV1(_ context.Context, term string, _ []string, _ int, _ bool) ([]byte, error) {
	if term != f.match {
		return []byte("[]"), nil
	}
	return []byte(f.reply), nil
}

// TestDefaultProvidersAcrossModules 接收 t（*testing.T），无返回值，组装、隔离、权限或导航错误时失败。
func TestDefaultProvidersAcrossModules(t *testing.T) {
	sources := []module.Module{
		indexFixture{owner: "warnings", match: "重构", reply: `[{"kind":"warning","id":"w1","title":"不要盲目重构","link":{"module":"other"}}]`},
		indexFixture{owner: "books", match: "DDIA", reply: `[{"kind":"book","id":"b1","title":"DDIA"}]`},
		indexFixture{owner: "local", match: "Redis", reply: `[{"kind":"service","id":"ls1","title":"Redis Dev"}]`},
		indexFixture{owner: "rss", match: "Redis", reply: `{}`},
	}
	// 读取网络节点的样本只返回宿主投影，无外部连接。
	m := New(DefaultProviders(sources, func(context.Context) []NetworkPeer {
		return []NetworkPeer{{ID: "peer1", HostName: "mac-studio", IP: "100.64.0.1", Online: true}}
	})...)

	// 回复中伪造的链接不得改变跳转来源。
	res := m.Search(context.Background(), ParseQuery("@warn 重构", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "warnings" || res.Hits[0].Entity.ID != "w1" || res.Hits[0].Link.Module != "warnings" {
		t.Fatalf("warning search failed: %+v", res.Hits)
	}

	// 未提供能力总线时，即使宿主有数据库，也不能绕过项目所有者查询。标签正例在宿主契约测试中覆盖。
	res = m.Search(context.Background(), ParseQuery("@proj #v4 Alpha", nil, nil, 20))
	if len(res.Hits) != 0 {
		t.Fatalf("缺少项目能力仍返回结果: %+v", res.Hits)
	}

	// 书籍别名保持兼容。
	res = m.Search(context.Background(), ParseQuery("@book DDIA", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "books" {
		t.Fatalf("book search failed: %+v", res.Hits)
	}

	// 单个来源返回畸形响应时，仍可显示本机服务和网络节点。
	res = m.Search(context.Background(), ParseQuery("Redis", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "local" || len(res.FailedModules) != 1 || res.FailedModules[0] != "rss" {
		t.Fatalf("local search failed: %+v", res.Hits)
	}
	res = m.Search(context.Background(), ParseQuery("@net mac-studio", nil, nil, 20))
	if len(res.Hits) != 1 || res.Hits[0].Entity.Module != "network" {
		t.Fatalf("network search failed: %+v", res.Hits)
	}
}
