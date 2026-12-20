package officers

import "testing"

// TestWithModelSetIsTheModelChosenOnItsPage: a builtin officer in pods on one
// model runs the model chosen on its page ("haiku", a full model id, or ""
// for the account's default) instead of its declared one ("sonnet"); a host
// officer, a tiered one, an HQ one and a stored value that is not a model
// name each keep the declared model.
func TestWithModelSetIsTheModelChosenOnItsPage(t *testing.T) {
	pod := Officer{ID: "gtm:area", Backend: BackendBuiltin, Runtime: RuntimePod, Model: "sonnet"}
	for set, want := range map[string]string{"haiku": "haiku", "claude-opus-5-5": "claude-opus-5-5", "": "", " opus ": "opus"} {
		if got := pod.WithModelSet(set).Model; got != want {
			t.Errorf("WithModelSet(%q).Model = %q, want %q", set, got, want)
		}
	}
	if !pod.ModelSettable() {
		t.Errorf("a builtin pod officer's model is not settable")
	}
	host := pod
	host.Runtime = RuntimeHost
	tiered := pod
	tiered.Tiers = &Tiers{}
	hq := pod
	hq.Backend = BackendHQ
	for name, o := range map[string]Officer{"host": host, "tiered": tiered, "hq": hq} {
		if o.ModelSettable() {
			t.Errorf("a %s officer's model is settable", name)
		}
		if got := o.WithModelSet("haiku").Model; got != "sonnet" {
			t.Errorf("a %s officer runs %q, want its declared sonnet", name, got)
		}
	}
	if got := pod.WithModelSet("not a model!").Model; got != "sonnet" {
		t.Errorf("a stored value that is not a model name runs %q, want the declared sonnet", got)
	}
	if pod.Model != "sonnet" {
		t.Errorf("WithModelSet changed its receiver: %q", pod.Model)
	}
}
