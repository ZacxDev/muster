package mirror

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// TestSpawnKindOfTellsTheThreePrefacesApart: each of muster's three prefaces
// is its own kind (the host chief's is three components PR 5a), none is a
// prefix of another, and a prompt with none of them — or one with a preface
// that is not at its start — is no spawn at all.
func TestSpawnKindOfTellsTheThreePrefacesApart(t *testing.T) {
	for _, c := range []struct {
		prompt, kind string
		ok           bool
	}{
		{SpawnPreface + " on host-a, in a fresh git worktree", SpawnKindAgent, true},
		{OfficerSpawnPreface + ".\n\nYou are officer a:b", SpawnKindOfficer, true},
		{ChiefSpawnPreface + ".\n\nYou are chief", SpawnKindChief, true},
		{"update", "", false},
		{"say " + ChiefSpawnPreface, "", false},
		{"", "", false},
	} {
		kind, ok := SpawnKindOf(c.prompt)
		if kind != c.kind || ok != c.ok || HasSpawnPreface(c.prompt) != c.ok {
			t.Errorf("SpawnKindOf(%.40q) = %q %v; want %q %v", c.prompt, kind, ok, c.kind, c.ok)
		}
	}
	all := []string{SpawnPreface, OfficerSpawnPreface, ChiefSpawnPreface}
	for i, a := range all {
		for j, b := range all {
			if i != j && strings.HasPrefix(a, b) {
				t.Errorf("preface %q begins with preface %q: SpawnKindOf could not tell them apart", a, b)
			}
		}
	}
}

// TestAHelloOffersOpenCodeOnlyBesideTheSend: the hub keeps opencode from a
// hello only when the same hello advertises the gated send (Msg.OpenCodeSend):
// the spawn posts the first prompt through that API. claude is kept either
// way; a read-only host's hello offers nothing.
func TestAHelloOffersOpenCodeOnlyBesideTheSend(t *testing.T) {
	both := []string{SpawnRuntimeClaude, SpawnRuntimeOpenCode, "sh", SpawnRuntimeClaude}
	for _, c := range []struct {
		interactive, send bool
		want              []string
	}{
		{true, true, []string{"claude", "opencode"}},
		{true, false, []string{"claude"}},
		{false, true, nil},
	} {
		got := spawnRuntimesOf(Msg{Interactive: c.interactive, OpenCodeSend: c.send, AgentSpawn: both})
		if !slices.Equal(got, c.want) {
			t.Fatalf("interactive %v send %v: %q; want %q", c.interactive, c.send, got, c.want)
		}
	}
}

// TestTheSpawnModelIsReadAsOpenCodeReadsIt: the wire's openrouter/<vendor>/<model>
// splits at its FIRST '/' (Model.Ref.parse): provider openrouter, id
// <vendor>/<model>. "a/b/c" is provider "a" and refused; an id outside the
// shape or past its bound is refused; the server's id becomes the wire's.
func TestTheSpawnModelIsReadAsOpenCodeReadsIt(t *testing.T) {
	for _, c := range []struct {
		wire, provider, id string
		ok                 bool
	}{
		{"openrouter/qwen/qwen3-coder", "openrouter", "qwen/qwen3-coder", true},
		{"openrouter/moonshotai/kimi-k2-0905", "openrouter", "moonshotai/kimi-k2-0905", true},
		{"openrouter/meta-llama/llama-3.3-70b-instruct:free", "openrouter", "meta-llama/llama-3.3-70b-instruct:free", true},
		{"a/b/c", "a", "b/c", false},
		{"openrouter/qwen", "openrouter", "qwen", false},
		{"openrouter/qwen/a/b", "openrouter", "qwen/a/b", false},
		{"openrouter/Qwen/x", "openrouter", "Qwen/x", false},
		{"openrouter/-x/y", "openrouter", "-x/y", false},
		{"openrouter/x/y;z", "openrouter", "x/y;z", false},
		{"openrouter/x/" + strings.Repeat("y", MaxSpawnModel), "openrouter", "x/" + strings.Repeat("y", MaxSpawnModel), false},
		{"", "", "", false},
	} {
		p, id, ok := ParseSpawnModel(c.wire)
		if p != c.provider || id != c.id || ok != c.ok {
			t.Fatalf("%q: %q %q %v; want %q %q %v", c.wire, p, id, ok, c.provider, c.id, c.ok)
		}
	}
	if w := SpawnModelWire("z-ai/glm-4.6"); w != "openrouter/z-ai/glm-4.6" {
		t.Fatalf("the wire form: %q", w)
	}
}

// TestWhatEachRuntimeCanBeStartedAs, literally: every runtime an agent of the chief's;
// the chief, an officer and an update agent Claude Code or Codex.
func TestWhatEachRuntimeCanBeStartedAs(t *testing.T) {
	for kind, want := range map[string][]string{
		"agent": {"claude", "opencode", "codex"}, "chief": {"claude", "codex"}, "officer": {"claude", "codex"}, "update": {"claude", "codex"}, "other": nil,
	} {
		if got := StandingRuntimes(kind); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", kind, got, want)
		}
	}
	for _, c := range [][3]string{{"claude", "s-1", "s-1"}, {"", "s-1", "s-1"}, {"codex", "s-1", "codex:s-1"}, {"codex", "", ""}, {"nobody", "s-1", ""}} {
		if got := SpawnSessionKey(c[0], c[1]); got != c[2] {
			t.Errorf("%q in %q: %q, want %q", c[1], c[0], got, c[2])
		}
	}
}

// TestAHostsWordOnWhatElseItRuns: kept for the runtimes that can be the chief, with a
// login muster knows; a change of it is a change of the readiness.
func TestAHostsWordOnWhatElseItRuns(t *testing.T) {
	r := CleanSpawnReady(&SpawnReadiness{Standing: map[string]string{"codex": "sideways", "opencode": "yes", "claude": "yes", "sh": "yes"}})
	if len(r.Standing) != 1 || r.Standing["codex"] != LoginUnknown {
		t.Fatalf("kept %v", r.Standing)
	}
	if c := r.clone(); !c.Same(r) {
		t.Error("a copy differs")
	} else if c.Standing["codex"] = LoginYes; c.Same(r) || r.Standing["codex"] != LoginUnknown {
		t.Error("a changed login is no change, or the copy is the original")
	}
}

// TestSomeRefusalsAreForGood: those of the message itself, which would be refused again.
func TestSomeRefusalsAreForGood(t *testing.T) {
	for kind, want := range map[string]bool{"codex-secret": true, "codex-slash": true, "opencode-slash": true, "codex-not-idle": false, "codex-moved": false, "codex-off": false, "": false} {
		if got := GatedRefusedForGood(fmt.Errorf("x: %w", &PasteRefusedError{Refusal: kind})); got != want {
			t.Errorf("%q: %v", kind, got)
		}
	}
	if GatedRefusedForGood(nil) || GatedRefusedForGood(ErrStepUpRequired) {
		t.Error("an error that is no refusal is one for good")
	}
}
