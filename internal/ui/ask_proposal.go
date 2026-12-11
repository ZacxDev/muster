package ui

import (
	"html"
	"strings"
)

// A CARD THAT PROPOSES A ROUTE (internal/api ask_answer_authority.go): the
// session and the exact text muster sends when the owner approves.
//
// 🔴 MUSTER'S OWN BLOCK, NEVER MARKDOWN. The chief's question is drawn
// through the markdown renderer (AskTextHTML), which escapes any HTML it is
// given; this block is built here, from the STORED proposal, every byte of the
// name, the id and the text escaped and drawn verbatim (whitespace kept), in
// its own frame and with its own data-ask-proposal attributes — markup the
// question's renderer never emits. So nothing the chief writes in its question
// can draw a second proposal, or text inside this one. It is drawn OPEN: no
// expand, no "Read more", no cut.

// AskProposal is what a proposing card's block draws: the stored proposal and
// muster's two option labels.
type AskProposal struct {
	Approve     string
	Decline     string
	SubjectName string
	// SubjectWhere is the host's place for the session ("tmux work:1 @
	// tower"): drawn beside the name, which the chief can set.
	SubjectWhere string
	Subject      string
	Text         string
}

// AskProposalHTML is the block, open, for the asks feed's card and the ask
// page.
func AskProposalHTML(p AskProposal) string {
	e := html.EscapeString
	name := p.SubjectName
	if strings.TrimSpace(name) == "" {
		name = p.Subject
	}
	return `<section class="flex min-w-0 flex-col gap-2 rounded-xl bg-s2 p-3 ring-2 ring-inset ring-accent" data-ask-proposal>` +
		`<p class="text-xs font-semibold text-accent" data-ask-proposal-head>muster: the route this question proposes</p>` +
		`<p class="min-w-0 break-words text-sm text-fg" data-ask-proposal-session>To <span class="font-semibold" data-ask-proposal-name>` +
		e(name) + `</span> <span class="font-mono text-xs text-fg2" data-ask-proposal-where>` + e(p.SubjectWhere) +
		`</span> <span class="font-mono text-xs text-muted" data-ask-proposal-id>` + e(p.Subject) + `</span></p>` +
		`<p class="text-xs text-fg2">The text muster sends, exactly:</p>` +
		`<div class="min-w-0 whitespace-pre-wrap break-words rounded-lg bg-s1 px-2 py-1 font-mono text-sm text-fg" data-ask-proposal-text>` +
		e(p.Text) + `</div>` +
		`<p class="text-xs text-fg2" data-ask-proposal-how>` + e("“"+p.Approve+"” sends exactly this text to this session, once, "+
		"as your request. “"+p.Decline+"”, or any other answer, sends nothing.") + `</p>` +
		`</section>`
}
