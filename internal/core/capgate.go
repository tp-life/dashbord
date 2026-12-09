package core

import (
	"net/http"
	"regexp"
	"strings"

	"dashbord/internal/features"
)

// capRule maps API routes to the host capability they need. Patterns use chi syntax relative to
// /api: {param} matches one segment, a trailing /* matches the rest of the path. An empty method
// matches every method. TestCapRulesMatchRoutes keeps this table in step with the real router.
type capRule struct {
	method  string
	pattern string
	cap     string
	re      *regexp.Regexp
}

var capRules = compileCapRules([]capRule{
	// 本机服务: the whole module acts on this host (systemctl, journalctl, docker, sudo config edits).
	{"", "/local/*", features.CapLocalServices, nil},

	// Projects: commands and file writes inside local checkouts.
	{http.MethodPost, "/projects-hub/{id}/scripts/run", features.CapProjectScripts, nil},
	{http.MethodPost, "/projects-hub/{id}/release", features.CapProjectScripts, nil},
	{http.MethodPut, "/projects-hub/{id}/ci/local/{file}", features.CapProjectScripts, nil},
	{http.MethodPost, "/projects-hub/{id}/ci/templates/{tid}", features.CapProjectScripts, nil},

	// Deploy: local filesystem, local key files, local builds.
	{"", "/fs/*", features.CapFileBrowser, nil},
	{http.MethodPut, "/hosts/{id}/local-key-path", features.CapFileBrowser, nil},
	{http.MethodPost, "/projects/{id}/artifacts/import-local", features.CapFileBrowser, nil},
	{http.MethodGet, "/projects/{id}/ws/build", features.CapLocalBuild, nil},

	// Practice: compile & run user code.
	{http.MethodPost, "/practice/problems/{slug}/run", features.CapCodeRunner, nil},

	// Connectors: installing / controlling tools on this host, and its local shell.
	{http.MethodPost, "/connectors/{id}/install", features.CapLocalInstall, nil},
	{http.MethodPost, "/connectors/{id}/service", features.CapLocalInstall, nil},
	{http.MethodPost, "/connectors/dynamic/{id}/service", features.CapLocalInstall, nil},
	{http.MethodPost, "/connectors/dynamic/{id}/install", features.CapLocalInstall, nil},
	{http.MethodPut, "/connectors/dynamic/{id}/service-unit", features.CapLocalServices, nil},
	{http.MethodDelete, "/connectors/dynamic/{id}/service-unit", features.CapLocalServices, nil},
	{"", "/x/proxyd/remote/terminal", features.CapLocalTerminal, nil},

	// frpc on this machine.
	{http.MethodPost, "/frp/clients/local", features.CapLocalFrpc, nil},
	{"", "/frp/local/*", features.CapLocalFrpc, nil},

	// The panel's own service unit.
	{http.MethodPut, "/settings/autostart", features.CapAutostart, nil},

	// Helper binaries and plugin dev paths on this host.
	{http.MethodPut, "/rss/video/local-settings", features.CapToolBinaries, nil},
	{http.MethodPost, "/rss/video/ytdlp/update", features.CapToolBinaries, nil},
	{http.MethodPost, "/plugins/dev/link", features.CapToolBinaries, nil},
})

func compileCapRules(rules []capRule) []capRule {
	for i := range rules {
		rules[i].re = patternRegexp(rules[i].pattern)
	}
	return rules
}

var paramRe = regexp.MustCompile(`\{[^/}]+\}`)

func patternRegexp(p string) *regexp.Regexp {
	rest := strings.HasSuffix(p, "/*")
	p = strings.TrimSuffix(p, "/*")
	parts := paramRe.Split(p, -1)
	for i := range parts {
		parts[i] = regexp.QuoteMeta(parts[i])
	}
	expr := strings.Join(parts, `[^/]+`)
	if rest {
		expr += `(/.*)?`
	}
	return regexp.MustCompile("^" + expr + "/?$")
}

// capabilityFor returns the capability an /api request needs, or "" for none.
func capabilityFor(method, apiPath string) string {
	for _, r := range capRules {
		if r.method != "" && r.method != method {
			continue
		}
		if r.re.MatchString(apiPath) {
			return r.cap
		}
	}
	return ""
}

// capabilityMiddleware enforces capRules on /api routes.
func (s *Server) capabilityMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.Capabilities != nil {
			if id := capabilityFor(r.Method, strings.TrimPrefix(r.URL.Path, "/api")); id != "" {
				if cp := s.Capabilities.Get(id); cp.Status != features.CapAvailable {
					features.WriteUnavailable(w, cp)
					return
				}
			}
		}
		next.ServeHTTP(w, r)
	})
}
