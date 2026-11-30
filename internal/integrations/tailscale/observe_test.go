package tailscale

import "testing"

func TestObserveReportsBackendStateChanges(t *testing.T) {
	in := &Integration{}
	n := 0
	in.OnChange = func() { n++ }
	for _, s := range []string{"NeedsLogin", "NeedsLogin", "Running", "Running", "Stopped"} {
		in.observe(s)
	}
	if n != 2 { // NeedsLogin→Running, Running→Stopped; the first reading is not a change
		t.Fatalf("OnChange called %d times, want 2", n)
	}
}
