package connector

import "testing"

func TestCombineRuntime(t *testing.T) {
	svc := func(states ...string) []ServiceRuntime {
		out := make([]ServiceRuntime, len(states))
		for i, s := range states {
			out[i].State = s
		}
		return out
	}
	cases := []struct {
		in   []ServiceRuntime
		want string
	}{
		{nil, RuntimeUnknown},
		{svc(RuntimeRunning), RuntimeRunning},
		{svc(RuntimeRunning, RuntimeStopped), RuntimeStopped},
		{svc(RuntimeNotInstalled, RuntimeStopped), RuntimeNotInstalled},
		{svc(RuntimeRunning, RuntimeFailed, RuntimeStopped), RuntimeFailed},
		{svc(RuntimeRunning, "weird"), RuntimeUnknown},
	}
	for _, c := range cases {
		if got := combineRuntime(c.in); got != c.want {
			t.Errorf("%v: got %s, want %s", c.in, got, c.want)
		}
	}
}
