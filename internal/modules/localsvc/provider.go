package localsvc

import (
	"context"
	"io"
	"strings"

	"dashbord/internal/store"
)

// Provider knows how to discover, inspect and control one kind of local service.
type Provider interface {
	Kind() string
	Available() bool
	// Discover searches installed / running objects of this kind. q is a case-insensitive substring ("" = all).
	Discover(ctx context.Context, q string) ([]Candidate, error)
	Status(ctx context.Context, svc *store.LocalService) (*Status, error)
	// Control performs start | stop | restart | enable | disable.
	Control(ctx context.Context, svc *store.LocalService, action string) error
	// Logs returns recent log output (last n lines), following new output when follow is true.
	Logs(ctx context.Context, svc *store.LocalService, follow bool, n int) (io.ReadCloser, error)
	// ConfigFiles lists configuration files detected automatically for the service.
	ConfigFiles(ctx context.Context, svc *store.LocalService) ([]string, error)
}

// ConfigWriteHook is optionally implemented by providers that must react after a config file was saved.
// It returns a human readable note shown to the user.
type ConfigWriteHook interface {
	AfterConfigWrite(ctx context.Context, svc *store.LocalService, path string) (string, error)
}

// Inspector is optionally implemented by providers offering a raw read-only details view (e.g. docker inspect).
type Inspector interface {
	Inspect(ctx context.Context, svc *store.LocalService) (any, error)
}

var validActions = map[string]bool{"start": true, "stop": true, "restart": true, "enable": true, "disable": true}

func matchQuery(q string, fields ...string) bool {
	q = strings.ToLower(strings.TrimSpace(q))
	if q == "" {
		return true
	}
	for _, f := range fields {
		if strings.Contains(strings.ToLower(f), q) {
			return true
		}
	}
	return false
}

// tailFiles streams the last n lines of the given files (and follows them when follow is true).
func tailFiles(ctx context.Context, r Runner, files []string, follow bool, n int, sudo bool) (io.ReadCloser, error) {
	args := []string{"-n", itoa(n)}
	if follow {
		args = append(args, "-F")
	}
	args = append(args, "--")
	args = append(args, files...)
	return r.Stream(ctx, Cmd{Name: "tail", Args: args, Sudo: sudo})
}
