package landreview

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// WHY A REVIEWER GAVE NO VERDICT, as far as its CLI says: its sign-in was
// refused, its allowance is used up, or something else. 🔴 IT IS ONLY EVER A
// REASON FOR HAVING NO VERDICT, so a wrong guess mislabels a wait and lets
// nothing through. Only the CLI's own error is read, not what the model or the
// change says.

// troubled is a failure of which the kind is known.
type troubled struct {
	kind string // landverdict.SignIn or Allowance
	error
}

func (t troubled) Unwrap() error { return t.error }

// troubleOf is the kind of err, "" for any other.
func troubleOf(err error) string {
	var t troubled
	if errors.As(err, &t) {
		return t.kind
	}
	return ""
}

func withTrouble(kind string, err error) error {
	if kind == "" {
		return err
	}
	return troubled{kind, err}
}

// The words are those of Claude Code 2.1 and Codex 0.180.
var (
	signInWords = regexp.MustCompile(`(?i)please run /login|run .claude auth login|failed to authenticate|not (logged|signed) in|(log|sign) in again|401 unauthorized|token (was |has been )?(revoked|expired)`)
	// "You've hit your limit", "… your session limit", "… your monthly spend limit".
	allowanceWords = regexp.MustCompile(`(?i)hit your ([a-z']+ ){0,3}(limit|cap)\b|usage limit|spend(ing)? (limit|cap)|out of (usage )?credits|quota exceeded|429 too many requests`)
)

func kindOf(words string) string {
	switch {
	case signInWords.MatchString(words):
		return landverdict.SignIn
	case allowanceWords.MatchString(words):
		return landverdict.Allowance
	}
	return ""
}

// claudeTrouble reads the result Claude Code prints. Its "result" is Claude
// Code's own sentence only when is_error is set, and the model's otherwise.
func claudeTrouble(stdout []byte) string {
	var res struct {
		Subtype string `json:"subtype"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
		Status  int    `json:"api_error_status"`
	}
	if json.Unmarshal(stdout, &res) != nil || !res.IsError || res.Subtype != "success" {
		return ""
	}
	switch {
	case res.Status == 401:
		return landverdict.SignIn
	case res.Status == 429:
		return landverdict.Allowance
	case res.Status >= 500:
		return ""
	}
	return kindOf(res.Result)
}

// codexTrouble reads the errors Codex prints: its lines that say ERROR, else
// the last one. (Before them stands what its commands printed, which may be the
// change's own text.)
func codexTrouble(stderr string) string {
	var said []string
	last := ""
	for line := range strings.Lines(stderr) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		last = line
		if strings.HasPrefix(line, "ERROR") || strings.Contains(line, " ERROR codex") {
			said = append(said, line)
		}
	}
	if len(said) == 0 {
		return kindOf(last)
	}
	return kindOf(said[len(said)-1])
}
