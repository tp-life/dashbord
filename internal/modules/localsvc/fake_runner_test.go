package localsvc

import (
	"context"
	"fmt"
	"io"
	"strings"
	"sync"
)

// fakeRunner replays canned outputs keyed by the full command line and records every call.
type fakeRunner struct {
	mu      sync.Mutex
	outputs map[string]string
	errs    map[string]error
	calls   []Cmd
	paths   map[string]bool
}

func newFakeRunner() *fakeRunner {
	return &fakeRunner{outputs: map[string]string{}, errs: map[string]error{}, paths: map[string]bool{}}
}

func key(c Cmd) string { return strings.TrimSpace(c.Name + " " + strings.Join(c.Args, " ")) }

func (f *fakeRunner) on(cmdline, out string)       { f.outputs[cmdline] = out }
func (f *fakeRunner) fail(cmdline string, e error) { f.errs[cmdline] = e }

func (f *fakeRunner) Run(_ context.Context, c Cmd) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, c)
	k := key(c)
	if e, ok := f.errs[k]; ok {
		return nil, e
	}
	if out, ok := f.outputs[k]; ok {
		return []byte(out), nil
	}
	return nil, fmt.Errorf("fakeRunner: unexpected command %q", k)
}

func (f *fakeRunner) Stream(ctx context.Context, c Cmd) (io.ReadCloser, error) {
	b, err := f.Run(ctx, c)
	if err != nil {
		return nil, err
	}
	return io.NopCloser(strings.NewReader(string(b))), nil
}

func (f *fakeRunner) LookPath(name string) bool { return f.paths[name] }

func (f *fakeRunner) lastCall() Cmd {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}
