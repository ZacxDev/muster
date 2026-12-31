package landreview

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/ZacxDev/muster/internal/landverdict"
)

// TWO REVIEWERS ARE TWO OPINIONS only while they are not the same one twice.
// What of that can be told on this machine is refused here, before anything is
// claimed.

// Together is why these reviewers may not review side by side, nil when they
// may. sameModel: their owner said that one model for both is what they want.
//
// 🔴 IT KNOWS ONLY WHAT IS IN THE FILES: a token, and the account when the sign-in
// says whose it is. A long-lived token does not, so two of one account look like
// two.
func Together(rs []Reviewer, sameModel bool) error {
	for i, a := range rs {
		login := resolved(a.Login)
		for _, p := range a.ReadOnly {
			if p = resolved(p); p == login || within(login, []string{p}) {
				return errors.New("a path shown to the reviewers (--show) holds a reviewer's sign-in: show a narrower one")
			}
		}
		for _, b := range rs[i+1:] {
			other := resolved(b.Login)
			if login == other || within(login, []string{other}) || within(other, []string{login}) {
				return fmt.Errorf("%s and %s share a sign-in directory: give each one of its own", Name(a), Name(b))
			}
			if !a.isClaude() || !b.isClaude() {
				continue // two programs, two vendors
			}
			for _, t := range a.tokens() {
				if slices.Contains(b.tokens(), t) {
					return fmt.Errorf("%s and %s are signed in with the same sign-in, so they are one reviewer twice: sign each in with its own subscription", Name(a), Name(b))
				}
			}
			if x := a.account(); x != "" && x == b.account() {
				return fmt.Errorf("%s and %s are signed in with the same account, so they share one allowance and are one reviewer twice: sign each in with its own", Name(a), Name(b))
			}
			for _, r := range []Reviewer{a, b} {
				if !certain(r.Model) {
					return fmt.Errorf("%s's model %q does not say which model that is: name fable, opus, sonnet or haiku, or one in full, such as claude-opus-5-6", Name(r), r.Model)
				}
			}
			if !sameModel && oneModel(a.Model, b.Model) {
				return fmt.Errorf("%s and %s would both use the model %q, so they are not two opinions: choose another for one of them, or pass --same-model if you want that", Name(a), Name(b), b.Model)
			}
		}
	}
	return nil
}

// Name is a reviewer's name as people read it.
func Name(r Reviewer) string { return landverdict.Name(r.Vendor) }

func (r Reviewer) isClaude() bool { return landverdict.IsClaude(r.Vendor) }

// resolved is p without links, as far as it exists.
func resolved(p string) string {
	if q, err := filepath.EvalSymlinks(p); err == nil {
		return q
	}
	return filepath.Clean(p)
}

// credentials is Claude Code's own file, .credentials.json.
type credentials struct {
	OAuth *struct {
		Access  string   `json:"accessToken"`
		Refresh string   `json:"refreshToken"`
		Scopes  []string `json:"scopes"`
	} `json:"claudeAiOauth"`
}

const credentialsFile = ".credentials.json"

// tokens is what a Claude's sign-in proves itself with, none when it has none
// yet.
func (r Reviewer) tokens() (out []string) {
	var c credentials
	if readJSON(filepath.Join(r.Login, credentialsFile), &c) != nil || c.OAuth == nil {
		return nil
	}
	for _, t := range []string{c.OAuth.Access, c.OAuth.Refresh} {
		if t != "" {
			out = append(out, t)
		}
	}
	return out
}

// account is the account a Claude is signed in with, "" when its directory does
// not say.
func (r Reviewer) account() string {
	var c struct {
		Account struct {
			ID string `json:"accountUuid"`
		} `json:"oauthAccount"`
	}
	_ = readJSON(filepath.Join(r.Login, ".claude.json"), &c)
	return strings.ToLower(c.Account.ID)
}

// inferenceScope is what Claude Code looks for before it uses a sign-in.
const inferenceScope = "user:inference"

// longLived is r's credentials as Claude Code takes them, nil when the file is
// fine as it is. A long-lived token (`claude setup-token`) is only a token: put
// into the file by itself, with nothing said about what it is for, Claude Code
// answers "Not logged in" without asking anyone. So the missing word is added,
// for the run alone; the file is not touched.
func (r Reviewer) longLived() ([]byte, error) {
	if !r.isClaude() {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(r.Login, credentialsFile))
	if err != nil {
		return nil, err
	}
	var c credentials
	if err := json.Unmarshal(raw, &c); err != nil || c.OAuth == nil {
		return nil, fmt.Errorf("%s's sign-in cannot be read", Name(r))
	}
	if c.OAuth.Refresh != "" || slices.Contains(c.OAuth.Scopes, inferenceScope) {
		return nil, nil
	}
	return json.Marshal(map[string]any{"claudeAiOauth": map[string]any{
		"accessToken": c.OAuth.Access, "refreshToken": nil, "expiresAt": nil, "scopes": append(c.OAuth.Scopes, inferenceScope)}})
}
