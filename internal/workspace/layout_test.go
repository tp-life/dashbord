package workspace

import (
	"reflect"
	"testing"

	"dashbord/internal/store"
)

func TestArrange(t *testing.T) {
	cases := []struct {
		name    string
		saved   store.WorkbenchLayout
		visible []string
		want    Layout
	}{
		{
			name:    "never saved keeps default order",
			visible: []string{"deploy", "local", "proxyd"},
			want:    Layout{Order: []string{"deploy", "local", "proxyd"}, Hidden: []string{}},
		},
		{
			name:    "saved order, newly enabled tool appended",
			saved:   store.WorkbenchLayout{Order: []string{"local", "deploy"}},
			visible: []string{"deploy", "local", "tailscale"},
			want:    Layout{Order: []string{"local", "deploy", "tailscale"}, Hidden: []string{}},
		},
		{
			name:    "disabled and removed modules skipped, hidden filtered to visible",
			saved:   store.WorkbenchLayout{Order: []string{"proxyd", "gone", "local", "deploy"}, Hidden: []string{"proxyd", "deploy"}},
			visible: []string{"deploy", "local"},
			want:    Layout{Order: []string{"local", "deploy"}, Hidden: []string{"deploy"}},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Arrange(c.saved, c.visible); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestMergeKeepsDisabledToolPosition(t *testing.T) {
	known := []string{"deploy", "local", "proxyd", "tailscale"}
	saved := store.WorkbenchLayout{Order: []string{"local", "proxyd", "deploy", "tailscale"}, Hidden: []string{"tailscale"}}

	// proxyd and tailscale are disabled; the user swaps deploy and local. Each disabled tool is
	// re-anchored after the module that preceded it: proxyd after local, tailscale after deploy.
	visible := []string{"deploy", "local"}
	got := Merge(saved, Layout{Order: []string{"deploy", "local"}}, visible, known)
	want := store.WorkbenchLayout{Order: []string{"deploy", "tailscale", "local", "proxyd"}, Hidden: []string{"tailscale"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}

	// Re-enabling proxyd shows it right after local again.
	if lay := Arrange(got, []string{"deploy", "local", "proxyd"}); !reflect.DeepEqual(lay.Order, []string{"deploy", "local", "proxyd"}) {
		t.Fatalf("arrange after enable: %v", lay.Order)
	}
}

func TestMergeLeadingDisabledAndUnknown(t *testing.T) {
	known := []string{"deploy", "local", "proxyd"}
	saved := store.WorkbenchLayout{Order: []string{"proxyd", "removed", "local", "deploy"}}
	got := Merge(saved, Layout{Order: []string{"deploy", "local"}, Hidden: []string{"local", "bogus"}}, []string{"deploy", "local"}, known)
	want := store.WorkbenchLayout{Order: []string{"proxyd", "deploy", "local"}, Hidden: []string{"local"}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestMergeEditOmitsVisibleModule(t *testing.T) {
	known := []string{"deploy", "local", "proxyd"}
	visible := []string{"deploy", "local", "proxyd"}
	// A stale UI that does not know proxyd yet must not drop it.
	got := Merge(store.WorkbenchLayout{}, Layout{Order: []string{"local", "deploy", "local"}}, visible, known)
	if want := []string{"local", "deploy", "proxyd"}; !reflect.DeepEqual(got.Order, want) {
		t.Fatalf("got %v, want %v", got.Order, want)
	}
}
