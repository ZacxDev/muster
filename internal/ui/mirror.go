package ui

import (
	"github.com/ZacxDev/muster/internal/sessionname"
	"strconv"

	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"time"

	g "maragu.dev/gomponents"
	. "maragu.dev/gomponents/html"

	"github.com/ZacxDev/muster/internal/mirror"
)

// MirrorCardView is one MIRRORED entry of the sidebar and the session switcher: a tmux WINDOW (or,
// from a muster-mirror that registers per session, a whole session) on one of
// the operator's own machines, reported live by that machine's muster-mirror
// (internal/mirror). It is NOT an agent — there is no agents row, no chat,
// nothing to start, stop or delete — so it is its own view, not an
// AgentCardView with fields switched off. (The name is the retired Agents
// list card's.)
type MirrorCardView struct {
	// Owner is a TEAM host's owner, 0 for the viewer's own (MirrorRef.Owner);
	// Team is that team's name, the sidebar group the row is drawn in.
	Owner   int64
	Team    string
	Host    string
	Session string
	// Window is the tmux window id the entry is ("@12"); "" = a per-session
	// host's session. With Session it is the entry's ADDRESS: what it links,
	// keys and ids by. Never the window's index, which tmux renumbers.
	Window string
	// Title is what the entry is called when the host sent no Label:
	// "<session>:<window index>" for a window. "" = the session name.
	Title string
	// Label is the host's display name for the entry ("mango:1"), "" for
	// none. DISPLAY ONLY: the real name stays findable, as the palette finds an
	// entry by its raw session name too (switcherItems' Words).
	Label string
	// SessionName is the entry's name (internal/sessionname), resolved by
	// internal/api: its conversation's manual or auto name, else its Label or
	// Title (a fallback, Human false). The zero value draws Label / Title.
	SessionName sessionname.Name
	// TmuxAt and TmuxCode are what "Show tmux sessions" (internal/api
	// notify_prefs.go) adds to the entry's pill and dock row: TmuxAt the
	// window as muster named it before sessions had names ("mango:1 @ atlas",
	// mirror.SessionView.TitleAt), TmuxCode its codename alone ("mango:1",
	// what a pill has room for). Both "" unless the viewer turned the switch on
	// AND the entry is called by a human name — decided by internal/api's one
	// rule (names.go tmuxPlace), never here: the ui only draws them.
	TmuxAt, TmuxCode string
	// ManualName is the conversation's manual name AS TYPED (stored, never
	// plained), "" for none: what the rename dialog prefills, so a markdown
	// name is edited as it was written, not as it draws.
	ManualName string
	// Qualifier is what tells this entry apart from another listed entry with
	// the same title — its host, and/or its tmux address — "" when the title is
	// already unique. Decided in ONE place over the whole list
	// (mirror.SessionView.Qualifier); shown as part of the title.
	Qualifier string
	// Kind is what runs in the pane, as the list names it ("Claude Code",
	// "opencode", "shell", or a command); "" = unknown. Searched (mirrorKind);
	// Claude decides where the entry opens.
	Kind string
	// Note is the host's line about the window (mirror.SessionView.AgentNote):
	// why it has no rendered view, or what its credential needs. "" for none.
	// Nothing draws it from this view now (the retired Agents list's card did).
	Note string
	// LiveCopy is the warning that the window's conversation also runs
	// elsewhere under another session id (mirror.SessionView.LiveCopyWarning),
	// "" for none. Nothing draws it from this view now (the retired Agents
	// list's card drew it under its title, livecopy.go).
	LiveCopy string
	// Online: the host is connected and still lists the session.
	Online bool
	// Interactive: the host ANNOUNCED -interactive, so its terminal page offers
	// the Interactive switch (still behind a fresh sign-in: internal/stepup).
	// Nothing reads it from this view now (the retired Agents list's filter
	// had a mode:interactive field).
	Interactive bool
	// ActiveAt is when the host last saw the entry active
	// (mirror.SessionView.Activity: Unix seconds, floored to a minute); zero =
	// the host did not say. The sidebar row's recency dot reads it — the same
	// number the entries are ordered by (orderList).
	ActiveAt time.Time
	// Claude: the host reports Claude Code in the session's pane, so the entry
	// opens the RENDERED view by default (MirrorViewPath); otherwise it opens the
	// terminal.
	Claude bool
	// AgentView: the host reports a non-Claude runtime with a view (opencode)
	// in the pane AND names the conversation it shows
	// (mirror.SessionView.AgentView), so the entry opens
	// its read-only rendered view by default, as a Claude Code entry does.
	AgentView bool
	// Pinned: the viewing user pinned this entry's address (internal/pins). The
	// switcher orders a pinned entry first (orderList) and its pin toggle reads
	// it (switcher_pin.go); a pinned entry is never in the Idle section.
	Pinned bool
	// Focus is what the Claude Code session in the window is working on
	// (internal/focus, keyed by its Claude session id), nil for none.
	Focus *FocusView
	// FocusKey is the key its focus is stored under (mirror.SessionView
	// .SessionKey: the Claude session id, or "opencode:<id>"), "" when the host
	// reports none — so it has no focus and no previous titles.
	FocusKey string
	// PrevFocus is the session's previous focus titles, newest first, its
	// current one left out (internal/api's withPreviousTitles); the palette
	// finds the entry by them after its current title (palette.go).
	PrevFocus []string
	// Tags is the VIEWER's own tags on the window's tmux SESSION
	// (internal/sessiontags: keyed on host + session, so every window of a
	// session carries the same), sorted, nil for none — internal/api's
	// withSessionTags. AgentCardView.Tags says what reads them.
	Tags []string
	// Repo is the short name of the repository the window works in
	// (mirror.SessionView.Repo: its git top level's name, else its cwd's),
	// "" when the host did not say (an older muster-mirror). The palette finds
	// the entry by it (switcherItems' Words); the entry's NAME is unchanged.
	Repo string
	// GitHubRepo is the GitHub <owner>/<name> the window's checkout's origin
	// names (mirror.SessionView.GitHubRepo), "" when its host did not say.
	// The repository rule: focus.RepoOf.
	GitHubRepo string
	// PRRepos is the repositories of the window's newest pull requests,
	// newest first — what fleet_list weighs for its `repository`, from
	// internal/api's cache (session_repo_cache.go) — nil when not known (no
	// read yet, the fleet digest off). The repository rule: focus.RepoOf.
	PRRepos []string
	// Attention is the entry's attention count (cards_attention.go), drawn on
	// its sidebar row (navAttentionPill), nil for none.
	Attention *CardAttention
	// Work is what the window's Claude Code session has running now
	// (mirror.SessionView.Work): its sidebar row's count (navWork), display only. The zero value — nothing running, or a host that did not
	// say — draws no count.
	Work mirror.WindowWork
	// Previews is what the window has to preview now
	// (mirror.SessionView.Previews): its sidebar row's preview mark
	// (navPreview). The zero value — nothing, or a host that did not say —
	// draws none.
	Previews mirror.WindowPreviews
	// Color is the window's tmux identity colour (mirror.SessionView.Color,
	// lowercase #rrggbb), "" for none: the sidebar row's left edge is tinted
	// with it (identity_color.go). None — or anything that is not a wire
	// colour — draws a transparent edge.
	Color string
	// HostIcon is the key of Host's icon (HostIconFor, composed in
	// internal/api from the host's registration rank); "" draws the hash
	// fallback.
	HostIcon string
	// ChiefDispatch is the host dispatch the window was started for — an agent
	// the chief started (mirror.SessionView.Dispatch) — 0 for none: its row
	// carries the "chief" chip (navChiefChip).
	ChiefDispatch int64
	// Idle: in the Idle section (idle_section.go), composed by MarkIdle; the
	// sidebar draws it in its Idle group (navIdleGroup).
	Idle bool
	// Superseded: a running successor REPLACED this session
	// (docs/design/chief-in-agent-view.md 4.4, internal/api succession.go);
	// the sidebar folds it into its collapsed Superseded group
	// (navSupersededGroup). Collapse only: the window still runs and is listed.
	Superseded bool
	// StalledSince is when the window's open stop opened, when it is a stall
	// the classifier judged and that was not pushed (internal/api
	// nav_stalled.go, stallMarkOnly); zero otherwise, or session state off.
	// The sidebar row draws its Stalled mark from it (navStalledMark).
	StalledSince time.Time
	// Managed is "active" or "paused" for a session its owner's chief keeps
	// going (internal/api managed_sessions.go), "" for any other: the sidebar
	// row's Managed mark (navManagedMark).
	Managed string
}

// Ref is the entry's address.
func (m MirrorCardView) Ref() MirrorRef {
	return MirrorRef{Owner: m.Owner, Host: m.Host, Session: m.Session, Window: m.Window}
}

// MirrorCardHref is where a mirrored entry opens: the rendered view for a
// Claude Code pane or an opencode one with a known session, the terminal for
// anything else.
func MirrorCardHref(m MirrorCardView) string {
	ref := m.Ref()
	if m.Claude || m.AgentView {
		return ref.ViewPath()
	}
	return ref.TerminalPath()
}

// MirrorRef addresses one mirrored entry: a host, a tmux session on it, and —
// for a host that registers per window — the window's tmux id. Every URL of a
// mirrored entry is built from one, so the pages, their sockets and their
// composer cannot name different windows.
//
// Window == "" is "the session's ACTIVE window": the only address a
// per-session host has, and what every URL from before windows were
// addressable means.
//
// Owner is a TEAM host's owner (team sharing 2b.3), 0 for the viewer's own
// host: two entries named alike are told apart by it, and every URL of a team
// host's entry carries it as `owner=` (the server's mirrorTeamRoutes decide
// what each route does with it).
type MirrorRef struct {
	Owner   int64
	Host    string
	Session string
	Window  string
}

// query is the ref as URL parameters. `window` and `owner` are present only
// when set, so a per-session entry's URLs, and every own entry's, are
// byte-identical to what they always were.
func (r MirrorRef) query() string {
	v := url.Values{"host": {r.Host}, "session": {r.Session}}
	if r.Window != "" {
		v.Set("window", r.Window)
	}
	if r.Owner != 0 {
		v.Set("owner", strconv.FormatInt(r.Owner, 10))
	}
	return v.Encode()
}

// TerminalPath is the entry's terminal page.
func (r MirrorRef) TerminalPath() string { return "/mirror/terminal?" + r.query() }

// TerminalWSPath is that page's socket, before the page adds its mode and size.
func (r MirrorRef) TerminalWSPath() string { return "/mirror/terminal/ws?" + r.query() }

// ScrollForm is the entry's address as the body of a scroll request
// (MirrorTerminalScrollPath), before the page adds `lines`.
func (r MirrorRef) ScrollForm() string { return r.query() }

// ViewPath is the entry's rendered view.
func (r MirrorRef) ViewPath() string { return "/mirror/view?" + r.query() }

// ViewWSPath is that page's transcript socket, before the page adds its resume
// point.
func (r MirrorRef) ViewWSPath() string { return "/mirror/view/ws?" + r.query() }

// MirrorTerminalPath is a mirrored session's terminal page (its active window).
func MirrorTerminalPath(host, session string) string {
	return MirrorRef{Host: host, Session: session}.TerminalPath()
}

// MirrorTerminalWSPath is that page's socket, before the page adds its mode and
// size.
func MirrorTerminalWSPath(host, session string) string {
	return MirrorRef{Host: host, Session: session}.TerminalWSPath()
}

// mirrorCardID is a stable element id for (host, session, window): session
// names are arbitrary text, so they are hashed rather than spelled into an id.
// A per-session entry's id is what it always was.
func mirrorCardID(m MirrorCardView) string {
	key := m.Host + "\x00" + m.Session
	if m.Window != "" {
		key += "\x00" + m.Window
	}
	if m.Owner != 0 {
		// A team host's entry, told apart from the viewer's own of the same
		// address (team sharing 2b.3); an own entry's id is unchanged.
		key += "\x00owner:" + strconv.FormatInt(m.Owner, 10)
	}
	sum := sha256.Sum256([]byte(key))
	return "mirror-" + hex.EncodeToString(sum[:6])
}

// mirrorEntryTitle is a mirrored entry's name as a page title: the host's
// label when it sent one, with the raw tmux session name as its tooltip; else
// title, what an entry with no label is called ("<session>:<window index>" for
// a WINDOW; "" = the session name). A window with no label needs no tooltip —
// its title already spells the session.
//
// 🔴 THE RAW NAME IS NO LONGER DRAWN BESIDE THE LABEL (operator ask: the
// header's room goes to the session's tags, sessionTagsHead). It stays
// findable: the tooltip, the Rendered view's full-title popover
// (mirrorViewHeading), and the palette's words (switcherItems).
//
// qualifier ("" = none) is what tells the entry apart from another listed
// entry of the same name (mirror.SessionView.Qualifier). It is drawn AS PART
// OF THE TITLE, right after the name — "mango:1 · laptop" — not in a chip, so
// two "mango:1" entries read as two different titles. The rendered view and
// the terminal page draw their title here.
func mirrorEntryTitle(label, title, session, qualifier, class string) g.Node {
	q := g.If(qualifier != "", Span(g.Attr("data-mirror-qualifier", ""), g.Text(mirrorQualifierSep+qualifier)))
	name, labelled := mirrorDisplayName(label, title, session)
	if !labelled {
		return Span(Class(class), g.Attr("data-mirror-name", ""), g.Text(name), q)
	}
	return Span(
		Class(class),
		g.Attr("data-mirror-name", ""),
		Span(g.Attr("data-mirror-label", ""), g.Text(name)),
		q,
	)
}

// mirrorDisplayName is THE rule for what a mirrored entry is called, plained:
// its label when it has one that is not just the session's name (labelled),
// else its title, else its session. entryTitle draws it; the rendered view's
// <title> and its full-title popover (mirrorViewTitle) spell it from here too,
// so the three cannot drift apart.
//
// The name is a person's (mirror.PlainCode): tmux's window index is dropped —
// "mango", never "mango:1" — and comes back only as the list's qualifier
// ("window 2") where two entries would otherwise read alike.
func mirrorDisplayName(label, title, session string) (name string, labelled bool) {
	if label == "" || label == session {
		return mirror.PlainCode(plainOr(title, session)), false
	}
	return mirror.PlainCode(plainOr(label, session)), true
}

// mirrorQualifierSep joins a mirrored entry's name and its qualifier — the
// same separator as mirror.QualifierSep (this package does not import the
// plugin), so the titles here spell mirror.SessionView.DisplayTitle exactly.
const mirrorQualifierSep = " · "

// mirrorQualified is a mirrored entry's name as plain text (a <title>, the
// filter's haystack): the name, then its qualifier when it has one.
func mirrorQualified(name, qualifier string) string {
	if qualifier == "" {
		return name
	}
	return name + mirrorQualifierSep + qualifier
}

// MirrorBadgeText is a mirrored entry's badge: where it runs, in words ("On
// atlas") — never muster's own word "Mirrored" (the operator rule).
func MirrorBadgeText(host string) string { return "On " + host }

// mirrorBadge is the "On <host>" badge beside a mirrored entry's
// title on both its pages. It is NOT the generic grey chip:
// a muted chip among the kind/mode chips was easy to miss on a phone, and the
// host is what tells two same-named windows apart — so it is tinted, bold, and
// leads with the HOST'S icon (host_icons.go: the one its sidebar row draws), hostIcon
// being its key and host what it names.
//
// It is one 16px text line (no vertical padding) whose words truncate on
// their own (min-w-0 truncate): it is the header's second line
// (mirrorHostLine), and a long computer name ends in "…" there without
// costing the title any of its width.
func mirrorBadge(text, host, hostIcon string) g.Node {
	d := hostIconDefOf(hostIcon, host)
	return Span(
		g.Attr("data-host-icon", d.Key),
		Class("inline-flex min-w-0 max-w-full items-center gap-1 rounded-full bg-st-progress-bg px-2 text-xs leading-4 font-semibold text-st-progress-fg ring-1 ring-inset ring-st-progress-fg/40"),
		g.Raw(hostIconSVG(d, "h-3.5 w-3.5 shrink-0")),
		Span(Class("min-w-0 truncate"), g.Text(text)),
	)
}

// titleNamesHost reports whether a mirrored session's header title already
// ends "· <host>": its qualifier is drawn (qualified: the title is not a
// human name, which carries none) and IS the host's name — two computers'
// windows share a label, so each is told apart by its computer
// ("mango · atlas"). Its "On <host>" line would say the same again.
func titleNamesHost(qualified bool, qualifier, host string) bool {
	return qualified && host != "" && qualifier == host
}

// mirrorHostLine is a mirrored session's header's "On <computer>" line
// (mirrorBadge), drawn on its OWN line under the title on both its pages (the
// rendered view's and the terminal's). It shared the title's one truncating
// line until the 390×844 phone check of v0.250.0 (F3): the title's words came
// first, so at 390px the badge was always cut off — even "Disk check" read
// "Disk check…" with no computer at all. On its own line each truncates
// independently: the title keeps the header's width, the computer's name
// keeps it too.
//
// Not drawn where the title already names the computer (titleNamesHost).
func mirrorHostLine(text, host, hostIcon string) g.Node {
	return Span(g.Attr("data-term-badge", ""), Class("flex min-w-0"), mirrorBadge(text, host, hostIcon))
}

// podHost is a dispatched agent's host: the literal "cluster" — muster has no
// cluster name to put there, and naming it after a machine would merge "my
// tmux on that machine" with "pods on that cluster".
const podHost = "cluster"

// mirrorKind is what runs in a mirrored window's pane, as the palette finds it
// by: "Claude Code" for a Claude Code pane, else the host's reading of the
// command ("" = unknown).
func mirrorKind(m MirrorCardView) string {
	if m.Claude {
		return "Claude Code"
	}
	return m.Kind
}
