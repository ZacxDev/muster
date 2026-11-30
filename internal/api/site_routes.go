package api

import (
	"net/http"
	"strings"

	"github.com/ZacxDev/muster/internal/siteroutes"
)

// siteRouteSegments derives, from mux patterns, the first path segments a
// site-relative link in rendered text may name (internal/siteroutes): the
// first segment of every GET route a browser is served — not one under a
// machine prefix (browserMachinePrefix), not a machine route
// (browserListenerMachineRoutes), not a doorless route the browser listener
// refuses, and not the JSON API (/api). A segment that is a wildcard (the
// root's {$}) is no segment.
//
// It reads the browser listener's own tables, so a door that becomes
// machine-only stops being linkable with no second list to update.
func siteRouteSegments(patterns []string) []string {
	var out []string
	for _, pat := range patterns {
		if !strings.HasPrefix(pat, http.MethodGet+" ") {
			continue
		}
		p := patternPath(pat)
		if browserMachinePrefix(p) != "" || browserListenerMachineRoutes[pat] {
			continue
		}
		if g, ok := browserListenerDoorlessRoutes[pat]; ok && g == browserRefused {
			continue
		}
		seg := strings.TrimPrefix(p, "/")
		if i := strings.IndexByte(seg, '/'); i >= 0 {
			seg = seg[:i]
		}
		if seg == "" || seg == "api" || strings.HasPrefix(seg, "{") {
			continue
		}
		out = append(out, seg)
	}
	return out
}

// patternRecorder records the patterns a registration makes.
type patternRecorder struct{ patterns []string }

func (m *patternRecorder) HandleFunc(pat string, _ func(http.ResponseWriter, *http.Request)) {
	m.patterns = append(m.patterns, pat)
}

func (m *patternRecorder) Handle(pat string, _ http.Handler) {
	m.patterns = append(m.patterns, pat)
}

// The set is installed when this package loads, from the same registration
// the server serves (RegisterRoutes: registerAll on a zero-value Server, which
// TestRegistrationIsIndependentOfDependencies keeps side-effect free), so
// every render in a program that serves muster's routes already has it.
func init() {
	rec := &patternRecorder{}
	RegisterRoutes(rec)
	siteroutes.Set(siteRouteSegments(rec.patterns))
}
