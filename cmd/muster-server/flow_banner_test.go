package main

import (
	"strings"
	"testing"

	"github.com/ZacxDev/muster/internal/api"
	"github.com/ZacxDev/muster/internal/flows"
)

// TestAnUnsetAgentDenyWordListIsALoudLine: the agent door's deployment word
// list fails OPEN when unset (only the generic patterns screen agent text), so
// the unset state is a WARNING naming the variable and what is not screened —
// and the set state says how many names are in force.
func TestAnUnsetAgentDenyWordListIsALoudLine(t *testing.T) {
	onOut, offOut := bannerBothDirections(t)
	off := lineNaming(offOut, envFlowAgentDenyWords)
	for _, want := range []string{"WARNING", "UNSET", "GENERIC patterns only"} {
		if !strings.Contains(off, want) {
			t.Errorf("the unset line lacks %q: %q", want, off)
		}
	}
	if on := lineNaming(onOut, envFlowAgentDenyWords); !strings.Contains(on, "1 deployment name(s)") || strings.Contains(on, "WARNING") {
		t.Errorf("the set line = %q; want the count of names and no warning", on)
	}
}

// TestBrowserFlowsSayTheyAreDeprecated: with the flow queue on (ext.Flows set,
// which is every install with a database) the boot log carries exactly one
// DEPRECATED warning for browser flows; with it off there is none.
func TestBrowserFlowsSayTheyAreDeprecated(t *testing.T) {
	const marker = "WARNING — DEPRECATED: browser flows"
	on := renderBannerWithPool(t, config{}, api.Extensions{Flows: bannerStubFlows{}}, nil)
	if n := strings.Count(on, marker); n != 1 {
		t.Errorf("flows on: %d deprecation lines; want 1:\n%s", n, on)
	}
	if off := renderBannerWithPool(t, config{}, api.Extensions{}, nil); strings.Contains(off, marker) {
		t.Errorf("flows off: the deprecation line is printed:\n%s", off)
	}
}

// bannerStubFlows is present-but-inert: the banner only asks whether the flow
// store is wired.
type bannerStubFlows struct{ flows.Store }
