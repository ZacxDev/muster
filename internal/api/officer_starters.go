package api

import (
	"context"
	"errors"
	"html"
	"strconv"
	"strings"

	"github.com/ZacxDev/muster/internal/officers/builtin"
)

// ---------------------------------------------------------------------------
// AN OFFICER'S STARTER PROMPTS (builtin.PolicyStarterPrompts): three to five
// short lines its type carries, offered in its empty chat — a tap puts one in
// the message box, the person sends it (ui.QuickActions, the chief panel's
// own). Every form that writes a type draws one field for them
// (starterPromptsFieldHTML: the New-officer wizard, the edit form, a team's
// type form), one line each; the server's rule is builtin.CheckStarterPrompts.
// ---------------------------------------------------------------------------

// starterPromptsField is the forms' field (the policy key's own name).
const starterPromptsField = builtin.PolicyStarterPrompts

// StarterPromptsRefused is what a form says when its starter prompts are
// refused: the rule in words, whatever the line was.
var StarterPromptsRefused = "Give " + strconv.Itoa(builtin.MinStarterPrompts) + " to " + strconv.Itoa(builtin.MaxStarterPrompts) +
	" questions to start a chat, one per line, each up to " + strconv.Itoa(builtin.MaxStarterPromptRunes) + " characters."

// starterPromptLines is a form's starter prompts field as its lines: each
// trimmed, blank ones dropped.
func starterPromptLines(text string) []string {
	var out []string
	for _, l := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			out = append(out, l)
		}
	}
	return out
}

// starterPromptsWords is a refusal of the starter prompts as a form says it.
func starterPromptsWords(err error) string {
	if errors.Is(err, builtin.ErrStarterPrompts) {
		return StarterPromptsRefused
	}
	return "Its stored settings are not ones this form can keep; change them with `muster officer type put`."
}

// starterPromptsFieldHTML is the forms' starter prompts field: its label, what
// they are for, and the box (one per line) with id, holding list; errMsg is
// its refusal ("" for none).
func starterPromptsFieldHTML(id string, list []string, errMsg string) string {
	esc := html.EscapeString
	described := ` aria-describedby="` + id + `-note"`
	errNode := ""
	if errMsg != "" {
		// The forms' own refusal line (fieldErrNode's shape).
		described = ` aria-describedby="` + id + `-note err-` + starterPromptsField + `" aria-invalid="true"`
		errNode = `<p class="text-sm text-st-error-fg" id="err-` + starterPromptsField + `" data-field-error="` + starterPromptsField + `">` + esc(errMsg) + `</p>`
	}
	return `<label for="` + id + `" class="text-sm font-medium text-fg">Questions to start a chat</label>
<p class="text-xs text-fg2" id="` + id + `-note">` + strconv.Itoa(builtin.MinStarterPrompts) + ` to ` + strconv.Itoa(builtin.MaxStarterPrompts) +
		` short questions, one per line. Its chat shows them while it is empty: tapping one puts it in the message box for you to send.</p>
<textarea id="` + id + `" name="` + starterPromptsField + `" required rows="5" class="` + adminInput + `"` + described + ` data-starter-prompts>` +
		esc(strings.Join(list, "\n")) + `</textarea>` + errNode
}

// officerStarterPrompts is owner's officer id's starter prompts (nil when its
// type has none: one written before they were required, or an unreadable one).
func (s *Server) officerStarterPrompts(ctx context.Context, owner int64, id string) []string {
	if s.officerStore == nil {
		return nil
	}
	list, err := s.officerStore.StarterPromptsOf(ctx, owner, id)
	if err != nil && !errors.Is(err, builtin.ErrNotFound) {
		s.logger.Printf("officers: read %s's starter prompts: %v", id, err)
	}
	return list
}
