package store

import (
	"testing"

	modhot "github.com/tp-life/dashbord/modules/hot"
)

func TestHotKeywordMatch(t *testing.T) {
	for _, c := range []struct {
		title, word string
		want        bool
	}{
		{"Go 1.25 released", "go", true},
		{"Go1.25 发布", "Go", true},
		{"用Go写数据库", "Go", true},
		{"Google I/O", "Go", false},
		{"He said so", "AI", false},
		{"Google 说 Go 很好", "Go", true},
		{"Modern C++ tips", "C++", true},
		{"iPhone 180", "18", false},
		{"某大厂宕机复盘", "宕机", true},
		{"任意", " ", false},
	} {
		if got := modhot.HotKeywordMatch(c.title, c.word); got != c.want {
			t.Errorf("%q in %q = %v", c.word, c.title, got)
		}
	}
}
