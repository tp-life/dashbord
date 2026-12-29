// 旧版宿主升级测试只在临时库构造历史格式，不依赖已删除的业务模块。
package store

import (
	"encoding/json"
	"slices"
	"testing"
	"time"
)

// TestLegacyWatchArchive 输入临时测试上下文 t，无返回值。旧表缺列、日期或布尔类型丢失时报告失败。
func TestLegacyWatchArchive(t *testing.T) {
	s := openStoreForConnectorTest(t)
	now := time.Now().UTC().Truncate(time.Second)
	// 仅此测试使用该临时库，逐条构造冻结版本数据，无并发写入或事务可见性要求。
	for _, query := range []string{
		"INSERT INTO market_watchlist(ref,board,group_name,created_at) VALUES ('us:AAPL','us','观察',?)",
		"INSERT INTO market_note_links(ref,note_id,created_at) VALUES ('us:AAPL','n1',?)",
		"INSERT INTO market_alerts(id,ref,kind,value,enabled,created_at) VALUES ('a1','us:AAPL','above',42,1,?)",
	} {
		if _, err := s.db.Exec(query, now); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveAppSettingJSON("market", map[string]string{"up_color": "green"}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{0, 15} {
		if want != 0 {
			// 模拟已由旧版本升级过的设备，只修改测试夹具，生产读取不能自行补列。
			if _, err := s.db.Exec("ALTER TABLE market_alerts ADD COLUMN cooldown_min INTEGER NOT NULL DEFAULT 15"); err != nil {
				t.Fatal(err)
			}
		}
		raw, err := s.ExportLegacyWatchArchive(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		var archive struct {
			Version int
			Items   []struct {
				Group   string
				Created time.Time `json:"created_at"`
			}
			Alerts []struct {
				Enabled  bool
				Cooldown int `json:"cooldown_min"`
			}
			Links []struct {
				Note string `json:"note_id"`
			}
			Settings map[string]string
		}
		if err := json.Unmarshal(raw, &archive); err != nil {
			t.Fatal(err)
		}
		if archive.Version != 1 || len(archive.Items) != 1 || archive.Items[0].Group != "观察" || !archive.Items[0].Created.Equal(now) ||
			len(archive.Alerts) != 1 || !archive.Alerts[0].Enabled || archive.Alerts[0].Cooldown != want ||
			len(archive.Links) != 1 || archive.Links[0].Note != "n1" || archive.Settings["up_color"] != "green" {
			t.Fatalf("旧存档内容不符 %s", raw)
		}
	}
}

// TestRetiredFeaturePreferences 输入测试上下文 t，无返回值。旧开关复活、布局位置丢失或重复时报告失败。
func TestRetiredFeaturePreferences(t *testing.T) {
	s := openStoreForConnectorTest(t)
	if err := s.SaveLocalFeatures(map[string]bool{"market": true, "notes": true}); err != nil {
		t.Fatal(err)
	}
	features, err := s.GetLocalFeatures()
	if err != nil || len(features) != 1 || !features["notes"] {
		t.Fatal(features, err)
	}
	settings, err := DecodeSyncSettings([]byte(`{"modules":{"market":true,"notes":true}}`), DefaultSyncSettings())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := settings.Modules["market"]; ok || !settings.Modules["notes"] || slices.Contains(AllSyncModules, "market") {
		t.Fatal(settings.Modules)
	}
	const cn = "connector:market-v2:cn"
	layout := WorkbenchLayout{Order: []string{"market-cn", "notes", cn}, Side: []string{"market-cn"}, Hidden: []string{"market-hk"}, Spans: map[string]int{"market-cn": 3, cn: 6}}
	if err := s.SyncSaveWorkbenchLayout(layout); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetWorkbenchLayout()
	if err != nil || !slices.Equal(got.Order, []string{"notes", cn}) || !slices.Equal(got.Side, []string{cn}) ||
		!slices.Equal(got.Hidden, []string{"connector:market-v2:hk"}) || len(got.Spans) != 1 || got.Spans[cn] != 6 {
		t.Fatal(got, err)
	}
}
