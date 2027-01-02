package landreview

import (
	"fmt"
	"regexp"
	"strings"
)

// WHICH MODEL ANSWERED. Claude Code may go on with another model than the one it
// was told to use: when a request is flagged, or a model is not to be had. Two
// Claudes could then be one model without a word. Both switches are off for
// these runs (sandbox.go), and what the result says was used is read as well.

// The names that are certain to mean one model each. Not "best" (it is
// "opus"), "opusplan" (it is two of them) or "default" (it is whichever the
// account has).
var (
	modelFamily = regexp.MustCompile(`^(fable|opus|sonnet|haiku)$`)
	modelID     = regexp.MustCompile(`^(fable|opus|sonnet|haiku)-[0-9]+(-[0-9]+)*$`)
)

// plainModel is a name without what does not tell models apart.
func plainModel(s string) string {
	s, _, _ = strings.Cut(strings.ToLower(strings.TrimSpace(s)), "[") // "[1m]" is the same model
	return strings.TrimPrefix(s, "claude-")
}

// certain reports whether name can only mean one model.
func certain(name string) bool {
	s := plainModel(name)
	return modelFamily.MatchString(s) || (strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "claude-") && modelID.MatchString(s))
}

// oneModel reports whether two certain names may be of the same model: "opus" is
// whichever Opus is newest, so it is taken for every Opus.
func oneModel(a, b string) bool {
	a, b = plainModel(a), plainModel(b)
	return a == b || strings.HasPrefix(a, b+"-") || strings.HasPrefix(b, a+"-")
}

// modelUse is one model's part of a result's modelUsage.
type modelUse struct {
	Output int `json:"outputTokens"`
}

// notAsked is why a result is not the asked model's, "" when it is. Claude Code
// uses a Haiku for small tasks of its own beside any model; that one may be
// there with less than the model that was asked, and no other may be.
func notAsked(asked string, used map[string]modelUse) string {
	if !certain(asked) {
		return "" // nobody asked for one: the program's default
	}
	main, helper := 0, 0
	for name, u := range used {
		switch {
		case oneModel(asked, name):
			main += u.Output
		case strings.HasPrefix(plainModel(name), "haiku-"):
			helper += u.Output
		default:
			return fmt.Sprintf("%.60q answered, and not only %q, which was asked for", name, asked)
		}
	}
	if main == 0 || helper >= main {
		return fmt.Sprintf("its result does not say that %q gave the answer", asked)
	}
	return ""
}
