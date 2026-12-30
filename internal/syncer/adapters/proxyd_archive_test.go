// 代理整机备份范围只由临时宿主的连接配置决定，不访问开发机的代理端口。
package adapters_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"dashbord/internal/store"
	"dashbord/internal/syncer/adapters"
	"github.com/tp-life/workbench/crypto"
)

// TestProxydDeviceBackupSelection 接收 t（测试上下文），无返回值。未配置即导出、
// 已配置却忽略、客户端缺席被解释为可跳过或取消查询被吞掉时失败。
func TestProxydDeviceBackupSelection(t *testing.T) {
	// 只创建宿主连接器仓储，避免无关模块的装配影响本机配置是否存在的判断。
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(dir, "dashbord.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ad := adapters.NewProxydAdapter(st, &mockProxyd{})
	if include, err := ad.IncludeInDeviceBackupV1(t.Context()); err != nil || include {
		t.Fatal("未保存配置时不应连接默认代理", err)
	}
	// 只保存一条合成连接，模拟曾经设置后暂停的设备。单条保存由仓储管理，无需测试持有额外锁。
	if _, err := st.SaveConnector(store.SyncModProxyd, store.ConnectorInput{
		Settings: map[string]string{"url": "http://127.0.0.1:1"},
	}); err != nil {
		t.Fatal(err)
	}
	if include, err := ad.IncludeInDeviceBackupV1(t.Context()); err != nil || !include {
		t.Fatal("已保存的连接被遗漏", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := ad.IncludeInDeviceBackupV1(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal("已取消的配置查询仍然成功", err)
	}
	absent := adapters.NewProxydAdapter(st, nil)
	if _, err := absent.IncludeInDeviceBackupV1(t.Context()); err == nil {
		t.Fatal("客户端缺席不应交付空快照")
	}
}
