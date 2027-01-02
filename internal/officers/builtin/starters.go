package builtin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
)

// STARTER PROMPTS: what an officer's empty chat offers its owner to ask. An
// officer type carries them in its policy, under PolicyStarterPrompts: 3 to 5
// lines, each one plain line of at most MaxStarterPromptRunes characters.
//
// 🔴 REQUIRED WHEN A TYPE IS CREATED OR ITS POLICY REPLACED, NEVER ON READ. Every
// door that writes a type's policy (the admin API's PUT …/types/{key}, a
// declared officer's create and its replace when it carries a policy, a team's
// type form, the New-officer wizard and the edit form) asks CheckStarterPrompts
// first and refuses with ErrStarterPrompts. A type written before they existed
// keeps running and is drawn without them (StarterPrompts answers none): only
// its next write must name them. The store's own PutType does not check — it is
// the doors' rule, so a fixture or a migration can still write any policy.

// PolicyStarterPrompts is the policy key the starter prompts are kept under.
const PolicyStarterPrompts = "starter_prompts"

// The starter prompts' bounds.
const (
	MinStarterPrompts     = 3
	MaxStarterPrompts     = 5
	MaxStarterPromptRunes = 120
)

// ErrStarterPrompts is every refusal of a type's starter prompts: missing, too
// few or too many, or one that is not a plain line short enough.
var ErrStarterPrompts = errors.New("starter_prompts")

// starterErr is a refusal of the starter prompts, saying what to change.
func starterErr(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrStarterPrompts}, a...)...)
}

// CheckStarterPrompts is THE rule for a policy a door writes: it must be a
// JSON object carrying PolicyStarterPrompts, a list of MinStarterPrompts to
// MaxStarterPrompts plain lines of at most MaxStarterPromptRunes characters.
// nil when it does.
func CheckStarterPrompts(policy json.RawMessage) error {
	_, err := parseStarterPrompts(policy)
	return err
}

// StarterPrompts is policy's starter prompts, or nil when it has none or they
// do not pass CheckStarterPrompts (a type written before they were required).
func StarterPrompts(policy json.RawMessage) []string {
	list, err := parseStarterPrompts(policy)
	if err != nil {
		return nil
	}
	return list
}

func parseStarterPrompts(policy json.RawMessage) ([]string, error) {
	missing := starterErr("an officer type needs %d to %d starter prompts (%q in its policy): short lines its owner can tap to start a chat",
		MinStarterPrompts, MaxStarterPrompts, PolicyStarterPrompts)
	if len(policy) == 0 {
		return nil, missing
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(policy, &m); err != nil {
		return nil, starterErr("the policy is not a JSON object")
	}
	raw, ok := m[PolicyStarterPrompts]
	if !ok || string(raw) == "null" {
		return nil, missing
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return nil, starterErr("%q is a list of lines", PolicyStarterPrompts)
	}
	if n := len(list); n < MinStarterPrompts || n > MaxStarterPrompts {
		return nil, starterErr("give %d to %d starter prompts; there are %d", MinStarterPrompts, MaxStarterPrompts, n)
	}
	for i, p := range list {
		switch {
		case strings.TrimSpace(p) == "":
			return nil, starterErr("starter prompt %d is empty", i+1)
		case !utf8.ValidString(p) || strings.IndexFunc(p, func(r rune) bool { return unicode.IsControl(r) }) >= 0:
			return nil, starterErr("starter prompt %d must be one plain line", i+1)
		case utf8.RuneCountInString(p) > MaxStarterPromptRunes:
			return nil, starterErr("starter prompt %d is longer than %d characters", i+1, MaxStarterPromptRunes)
		}
	}
	return list, nil
}

// PolicyWithStarterPrompts is base (a type's policy, nil for none) with its
// starter prompts set to list (removed when list is empty), every other key
// kept.
func PolicyWithStarterPrompts(base json.RawMessage, list []string) (json.RawMessage, error) {
	m := map[string]any{}
	if len(base) > 0 {
		if err := json.Unmarshal(base, &m); err != nil {
			return nil, err
		}
	}
	if len(list) == 0 {
		delete(m, PolicyStarterPrompts)
	} else {
		m[PolicyStarterPrompts] = list
	}
	return json.Marshal(m)
}

// StarterPromptsOf is owner's officer's type's starter prompts (nil for a type
// with none, or none that pass); ErrNotFound when owner declares no such
// officer in the built-in store. Read under ctx's principal.
func (s *Store) StarterPromptsOf(ctx context.Context, owner int64, officer string) ([]string, error) {
	var policy json.RawMessage
	err := s.pool.QueryRow(ctx, `SELECT t.policy FROM officer_defs d JOIN officer_types t ON t.owner_id = d.owner_id AND t.key = d.type_key
		WHERE d.owner_id = $1 AND d.officer = $2`, owner, officer).Scan(&policy)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return StarterPrompts(policy), nil
}
