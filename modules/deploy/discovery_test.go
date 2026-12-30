// 只装配部署所有者与内核能力总线，验证项目缺席时仍能提供受限导航和区间统计。
package deploy

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"dashbord/modules/deploy/deploytest"
	"dashbord/modules/deploy/model"
	"dashbord/modules/deploy/records"
	"github.com/tp-life/workbench/broker"
)

// TestDeploymentDiscovery 接收 t（*testing.T），无返回值。越权、助手按地址命中、泄露额外字段或统计边界错误时失败。
func TestDeploymentDiscovery(t *testing.T) {
	st := deploytest.Open(t)
	srv := NewServer(st, nil)
	enabled := true
	// 接收 id（模块名），返回当前是否可用，无错误。用同一总线模拟运行期间停用提供者。
	b := broker.New(func(id string) bool { return id != "deploy" || enabled }, nil)
	srv.RegisterCapabilities(b)
	host, err := st.CreateHost(deploymodel.HostInput{Name: "生产机", Host: "192.0.2.19", Username: "private-user"})
	if err != nil {
		t.Fatal(err)
	}
	from := time.Date(2026, 12, 28, 0, 0, 0, 0, time.UTC)
	to := from.AddDate(0, 0, 7)
	// 单线程夹具预置两条保留失效项目标识的实例，单条语句提交，不需要跨模块事务。
	_, err = st.Kernel.DB().Exec(`INSERT INTO deployments
        (id,project_id,host_id,remote_dir,service_name,last_deployed_at,created_at,updated_at)
        VALUES ('a','missing',?,'/private','api',?,?,?),('b','missing',?,'/private','worker',?,?,?)`,
		host.ID, from, from, from, host.ID, to, to, to)
	if err != nil {
		t.Fatal(err)
	}
	panel := json.RawMessage(`{"query":"192.0.2","limit":6,"for_ai":false}`)
	ai := json.RawMessage(`{"query":"192.0.2","limit":6,"for_ai":true}`)
	user := broker.BuiltinCaller("search")
	if _, err = b.Call(t.Context(), user, searchTargetsV1, panel); err == nil {
		t.Fatal("通用入口不应读取部署摘要")
	}
	if _, err = b.CallLocal(t.Context(), broker.BuiltinCaller("other"), searchTargetsV1, panel); !errors.Is(err, broker.ErrCapabilityDenied) {
		t.Fatal("越权调用", err)
	}
	// 接收 query（json.RawMessage，调用消息），返回已解码摘要数组。查询失败、协议错误或泄露敏感字段时终止用例。
	read := func(query json.RawMessage) []records.TargetSummary {
		t.Helper()
		v, err := b.CallLocal(t.Context(), user, searchTargetsV1, query)
		raw, ok := v.([]byte)
		var hits []records.TargetSummary
		if err != nil || !ok || bytes.Contains(raw, []byte("private-user")) || bytes.Contains(raw, []byte("/private")) || json.Unmarshal(raw, &hits) != nil {
			t.Fatal("检索响应无效", err)
		}
		return hits
	}
	if hits := read(panel); len(hits) != 1 || hits[0].Address != host.Host {
		t.Fatal("面板地址检索结果不符", hits)
	}
	if hits := read(ai); len(hits) != 0 {
		t.Fatal("助手可通过地址反查主机", hits)
	}
	if hits := read(json.RawMessage(`{"query":"","limit":3,"for_ai":true}`)); len(hits) != 3 || hits[0].Address != "" || hits[1].Title != "worker" {
		t.Fatal("混合摘要不符", hits)
	}
	sec, err := srv.WeeklyStats(t.Context(), from, to)
	if err != nil || len(sec.Metrics) != 1 || sec.Metrics[0].Current != 1 {
		t.Fatal("活跃实例统计错误", sec, err)
	}
	enabled = false
	if _, err = b.CallLocal(t.Context(), user, searchTargetsV1, panel); !errors.Is(err, broker.ErrCapabilityUnavailable) {
		t.Fatal("停用后仍可检索", err)
	}
}
