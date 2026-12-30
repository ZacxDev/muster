package ui

import (
	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/openaiprice"
)

// THE CODEX MODEL PICK (docs/codex-containers.md): a chat in Codex runs on an OpenAI model
// muster has a price for, so it is a list and not a search, each with how much it costs beside the others.
//
// 🔴 IT SAYS THAT IT IS BILLED BY USE, beside the button that starts it: a person who pays
// for ChatGPT expects Codex to be covered by that, and here it is not.

// CodexRuntime is the session runtime the pick is for (agents.SessionRuntimeCodex).
const CodexRuntime = "codex"

// codexNewChatAttr marks the "+" menu's Codex form, codexBilledAttr the line on cost.
const (
	codexNewChatAttr = "data-chief-new-chat-codex"
	codexBilledAttr  = "data-codex-billed"
)

// CodexBilledWords is that line.
const CodexBilledWords = "Billed by use to this server's OpenAI key, not to a ChatGPT plan."

func codexBilledLine() g.Node {
	return P(g.Attr(codexBilledAttr, ""), Class("px-1 text-[11px] text-muted"), g.Text(CodexBilledWords))
}

// codexModelSelect is the model field.
func codexModelSelect() g.Node {
	opts := make([]g.Node, 0, len(openaiprice.Models))
	for _, m := range openaiprice.Models {
		opts = append(opts, Option(Value(m.ID), g.If(m.ID == openaiprice.DefaultModel, Selected()), g.Text(codexModelLabel(m))))
	}
	return Select(Name("model"), g.Attr("aria-label", "Codex model"),
		Class("min-h-[40px] w-full min-w-0 rounded-lg border-0 bg-bg px-2 text-sm text-fg ring-1 ring-inset ring-edge focus:outline-none focus:ring-2 focus:ring-focus disabled:opacity-60"),
		g.Group(opts))
}

// codexModelLabel is a model as the list names it, with how dear it is beside the others:
// the prices themselves are per token, which is a word for the docs.
func codexModelLabel(m openaiprice.Model) string {
	cost := "high cost"
	switch out := m.Short.Output; {
	case out < 2:
		cost = "lowest cost"
	case out <= 5:
		cost = "low cost"
	case out <= 10:
		cost = "medium cost"
	}
	return m.Name + " (" + cost + ")"
}

// codexNewChatForm is the "+" menu's: a model, what it costs, and Start.
func codexNewChatForm(post g.Node, start string) g.Node {
	return g.Group{
		Div(Class("my-1 border-t border-line")),
		Form(post, g.Attr(codexNewChatAttr, ""), Class("flex flex-col gap-1.5 px-1 pb-1"),
			Input(Type("hidden"), Name("runtime"), Value(CodexRuntime)),
			Span(Class("px-1 text-xs font-semibold text-fg2"), g.Text("Codex")),
			Div(Class("flex items-center gap-1.5"), codexModelSelect(), Button(Type("submit"),
				Class("press min-h-[40px] shrink-0 rounded-lg bg-accent px-3 text-xs font-semibold text-on-accent transition hover:bg-accent/90 disabled:opacity-60"),
				g.Text(start))),
			codexBilledLine(),
		),
	}
}
