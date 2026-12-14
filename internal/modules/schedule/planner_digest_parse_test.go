package schedule

import "testing"

func TestParseNoteDigestItems(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
		ok   bool
	}{
		{"plain", `[{"note_id":"a","summary":"x"},{"note_id":"b","summary":"y"}]`, 2, true},
		{"fenced", "```json\n[{\"note_id\":\"a\",\"summary\":\"x\"}]\n```", 1, true},
		{"truncated", "```json\n[{\"note_id\":\"a\",\"summary\":\"x\",\"themes\":[\"t\"]},{\"note_id\":\"b\",\"summary\":\"被截", 1, true},
		{"truncated-fence-no-close", "```json\n[{\"note_id\":\"a\",\"themes\":[\"t\"]},{\"note_id\":\"b\",\"themes\":[\"u\"]", 1, true},
		{"single-object", `{"note_id":"a","summary":"x"}`, 1, true},
		{"empty", "", 0, false},
		{"cut-first", `[{"note_id":"a","summ`, 0, false},
	}
	for _, c := range cases {
		items, err := parseNoteDigestItems(c.in)
		if (err == nil) != c.ok || len(items) != c.want {
			t.Errorf("%s: got %d items err=%v, want %d ok=%v", c.name, len(items), err, c.want, c.ok)
		}
	}
}
