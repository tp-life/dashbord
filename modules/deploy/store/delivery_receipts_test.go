// 本机交付回执只迁移结构。用旧版真实表记录证明升级不会猜测分组，也不会恢复执行权限。
package deploystore

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/tp-life/workbench/crypto"
	wbstore "github.com/tp-life/workbench/store"

	"dashbord/modules/deploy/domain/delivery"
)

// TestDeliveryReceiptUpgrade 接收 t（测试上下文），无返回值。升级前后的请求身份、结果、兼容性或防重不符合时失败。
func TestDeliveryReceiptUpgrade(t *testing.T) {
	dir := t.TempDir()
	cipher, err := crypto.LoadOrCreate(filepath.Join(dir, "master.key"))
	if err != nil {
		t.Fatal(err)
	}
	wb, err := wbstore.Open(filepath.Join(dir, "deploy.db"), cipher)
	if err != nil {
		t.Fatal(err)
	}
	defer wb.Close()
	// 临时库由测试独占。由内核逐版串行提交，先建到引入批次明细前的最后一个版本。
	versions := Migrations()
	if err = wb.MigrateModule("deploy", versions[:8]); err != nil {
		t.Fatal(err)
	}
	id, digest, now := uuid.NewString(), strings.Repeat("f", 64), time.Now().UTC()
	// 旧程序只能记录整批成功。单条插入不与外部写入竞争，模拟旧程序已正常关闭。
	if _, err = wb.DB().Exec("INSERT INTO deploy_delivery_receipts(id,digest,kind,action,status,started_at,finished_at) VALUES(?,?,'batch','deploy','success',?,?)", id, digest, now, now); err != nil {
		t.Fatal(err)
	}
	if err = wb.MigrateModule("deploy", versions); err != nil {
		t.Fatal(err)
	}
	st := NewStore(wb, Hooks{})
	old, err := st.DeliveryReceipt(id)
	if err != nil || old == nil || old.Status != "success" || len(old.Slots) != 0 || old.Match(digest) != nil {
		t.Fatal("升级覆盖旧回执", old, err)
	}
	claim := delivery.Receipt{ID: id, Digest: digest, Kind: "batch", Action: "deploy", StartedAt: now, Slots: []delivery.ReceiptSlot{{Wave: 1, Position: 1, State: "queued"}}}
	if ok, err := st.ClaimDelivery(claim); err != nil || ok {
		t.Fatal("同号可再次受理", ok, err)
	}
	if got, err := st.DeliveryReceipt(id); err != nil || got == nil || len(got.Slots) != 0 {
		t.Fatal("旧回执被追加位置", got, err)
	}
}
