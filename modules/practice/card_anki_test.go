// 卡包交换只使用本次新建的内存库和上传文件，测试不打开工作台数据库。
package practice

import (
	"encoding/base64"
	"testing"
)

// TestAnkiIsolatedRoundTrip 接收测试上下文 t，无返回值。往返检查中文卡面、标签与私密来源拒绝，失败时报告断言。
func TestAnkiIsolatedRoundTrip(t *testing.T) {
	card := PracticeCard{ID: "local-card", Kind: "qa", Front: "何时使用队列？", Back: "需要先进先出时", Tags: []string{"数据结构"}}
	blob, err := writeAnki(t.Context(), []PracticeCard{card})
	if err != nil {
		t.Fatal(err)
	}
	rows, _, err := readAnki(t.Context(), base64.StdEncoding.EncodeToString(blob), nil)
	if err != nil || len(rows) != 1 || rows[0].Front != card.Front || rows[0].Back != card.Back || len(rows[0].Tags) != 1 || rows[0].Tags[0] != card.Tags[0] {
		t.Fatalf("卡面往返失败 %v，%+v", err, rows)
	}
	card.SourceKind = "interview"
	if data, err := writeAnki(t.Context(), []PracticeCard{card}); err == nil || len(data) > 0 {
		t.Fatal("私密卡片不得产生交换文件")
	}
}
