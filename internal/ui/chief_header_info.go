package ui

import (
	"io"
	"strconv"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/agents"
	"github.com/ZacxDev/muster/internal/textplain"
)

// THE CHIEF CHAT'S HEADER: AN ⓘ AND THE CONTEXT CHIP, AS A MIRRORED SESSION'S
// (an operator ask: the chief chat's header should match the mirrored-session
// view's, and show which model the chat runs on). It replaces the context meter
// the sessions bar's trigger carried on the chief PAGE, which showed a share and
// never the model.
//
//   - THE ⓘ (chiefChatInfoSheet, the one InfoSheet component): the chat's
//     model as configured (or "Default"), the model its latest turn ran on
//     once one has reported it, its runtime, which chat it is, and the
//     agent's and session's ids — the technical detail the row does not spell.
//   - THE CONTEXT CHIP (chiefContextChip): the mirror view's chip
//     (contextChipButton, contextChipPopover, one look) with the model's name
//     and the share of its window ("sonnet · 38%"; the count when the window is
//     not known), and a popover with the model id, the exact tokens and the
//     window (contextView, the one readout rule). Hidden until a turn of THIS
//     chat reported usage, like the mirror view's.
//
// The chip is loaded into its slot (chiefContextSlot) from GET
// /ui/agents/{name}/chat-context on load and whenever a turn of the chief starts
// or ends or a reply is stored — the meter's triggers, unchanged. The popover
// and the ⓘ's "Latest turn" row are drawn with the page and only their CONTENT
// is swapped (hx-swap-oob), so a popover or sheet the operator opened stays open
// across a refresh.
//
// 🔴 WHERE: the chief PAGE's header — the folded one row of a claude-code chief
// (foldedHeader), the second row of a gateway one (agentDetailHeader). The chief
// PANEL has no such header (its title bar holds its launchers), so its chip is
// on its sessions bar's trigger, where its meter was; it has no ⓘ. Each surface
// draws ONE readout. A dispatched agent's page draws neither: its turns record
// no usage (internal/chiefusage is the chief's) and it has no per-chat model.

// The header's ids: the ⓘ's sheet (its trigger is chiefChatInfoID+"-open"), and
// the sheet's "Latest turn" row, which the context answer fills.
const (
	chiefChatInfoID    = "chief-chat-info"
	chiefChatInfoRanID = "chief-chat-info-ran"
)

// The ⓘ sheet's rows' marks, valued with what each row says: what both test
// tiers read.
const (
	chiefInfoModelAttr   = "data-chief-info-model"
	chiefInfoRanAttr     = "data-chief-info-ran"
	chiefInfoRuntimeAttr = "data-chief-info-runtime"
	chiefInfoSessionAttr = "data-chief-info-session"
)

// chiefContextIDs are the context chip's ids on surface: its slot, the chip and
// its popover. The page's and the panel's are their own.
func chiefContextIDs(surface ChatSurface) (slot, chip, pop string) {
	p := "chief-context"
	if surface == ChatSurfaceChiefPanel {
		p = "chief-panel-context"
	}
	return p, p + "-chip", p + "-detail"
}

// chiefContextChipMaxW caps the chip: 7rem on a phone, so the header's title
// keeps its room at 390px (the title is flex-1 from a zero basis: without a cap
// a long model name would take the row), the mirror view's 16rem from `sm`.
const chiefContextChipMaxW = "max-w-[7rem] sm:max-w-[16rem]"

// ChiefContextTitle is how the chief chat's readout is derived; its popover
// shows it under the exact count.
const ChiefContextTitle = "Context used by this chat's latest turn: its input + cache read + cache write tokens " +
	"(output is not counted: it is in the next request's input)."

// chiefContextSlot is chat sid's chip slot on surface (agent name): empty —
// and hidden — until its answer (RenderChiefContextChip) brings a chip.
func chiefContextSlot(name string, sid int64, surface ChatSurface) g.Node {
	quoted := strconv.Quote(name)
	slot, _, _ := chiefContextIDs(surface)
	return Span(
		ID(slot),
		g.Attr(chiefContextSlotAttr, strconv.FormatInt(sid, 10)),
		Class("inline-flex min-w-0 empty:hidden"),
		hx("hx-get", onSurface(surface, ChiefContextPath(name, sid))),
		hx("hx-trigger", "load, sse:chat.turn[JSON.parse(detail.data).id==="+quoted+"] from:body, "+
			"sse:chat.reply[JSON.parse(detail.data).id==="+quoted+"] from:body"),
		// 🔴 ITS OWN TARGET, SPELLED: an inherited hx-target would put the
		// chip's answer over whatever declared it.
		hx("hx-target", "this"),
		hx("hx-swap", "innerHTML"),
	)
}

// chiefContextPopover is the chip's popover on surface, drawn empty with the
// page: the context answer fills it (out of band), so an open one stays open.
func chiefContextPopover(surface ChatSurface) g.Node {
	_, _, pop := chiefContextIDs(surface)
	return contextChipPopover(pop, nil)
}

// RenderChiefContextChip writes the context chip of a chat on surface whose
// latest turn sent tokens of context, on model ("" not known), whose window is
// window tokens (0: not known): the chip, its popover's content out of band
// and — on the page — the ⓘ's "Latest turn" row, out of band.
func RenderChiefContextChip(w io.Writer, surface ChatSurface, tokens, window int64, model string) error {
	return chiefContextChip(surface, tokens, window, model).Render(w)
}

// chiefContextChip is RenderChiefContextChip's nodes.
func chiefContextChip(surface ChatSurface, tokens, window int64, model string) g.Node {
	_, chip, pop := chiefContextIDs(surface)
	c := contextView(tokens, window, model, ChiefContextTitle)
	count := c.Share
	if count == "" {
		count = c.Count
	}
	return g.Group{
		contextChipButton(chip, pop, c, count, chiefContextChipMaxW),
		Div(ID(pop), hx("hx-swap-oob", "innerHTML"), contextChipDetail(c)),
		g.If(surface != ChatSurfaceChiefPanel && model != "", chiefInfoRanRow(model, true)),
	}
}

// chiefInfoRanRow is the ⓘ sheet's "Latest turn" row: model, the model the
// chat's latest turn ran on; hidden (and model "") until the context answer
// brings it — as an out-of-band swap (oob).
func chiefInfoRanRow(model string, oob bool) g.Node {
	return Div(
		ID(chiefChatInfoRanID),
		g.If(oob, hx("hx-swap-oob", "true")),
		g.If(model == "", g.Attr("hidden", "")),
		Class(chiefInfoRowClass),
		Span(Class("shrink-0 text-muted"), g.Text("Latest turn ran on")),
		Span(g.Attr(chiefInfoRanAttr, model), Class(chiefInfoValueClass+" font-mono"), g.Text(model)),
	)
}

// The ⓘ sheet's rows: a label, then its value at the row's end.
const (
	chiefInfoRowClass   = "flex min-w-0 items-baseline gap-3 text-sm [&[hidden]]:hidden"
	chiefInfoValueClass = "ml-auto min-w-0 text-right [overflow-wrap:anywhere] text-fg"
)

// chiefInfoRow is one row of the ⓘ sheet: label, then value, marked attr=value.
func chiefInfoRow(label, attr, value, shown string) g.Node {
	return Div(
		Class(chiefInfoRowClass),
		Span(Class("shrink-0 text-muted"), g.Text(label)),
		Span(g.Attr(attr, value), Class(chiefInfoValueClass), g.Text(shown)),
	)
}

// chiefChatRuntime is what the ⓘ calls the runtime of the chat open on v: the
// session's own (SessionView.RuntimeLabel), else the agent's — a claude-code
// chief's "Claude Code", a gateway chief's "Agent gateway".
func chiefChatRuntime(v AgentDetailView, open SessionView) string {
	if open.RuntimeLabel != "" {
		return open.RuntimeLabel
	}
	if agents.ResolveKind(v.Kind) == agents.KindClaudeCode {
		return agents.SessionRuntimeLabel(agents.SessionRuntimeClaudeCode)
	}
	return "Agent gateway"
}

// chiefChatModel is the model the chat open on v is configured on: the
// session's own (SessionView.Model), else a gateway chief's own (v.Model); ""
// for the runtime's default.
func chiefChatModel(v AgentDetailView, open SessionView) string {
	if open.Model != "" {
		return open.Model
	}
	if agents.ResolveKind(v.Kind) != agents.KindClaudeCode {
		return v.Model
	}
	return ""
}

// chiefChatInfoSheet is the chief chat's ⓘ: headed by the chat's name as the
// sessions bar names it, its model, runtime, chat kind and ids.
func chiefChatInfoSheet(v AgentDetailView) InfoSheet {
	b := v.ChiefChat
	open := b.Open
	heading := textplain.Title(open.Title)
	if heading == "" {
		heading = ChiefNewChatLabel
	}
	_, kind := chiefChatKind(*b)
	if b.Primary {
		heading = kind
	}
	runtime := chiefChatRuntime(v, open)
	model, shown := chiefChatModel(v, open), ""
	if model == "" {
		shown = runtime + "'s default"
	} else {
		shown = agents.SessionModelLabel(model)
	}
	sid := strconv.FormatInt(b.SessionID, 10)
	return InfoSheet{
		ID:      chiefChatInfoID,
		Label:   "About this chat",
		Heading: heading,
		Lead:    "The model and runtime this chat runs on, and which chat it is.",
		Inline:  true,
		Extra: Div(
			g.Attr("role", "group"),
			g.Attr("aria-label", "This chat"),
			Class("flex flex-col gap-2"),
			chiefInfoRow("Model", chiefInfoModelAttr, model, shown),
			chiefInfoRanRow("", false),
			chiefInfoRow("Runtime", chiefInfoRuntimeAttr, runtime, runtime),
			chiefInfoRow("Chat", "data-chief-info-kind", kind, kind),
			chiefInfoRow("Agent", "data-chief-info-agent", v.Name, v.Name),
			chiefInfoRow("Session", chiefInfoSessionAttr, sid, sid),
		),
	}
}

// chiefHeaderInfo is the chief chat's header controls on v's page: the context
// chip's slot (and its popover) and the ⓘ — nil off a chief's chat or off the
// page.
//
// 🔴 THE CHIP GOES ON THE SIDE THAT MOVES NOTHING WHEN IT ARRIVES: it is
// loaded after the page, so whatever sits on its far side shifts by its width.
// The folded header's controls are packed at the row's END (the title is
// flex-1), so the chip goes BEFORE the ⓘ (packedAt "end": only the title's
// end moves); a gateway header's second row is packed at its START, so the
// chip goes AFTER the ⓘ (packedAt "start": nothing moves).
func chiefHeaderInfo(v AgentDetailView, packedAt string) g.Node {
	if v.ChiefChat == nil || v.Surface != ChatSurfacePage {
		return nil
	}
	chip := g.Group{
		chiefContextSlot(v.ChiefChat.AgentName, v.ChiefChat.SessionID, v.Surface),
		chiefContextPopover(v.Surface),
	}
	info := chiefChatInfoSheet(v).Node()
	if packedAt == "start" {
		return g.Group{info, chip}
	}
	return g.Group{chip, info}
}
